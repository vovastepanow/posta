package posta

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"posta/internal/imgx"
	"posta/internal/jx"
)

const autopilotAlbumMaxBytes = 48 << 20

type autopilotAlbumFile struct {
	image, video []byte
}

func autopilotMediaDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Store the exact input identity independently of the local cache paths.
func autopilotAlbumInputKey(post jx.M, gallery []jx.M) string {
	var urls [][]string
	for _, file := range gallery {
		urls = append(urls, []string{jx.Str(file, "image"), jx.Str(file, "video")})
	}
	return repeatDigest(string(jx.Marshal([]any{AnalysisText(post), PostCaptionForAI(post),
		AnalysisContextBlock(post), urls, post["source_attachments"]})))
}

func autopilotMediaEvidenceComplete(post, analysis jx.M) bool {
	album, complete := completePostAlbum(post)
	if !complete {
		return false
	}
	if len(album) > 1 {
		return jx.Bool(analysis, "media_evidence_complete") &&
			jx.Int(analysis, "album_members_assessed") == int64(len(album)) &&
			len(jx.Strs(post, "repeat_file_hashes")) == len(album)
	}
	return !PostItemHasVideo(post) || jx.Bool(analysis, "media_evidence_complete")
}

// Shared warm readiness and delivery use the same fail-closed attachment gate.
func autopilotSavedMediaReady(post, analysis jx.M, existing func(string) string) bool {
	if !autopilotMediaEvidenceComplete(post, analysis) {
		return false
	}
	album, _ := completePostAlbum(post)
	if len(album) > 1 {
		if existing(jx.Str(post, "image_local")) == "" {
			return false
		}
		for _, file := range album {
			if existing(jx.Str(file, "image_local")) == "" ||
				(jx.Str(file, "video") != "" && existing(jx.Str(file, "video_local")) == "") {
				return false
			}
		}
		return true
	}
	if PostItemHasVideo(post) {
		return jx.Str(post, "video") != "" && existing(jx.Str(post, "video_local")) != ""
	}
	if ContentImageKey(post) != "" {
		return existing(jx.Str(post, "image_local")) != ""
	}
	return !PostItemHasMedia(post)
}

// The display and publishing representation points only to assessed cache
// bytes. Preserve the source URL separately for attribution.
func autopilotLocalAlbumRecord(rec jx.M, album []jx.M) jx.M {
	out := jx.Copy(rec)
	var files []jx.M
	var images []string
	for _, member := range album {
		file := jx.Copy(member)
		file["image"] = jx.Str(file, "image_local")
		file["video"] = jx.Str(file, "video_local")
		images = append(images, jx.Str(file, "image"))
		files = append(files, file)
	}
	out["gallery"], out["images"] = files, images
	out["image"], out["image_local"] = files[0]["image"], files[0]["image_local"]
	out["video"], out["video_local"] = files[0]["video"], files[0]["video_local"]
	delete(out, "source_attachments")
	return out
}

// Single-file delivery must update every redundant media field together.
// Otherwise the old remote image in images becomes a phantom second
// attachment after the primary image is replaced with the immutable cache.
func autopilotLocalSingleRecord(rec jx.M, video bool) jx.M {
	out := jx.Copy(rec)
	if video {
		out["video"] = jx.Str(out, "video_local")
		if local := jx.Str(out, "image_local"); local != "" {
			out["image"] = local
		}
	} else {
		out["image"] = jx.Str(out, "image_local")
	}
	images := []string{}
	if image := ContentImageKey(out); image != "" {
		images = append(images, image)
	}
	out["images"], out["gallery"] = images, []jx.M{}
	// The delivery guard retains the original, assessed inventory.
	delete(out, "source_attachments")
	return out
}

