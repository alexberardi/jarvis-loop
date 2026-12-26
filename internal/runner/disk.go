package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// The runner's free-disk floor (#199): devbox's disk filled up (about 200G of Go build cache
// written in under five days, which Go's own trim never drops) and runs failed late and
// confusingly (the emulator would not start). Before a claim the runner checks the work root's
// disk; below Config.MinFreeGB it drops the fence's Go build cache (only the loop writes it), and
// still below, it claims only land (no build, no agent) until space is back.

// diskFree is the bytes free to an unprivileged user on path's file system.
func diskFree(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

// diskLow returns why the work root's disk is too full to claim work ("" when it is not),
// trimming the fence's Go build cache first. It warns when the problem starts and says when it
// clears.
func (r *Runner) diskLow() string {
	cfg := r.Config()
	free := r.DiskFree
	if free == nil {
		free = diskFree
	}
	floor := uint64(cfg.MinFreeGB) << 30
	p := ""
	if n, err := free(cfg.WorkRoot); err == nil && n < floor {
		// Concurrent fenced builds just rebuild what they miss; Go recreates the dir.
		os.RemoveAll(filepath.Join(cfg.WorkRoot, "fence-cache", "go-build"))
		if n, err = free(cfg.WorkRoot); err == nil && n < floor {
			p = fmt.Sprintf("%.1f GB free on %s, under the %d GB floor", float64(n)/(1<<30), cfg.WorkRoot, cfg.MinFreeGB)
		}
	}
	h := &r.diskh
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case p != "" && h.problem == "":
		r.Log.Warn("disk low: claiming only land until space is freed (du -xh --max-depth=2 ~ | sort -h | tail)", "problem", p)
	case p == "" && h.problem != "":
		r.Log.Info("disk has room again")
	}
	h.problem = p
	return p
}
