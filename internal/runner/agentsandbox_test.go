package runner

import (
	"context"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/fakeclaude"
	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// A runner whose agents' sandbox cannot start (#3: the devbox's bwrap could not make a nested
// user namespace) claims no stage that starts an agent, so it burns no run; it probes once an
// hour, warns once, and claims again once the sandbox is mended. Land runs no agent: kept.
func TestSandboxBrokenRunnerClaimsNoAgentWork(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	problem, probes := "bwrap: exit status 1: setgroups: Permission denied", 0
	g.r.SandboxProbe = func(context.Context) string { probes++; return problem }

	if got := g.r.sandboxStages(g.ctx, []string{StageLand, StageRegression}); !slices.Equal(got, []string{StageLand, StageRegression}) || probes != 0 {
		t.Fatalf("script stages %v, probes %d: want them kept, unprobed", got, probes)
	}
	if got := g.r.sandboxStages(g.ctx, []string{StageTriage, StageBuild, StageLand, StagePlan}); !slices.Equal(got, []string{StageLand}) {
		t.Fatalf("broken sandbox kept %v, want only land", got)
	}

	id := g.toBuild("Feature")
	for range 2 {
		if g.runOnce() {
			t.Fatalf("claimed with a broken sandbox; log:\n%s", g.logs.String())
		}
	}
	if d := g.item(id); d.Item.Stage != pipeline.Build || d.Lease != nil {
		t.Fatalf("stage %s, lease %+v", d.Item.Stage, d.Lease)
	}
	g.clk.Advance(GoToolchainEvery)
	if g.runOnce() || probes != 2 {
		t.Fatalf("probes %d after an hour, want 2", probes)
	}
	if n := strings.Count(g.logs.String(), `level=WARN msg="agent sandbox broken`); n != 1 {
		t.Fatalf("%d warnings, want 1; log:\n%s", n, g.logs.String())
	}

	problem = ""
	g.clk.Advance(GoToolchainEvery)
	if !g.runOnce() {
		t.Fatalf("mended sandbox claimed nothing; log:\n%s", g.logs.String())
	}
	if !strings.Contains(g.logs.String(), `msg="agent sandbox works again"`) || g.item(id).Item.Stage == pipeline.Build {
		t.Fatalf("stage %s; log:\n%s", g.item(id).Item.Stage, g.logs.String())
	}
}

// The default probe passes where bubblewrap can make a nested user namespace. Skipped where it
// cannot (inside an agent's own sandbox, or a host that restricts it): that is what it detects.
func TestProbeAgentSandbox(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS: Claude Code's sandbox is sandbox-exec")
	}
	g := newRig(t, fakeclaude.Good)
	if p := g.r.probeAgentSandbox(g.ctx); p != "" {
		if exec.Command(g.r.fenceBinary(), "--dev-bind", "/", "/", "--unshare-user", "--", "true").Run() != nil {
			t.Skipf("no user namespaces here: %s", p)
		}
		t.Logf("nested user namespace refused here (what the probe detects): %s", p)
	}
	g.r.Cfg.Bwrap = "/nonexistent/bwrap"
	if p := g.r.probeAgentSandbox(g.ctx); !strings.Contains(p, "/nonexistent/bwrap") {
		t.Fatalf("missing bwrap: %q", p)
	}
}
