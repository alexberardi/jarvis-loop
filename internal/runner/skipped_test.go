package runner

import (
	"fmt"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/store"
)

// #172: a poll that claims nothing logs why loopd left each waiting item, once per change.
func TestRunnerLogsWhyNothingClaimed(t *testing.T) {
	g := newRig(t, "good")
	id := g.toBuild("Add a feature file")
	stop := true
	g.st.SetControl(g.ctx, "user:alex", store.ControlPatch{Stopped: &stop})
	if g.runOnce() || g.runOnce() {
		t.Fatal("claimed while the loop is stopped")
	}
	want := fmt.Sprintf("skipped=\"#%d build: stopped\"", id)
	if n := strings.Count(g.logs.String(), want); n != 1 {
		t.Fatalf("%q logged %d times, want once; log:\n%s", want, n, g.logs.String())
	}
}
