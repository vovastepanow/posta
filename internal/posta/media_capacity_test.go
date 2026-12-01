package posta

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"posta/internal/config"
)

func TestMediaCapacitySerializesWritersAndPreservesFiles(t *testing.T) {
	dir := t.TempDir()
	a := &App{Cfg: config.Server{MediaDir: dir, MediaURL: "/media", MediaMaxBytes: 100, DiskReserveBytes: 1}}
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := a.MediaWrite(MediaCacheName(randHex(4), "jpg"), make([]byte, 60)); err == nil {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("capacity overshoot: accepted %d files", accepted.Load())
	}
	if _, err := a.MediaWrite("../escape", []byte("x")); err == nil {
		t.Fatal("invalid cache name accepted")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if mediaNameRe.MatchString(e.Name()) {
			if _, err := a.MediaWrite(e.Name(), make([]byte, 50)); err == nil {
				t.Fatal("peak replacement bytes not reserved")
			}
			info, _ := e.Info()
			if info.Size() != 60 {
				t.Fatal("failed write damaged existing cache")
			}
		}
	}
}

func TestMediaCapacityRescansCorruptLedgerAndProtectsDiskReserve(t *testing.T) {
	dir := t.TempDir()
	a := &App{Cfg: config.Server{MediaDir: dir, MediaURL: "/media", MediaMaxBytes: 100, DiskReserveBytes: 1}}
	if _, err := a.MediaWrite(MediaCacheName("first", "jpg"), make([]byte, 70)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".storage-state"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.MediaWrite(MediaCacheName("second", "jpg"), make([]byte, 40)); err == nil {
		t.Fatal("corrupt ledger bypassed capacity")
	}
	a.Cfg.DiskReserveBytes = 1 << 62
	if _, err := a.MediaWrite(MediaCacheName("third", "jpg"), []byte("x")); err == nil {
		t.Fatal("disk reserve ignored")
	}
}