func (u *U) readAutopilotAlbumVideo(raw, caption string) ([]byte, [][]byte, string, error) {
	if !u.HasFFmpeg() {
		return nil, nil, "", nil
	}
	f, err := os.CreateTemp("", "posta-autopilot-album-*")
	if err != nil {
		return nil, nil, "", err
	}
	path := f.Name()
	defer os.Remove(path)
	if err = f.Close(); err != nil {
		return nil, nil, "", err
	}
	loaded := false
	for hop := 0; hop <= 3; hop++ {
		if !autopilotPublicPostURL(raw, true) {
			break
		}
		r, err := u.FetchPublic(raw, FetchOpts{MaxBytes: publicClassificationVideoMaxBytes, Timeout: 90 * time.Second, Dest: path})
		if err != nil {
			return nil, nil, "", autopilotBudgetError(u.Ctx)
		}
		if r.Status >= 300 && r.Status < 400 && r.Location != "" {
			raw = RSSAbsoluteURL(raw, r.Location)
			continue
		}
		loaded = r.OK
		break
	}
	if !loaded {
		return nil, nil, "", nil
	}
	stat, err := os.Stat(path)
	if err != nil || stat.Size() <= 0 || stat.Size() > publicClassificationVideoMaxBytes {
		return nil, nil, "", nil
	}
	video, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, "", err
	}
	if mime := http.DetectContentType(video); mime != "video/mp4" && mime != "video/webm" {
		return nil, nil, "", nil
	}
	codec := strings.ToLower(u.ffprobeContext(u.Ctx, path, "-select_streams", "v:0", "-show_entries", "stream=codec_name", "-of", "csv=p=0"))
	if !contains([]string{"h264", "vp8", "vp9", "av1"}, codec) {
		return nil, nil, "", nil
	}
	board := u.videoStoryboardContext(u.Ctx, path, 2)
	if board == nil || len(board.Frames) == 0 {
		return nil, nil, "", nil
	}
	u.publicMediaDescriptions = nil
	u.classificationErr = nil
	tags, unsafe := u.classifyPublicVideoFile(path, caption)
	if err := autopilotBudgetError(u.Ctx); err != nil {
		return nil, nil, "", err
	}
	if unsafe || tags == nil || len(u.publicMediaDescriptions) != 1 {
		return nil, nil, "", u.classificationErr
	}
	return video, board.Frames, u.publicMediaDescriptions[0], nil
}

