package posta

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

type mediaCapacityState struct {
	Bytes     int64
	CheckedAt int64
}

func (a *App) mediaCapacityLimits() (int64, int64) {
	limit, reserve := a.Cfg.MediaMaxBytes, a.Cfg.DiskReserveBytes
	if limit <= 0 {
		limit = 16 << 30
	}
	// LoadServer supplies the production default (5 GiB). A zero-value
	// embedded/test configuration need not reserve an entire small tmpfs.
	reserve = max(int64(0), reserve)
	return limit, reserve
}

// All cache writers share an OS lock and a short-lived size ledger. Reserving
// bytes before the write makes interrupted writes conservative until rescan.
func (a *App) reserveMediaCapacity(name string, size int64) (func(), error) {
	if name == "" || filepath.Base(name) != name || size < 0 {
		return nil, errors.New("invalid media file")
	}
	if err := os.MkdirAll(a.Cfg.MediaDir, 0775); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(a.Cfg.MediaDir, ".storage-lock"), os.O_CREATE|os.O_RDWR, 0664)
	if err != nil {
		return nil, err
	}
	unlock := func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); _ = lock.Close() }
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		return nil, err
	}
	statePath := filepath.Join(a.Cfg.MediaDir, ".storage-state")
	var state mediaCapacityState
	raw, _ := os.ReadFile(statePath)
	if json.Unmarshal(raw, &state) != nil || state.Bytes < 0 || now()-state.CheckedAt >= 60 || state.CheckedAt > now() {
		state = mediaCapacityState{CheckedAt: now()}
		err = filepath.WalkDir(a.Cfg.MediaDir, func(path string, d os.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if d.IsDir() || d.Type()&os.ModeSymlink != 0 || d.Name() == ".storage-lock" || d.Name() == ".storage-state" {
				return nil
			}
			info, e := d.Info()
			if e == nil && info.Mode().IsRegular() {
				state.Bytes += info.Size()
			}
			return e
		})
		if err != nil {
			unlock()
			return nil, err
		}
	}
	limit, reserve := a.mediaCapacityLimits()
	var fs syscall.Statfs_t
	if err = syscall.Statfs(a.Cfg.MediaDir, &fs); err != nil {
		unlock()
		return nil, err
	}
	free := uint64(fs.Bavail) * uint64(fs.Bsize)
	if size > limit || state.Bytes > limit-size || free < uint64(reserve) || uint64(size) > free-uint64(reserve) {
		unlock()
		return nil, errors.New("Недостаточно места в кэше медиа: достигнут лимит или резерв диска.")
	}
	var previous int64
	if info, e := os.Stat(filepath.Join(a.Cfg.MediaDir, name)); e == nil {
		previous = info.Size()
	}
	save := func() error { raw, _ := json.Marshal(state); return os.WriteFile(statePath, raw, 0664) }
	state.Bytes += size
	if err := save(); err != nil {
		unlock()
		return nil, err
	}
	return func() {
		if info, e := os.Stat(filepath.Join(a.Cfg.MediaDir, name)); e == nil && info.Size() == size {
			state.Bytes -= previous
		}
		_ = save()
		unlock()
	}, nil
}
