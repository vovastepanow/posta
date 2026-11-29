package posta

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"posta/internal/imgx"
	"posta/internal/jx"
)

// Optional, offline, single-image retrieval. Never use these scores as
// editorial admission, or compare them to the remote embedding space.
type localVisualEncoder struct {
	model, socket string
	client *http.Client
	slot chan struct{}
}

var localVisualRevision = regexp.MustCompile("^[0-9a-f]{40}$")

func localVisualModelID(path string) string {
	if !filepath.IsAbs(path) || !localVisualRevision.MatchString(filepath.Base(path)) {
		return ""
	}
	return "local:embeddinggemma-2:" + filepath.Base(path) + ":image-text:512:v1"
}

func (a *App) startLocalVisualEncoder() {
	modelPath, python := a.Cfg.LocalEmbedModel, a.Cfg.LocalEmbedPython
	if python == "" || modelPath == "" {
		return
	}
	model := localVisualModelID(modelPath)
	if model == "" || !filepath.IsAbs(python) {
		log.Print("Local visual encoder: absolute Python and immutable model snapshot required")
		return
	}
	if info, err := os.Stat(modelPath); err != nil || !info.IsDir() {
		log.Print("Local visual encoder: model snapshot unavailable")
		return
	}
	dir, err := os.MkdirTemp("", "posta-visual-")
	if err != nil {
		return
	}
	socket := filepath.Join(dir, "encoder.sock")
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives: true,
	}
	a.localVisual = &localVisualEncoder{model: model, socket: socket, client: &http.Client{Transport: transport}, slot: make(chan struct{}, 1)}
	a.Go("local-visual-encoder", func(ctx context.Context) {
		defer os.RemoveAll(dir)
		defer transport.CloseIdleConnections()
		cmd := exec.CommandContext(ctx, python, filepath.Join(a.Cfg.Root, "tools", "local_visual_encoder.py"), modelPath, socket)
		// Do not inherit provider tokens or service credentials.
		cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "HF_HUB_OFFLINE=1", "TRANSFORMERS_OFFLINE=1", "HF_HUB_DISABLE_TELEMETRY=1", "OMP_NUM_THREADS=2", "MKL_NUM_THREADS=2", "TOKENIZERS_PARALLELISM=false"}
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		if err := cmd.Run(); err != nil && ctx.Err() == nil {
			log.Printf("Local visual encoder unavailable: %v", err)
		}
	})
}

func (e *localVisualEncoder) ready() bool {
	if e == nil {
		return false
	}
	info, err := os.Stat(e.socket)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

func (e *localVisualEncoder) encode(ctx context.Context, text string, image []byte) []float32 {
	if !e.ready() {
		return nil
	}
	select {
	case e.slot <- struct{}{}:
		defer func(){ <-e.slot }()
	default:
		return nil
	}
	body, err := json.Marshal(struct {
		Text string `json:"text"`
		Image []byte `json:"image,omitempty"`
	}{text, image})
	if err != nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://local/embed", bytes.NewReader(body))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var vector []float64
	if json.NewDecoder(io.LimitReader(resp.Body, 32768)).Decode(&vector) != nil {
		return nil
	}
	return publicEmbeddingArray(vector)
}

func publicVisualSingleImage(post jx.M) bool {
	album, complete := completePostAlbum(post)
	return complete && len(album) == 0 && !PostItemHasVideo(post) &&
		!sourceReviewSensitive(post) && autopilotPublicPostURL(ContentImageKey(post), true)
}

const publicVisualBackfillSQL = `SELECT p.source_key,p.post_key,p.data,p.media_observation_revision
FROM public_posts p
WHERE p.source_key=ANY($1::text[]) AND ` + publicEmbeddingSafeSQL + `
 AND coalesce(p.data->>'image','') <> ''
 AND coalesce(p.data->>'video','') = ''
 AND coalesce(p.data->>'video_via','') = ''
 AND NOT EXISTS (SELECT 1 FROM public_post_embeddings e
  WHERE e.source_key=p.source_key AND e.post_key=p.post_key AND e.model=$2)
ORDER BY md5(p.source_key || ':' || p.post_key || ':' || $3::text) LIMIT 32`

func (a *App) backfillPublicVisual(ctx context.Context) {
	e := a.localVisual
	if !e.ready() {
		return
	}
	allowed := a.publicEmbeddingSources()
	if len(allowed) == 0 {
		return
	}
	rows, err := a.DB.Pool.Query(ctx, publicVisualBackfillSQL, allowed, e.model, now()/3600)
	if err != nil {
		return
	}
	type candidate struct {
		source, key string
		raw []byte
		revision int64
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if rows.Scan(&c.source, &c.key, &c.raw, &c.revision) != nil {
			rows.Close()
			return
		}
		candidates = append(candidates,c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return
	}
	attempts := 0
	for _, c := range candidates {
		post := jx.Unmarshal(c.raw)
		if !publicVisualSingleImage(post) || a.publicContentExcluded(post) {
			continue
		}
		if attempts >= 2 || ctx.Err() != nil {
			return
		}
		attempts++
		call, cancel := context.WithTimeout(ctx, 40*time.Second)
		u := a.User(call, "", nil)
		raw, _, err := u.autopilotReadPostImage(post)
		if err == nil && imgx.Validate(raw) == nil {
			image, decodeErr := imgx.Decode(raw)
			if decodeErr == nil {
				// Rescale in-process. No original EXIF, path, or URL reaches Python.
				raw = imgx.EncodeJPEG(imgx.ResizeImage(image, 768), 85)
				caption := trimRunes(strings.TrimSpace(jx.Str(post,"title")+" "+jx.Str(post,"text")), 800)
				if v := e.encode(call, caption, raw); v != nil {
					_, err = a.DB.Pool.Exec(call, publicEmbeddingSaveWithObservationSQL, c.source, c.key, c.raw, e.model, v, now(), c.revision)
					if err != nil && call.Err() == nil {
						log.Printf("Local visual embedding save: %v", err)
					}
				}
			}
		}
		cancel()
	}
}

func (u *U) searchPublicVisual(query string, allowed []string) []publicInventoryCandidate {
	e := u.localVisual
	if !e.ready() || u.TopicIsRestricted(query) {
		return nil
	}
	ctx, cancel := context.WithTimeout(u.Ctx, 5*time.Second)
	defer cancel()
	var available bool
	if err := u.DB.Pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM public_post_embeddings WHERE model=$1 AND source_key=ANY($2::text[]))", e.model, allowed).Scan(&available); err != nil || !available {
		return nil
	}
	key := "public_visual_query:v1:" + repeatDigest(u.ID+"\x00"+e.model+"\x00"+query)
	var cached []float32
	if !u.CacheGet(ctx, key, &cached) || len(cached) != 512 {
		cached = e.encode(ctx, trimRunes(query,800), nil)
		if cached != nil {
			u.CacheSet(ctx, key, cached, sourceEmbeddingTTL)
		}
	}
	return u.searchPublicEmbeddingVector(e.model, cached, allowed)
}