// Complete albums are judged jointly, in publisher order. Each video also
// contributes its complete visual observation and locally transcribed audio.
func (a *App) assessAutopilotAlbum(ctx context.Context, job *autopilotJob, source string, post jx.M, album []jx.M) error {
	entry := autopilotPostAuditEntry(ctx, post)
	u := a.User(ctx, "", nil)
	if u.analysisPrivate(job.Topic, post) || sourceReviewSensitive(post) || a.publicContentExcluded(post) {
		entry["outcome"] = "public_content_excluded"
		return nil
	}
	key := repeatDigest(CandidatePostKey(post))
	inputKey := autopilotAlbumInputKey(post, album)
	exists, eligibleBefore, err := a.autopilotCachedPostEvidence(ctx, job, source, key, post)
	if err != nil {
		return err
	}
	if exists && !eligibleBefore {
		entry["outcome"] = "already_assessed"
		entry["cached_eligible"] = false
		return nil
	}
	var savedPost, savedAnalysis []byte
	err = a.DB.Pool.QueryRow(ctx, `SELECT post,analysis FROM source_autopilot_content_results
		WHERE scope=$1 AND topic_key=$2 AND source_id=$3 AND post_hash=$4 AND policy_version=$5
		AND input_revision=posta_autopilot_input_revision($6::jsonb)
		AND assessed_at >= `+autopilotFullRecheckEpochSQL, job.Scope, job.TopicKey, source, key, TopicProfileVersion, jx.Marshal(post)).Scan(&savedPost, &savedAnalysis)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil && jx.Str(jx.Unmarshal(savedAnalysis), "album_input_key") == inputKey &&
		autopilotSavedMediaReady(jx.Unmarshal(savedPost), jx.Unmarshal(savedAnalysis), a.MediaExisting) {
		entry["outcome"] = "already_assessed"
		return nil
	}
	var files []autopilotAlbumFile
	var observations []string
	var frames [][]byte
	var counts []int
	total := 0
	for i, member := range album {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var file autopilotAlbumFile
		var samples [][]byte
		if jx.Str(member, "video") != "" {
			var description string
			file.video, samples, description, err = u.readAutopilotAlbumVideo(jx.Str(member, "video"), PostCaptionForAI(post))
			if err != nil {
				return err
			}
			if len(file.video) == 0 || len(samples) == 0 || description == "" {
				entry["outcome"] = "complete_album_deferred"
				return nil
			}
			file.image = samples[0]
			observations = append(observations, fmt.Sprintf("Вложение %d (видео): %s", i+1, description))
		} else {
			file.image, _, err = u.autopilotReadPostImage(member)
			if err != nil {
				return autopilotBudgetError(ctx)
			}
			samples = [][]byte{file.image}
		}
		if len(samples) > 2 {
			samples = [][]byte{samples[0], samples[len(samples)-1]}
		}
		for _, frame := range samples {
			if imgx.ValidateStatic(frame) != nil {
				return nil
			}
		}
		total += len(file.image) + len(file.video)
		if total > autopilotAlbumMaxBytes {
			entry["outcome"] = "album_size_limit"
			return nil
		}
		files = append(files, file)
		frames = append(frames, samples...)
		counts = append(counts, len(samples))
	}
	observation := strings.Join(observations, "\n")
	if len(observation) > 60000 {
		return nil
	}
	item := jx.Merge(post, jx.M{"gallery": album, "_album_frame_counts": counts})
	entry["outcome"], entry["media_frames_prepared"] = "vision_model_pending", len(frames)
	analysis, _, err := u.analyzeCandidateVision(frames, item, EmptyHistory(), job.Topic, nil, observation)
	if err != nil {
		return err
	}
	if err = autopilotBudgetError(ctx); err != nil {
		return err
	}
	if analysis == nil || jx.Str(analysis, "model") == "" || jx.Bool(analysis, "tags_classification_pending") {
		return nil
	}
	ad, ok := analysis["advertising"].(bool)
	if !ok {
		return nil
	}
	analysis["media_evidence_complete"], analysis["album_members_assessed"], analysis["album_input_key"] = true, len(album), inputKey
	threshold := u.LLM.ThresholdForModel(jx.Str(analysis, "model"), u.TInt("relevance_threshold"))
	relevant := int(jx.Int(analysis, "relevance")) >= threshold && analysis["topic_match"] != false
	admission := u.contentAdmissionReason(analysis, item, job.Topic, AnalysisText(item))
	eligible := admission == "" && len(contentSafetyLabels(analysis["tags"])) == 0
	autopilotPostAuditVerdict(entry, analysis, relevant, eligible, ad, threshold, admission)
	var hashes []string
	for _, file := range files {
		data := file.image
		if len(file.video) > 0 {
			data = file.video
		}
		hashes = append(hashes, autopilotMediaDigest(data))
	}
	e := autopilotPostEvidence{InputSnapshot: post, PostHash: key, ContentHash: "album:" + repeatDigest(strings.Join(hashes, ":")),
		PublishedAt: jx.Int(post, "posted_at"), ObservedAt: time.Now().Unix(), Relevant: relevant, Eligible: eligible, Advertising: ad || PostIsAdvertisement(post)}
	if !eligible || job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind {
		return recordAutopilotPostEvidence(ctx, a.DB, job, source, e)
	}
	verified := jx.Copy(post)
	for _, field := range []string{"images", "media", "image_local", "video_local", "image_fallback", "video_via", "video_page", "phash"} {
		delete(verified, field)
	}
	var stored []jx.M
	var images []string
	for i, file := range files {
		member := jx.Copy(album[i])
		imageLocal, err := a.cacheAutopilotMedia(ctx, job, source, autopilotMediaDigest(file.image), file.image, false)
		if err != nil || imageLocal == "" {
			return err
		}
		member["image_local"] = imageLocal
		if len(file.video) > 0 {
			videoLocal, err := a.cacheAutopilotMedia(ctx, job, source, hashes[i], file.video, true)
			if err != nil || videoLocal == "" {
				return err
			}
			member["video_local"] = videoLocal
			// A video poster is extracted from the assessed file.
			member["image"] = imageLocal
		}
		images = append(images, jx.Str(member, "image"))
		stored = append(stored, member)
	}
	verified["gallery"], verified["images"], verified["repeat_file_hashes"] = stored, images, hashes
	verified["image"], verified["image_local"] = stored[0]["image"], stored[0]["image_local"]
	verified["video"], verified["video_local"] = jx.Str(stored[0], "video"), jx.Str(stored[0], "video_local")
	if !autopilotSavedMediaReady(verified, analysis, a.MediaExisting) {
		return nil
	}
	if err := a.saveAutopilotContentResult(ctx, job, source, verified, analysis, post); err != nil {
		return err
	}
	return recordAutopilotPostEvidence(ctx, a.DB, job, source, e)
}
