package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/fakeclaude"
	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// A runner whose work root's disk is below the free-disk floor (#199: devbox at 100%, the
// emulator would not start) first drops the fence's Go build cache, which only the loop writes;
// still below the floor, it claims nothing that builds (land only), warns once, and claims again
// once space is back.
func TestLowDiskRunnerTrimsThenClaimsNothing(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	const gb = 1 << 30
	free := uint64(5 * gb)
	g.r.DiskFree = func(string) (uint64, error) { return free, nil }
	cache := filepath.Join(g.r.Cfg.WorkRoot, "fence-cache", "go-build", "ab")
	os.MkdirAll(cache, 0o700)
	os.WriteFile(filepath.Join(cache, "x-a"), []byte("x"), 0o600)
	gomod := filepath.Join(g.r.Cfg.WorkRoot, "fence-cache", "gomod")
	os.MkdirAll(gomod, 0o700)

	id := g.toBuild("Feature")
	for range 2 {
		if g.runOnce() {
			t.Fatalf("claimed with %d GB free; log:\n%s", free/gb, g.logs.String())
		}
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatalf("fence go-build cache kept: %v", err)
	}
	if _, err := os.Stat(gomod); err != nil {
		t.Fatalf("module cache removed: %v", err)
	}
	if d := g.item(id); d.Item.Stage != pipeline.Build || d.Lease != nil {
		t.Fatalf("stage %s, lease %+v", d.Item.Stage, d.Lease)
	}
	if n := strings.Count(g.logs.String(), `level=WARN msg="disk low`); n != 1 {
		t.Fatalf("%d warnings, want 1; log:\n%s", n, g.logs.String())
	}

	free = 50 * gb
	if !g.runOnce() {
		t.Fatalf("claimed nothing with space back; log:\n%s", g.logs.String())
	}
	if !strings.Contains(g.logs.String(), `msg="disk has room again"`) {
		t.Fatalf("no mended log:\n%s", g.logs.String())
	}
}

func TestDiskFreeOfWorkRoot(t *testing.T) {
	if n, err := diskFree(t.TempDir()); err != nil || n == 0 {
		t.Fatalf("diskFree: %d, %v", n, err)
	}
}
