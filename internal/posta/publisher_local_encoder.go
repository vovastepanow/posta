package posta

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const publisherLocalModel = "local:multilingual-e5-small:q8:761b726dd34fb83930e26aab4e9ac3899aa1fa78:v1"

type publisherLocalEncoder struct {
	app                       *App
	dir, socket, script, node string
	client                    *http.Client
	mu                        sync.Mutex
}

func newPublisherLocalEncoder(a *App) *publisherLocalEncoder {
	if a.Cfg.Root == "" {
		return nil
	}
	dir := filepath.Join(a.Cfg.Root, "data", "publisher-encoder")
	script := filepath.Join(a.Cfg.Root, "tools", "publisher-encoder", "server.mjs")
	if !fileExists(filepath.Join(dir, "model", "onnx", "model_quantized.onnx")) || !fileExists(script) {
		return nil
	}
	if !publisherLocalMemoryAvailable() {
		return nil
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return nil
	}
	runtimeDir, err := os.MkdirTemp("", "posta-publisher-")
	if err != nil {
		return nil
	}
	e := &publisherLocalEncoder{app: a, dir: dir, socket: filepath.Join(runtimeDir, "encoder.sock"), script: script, node: node}
	e.client = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", e.socket)
	}, MaxConnsPerHost: 1}}
	return e
}

func (e *publisherLocalEncoder) start(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(e.socket), 0700); err != nil {
		return err
	}
	if _, err := os.Stat(e.socket); err == nil {
		return nil
	}
	if !publisherLocalMemoryAvailable() {
		return errors.New("insufficient memory for local publisher retrieval")
	}
	cmd := exec.CommandContext(e.app.ctxOrBg(), e.node, "--expose-gc", "--max-old-space-size=256", e.script, "--model", filepath.Join(e.dir, "model"), "--socket", e.socket)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + e.dir, "NODE_ENV=production"}
	cmd.Stdout, cmd.Stderr = log.Writer(), log.Writer()
	if err := cmd.Start(); err != nil {
		return err
	}
	e.app.Go("publisher-encoder", func(ctx context.Context) {
		if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			log.Printf("Локальный поисковый индекс: %v", err)
		}
	})
	timer := time.NewTicker(100 * time.Millisecond)
	defer timer.Stop()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("publisher encoder startup timed out")
		case <-timer.C:
			if _, err := os.Stat(e.socket); err == nil {
				return nil
			}
		}
	}
}

func (e *publisherLocalEncoder) encode(ctx context.Context, mode string, texts []string) ([][]float64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.start(ctx); err != nil {
		return nil, err
	}
	body, _ := json.Marshal(struct {
		Mode  string   `json:"mode"`
		Texts []string `json:"texts"`
	}{mode, texts})
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://local/embed", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := e.client.Do(req)
		if errors.Is(err, syscall.ECONNREFUSED) && attempt == 0 {
			_ = os.Remove(e.socket)
			if err = e.start(ctx); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		var result struct {
			Model   string      `json:"model"`
			Vectors [][]float64 `json:"vectors"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&result)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || err != nil || result.Model != publisherLocalModel || len(result.Vectors) != len(texts) {
			return nil, errors.New("local publisher encoder unavailable")
		}
		for _, v := range result.Vectors {
			if len(v) != 384 || unpackSourceEmbedding(packSourceEmbedding(v)) == nil {
				return nil, errors.New("invalid local publisher vector")
			}
		}
		return result.Vectors, nil
	}
	return nil, errors.New("local publisher encoder unavailable")
}

// Keep headroom for the optional small multilingual embedding worker.
// Installing weights must not make a small host start an unsafe CPU worker.
func publisherLocalMemoryAvailable() bool {
	const needed = int64(768 * 1024 * 1024)
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[0] == "MemAvailable:" {
				available, err := strconv.ParseInt(fields[1], 10, 64)
				if err == nil && available*1024 < needed {
					return false
				}
			}
		}
	}
	maxRaw, err := os.ReadFile("/sys/fs/cgroup/memory.max")
	if err == nil {
		maximum, err := strconv.ParseInt(strings.TrimSpace(string(maxRaw)), 10, 64)
		if err == nil {
			usedRaw, _ := os.ReadFile("/sys/fs/cgroup/memory.current")
			used, _ := strconv.ParseInt(strings.TrimSpace(string(usedRaw)), 10, 64)
			if maximum-used < needed {
				return false
			}
		}
	}
	return true
}
