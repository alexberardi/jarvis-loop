package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/fakeclaude"
	"github.com/alexberardi/jarvis-loop/internal/store"
)

// script is a shell script that prints out (a fake binary).
func script(out string) []byte { return []byte("#!/bin/sh\necho " + out + "\n") }

func writeBin(t *testing.T, dir, name string, body []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), body, 0o755); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCheckRollback(t *testing.T) {
	bin := t.TempDir()
	writeBin(t, bin, "loop-runner", script("new"))
	writeBin(t, bin, "loop-runner.prev", script("old"))
	writeBin(t, bin, "loop-guard", script("new"))
	writeBin(t, bin, "loop-guard.prev", script("old"))
	const rev = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := saveUpgradeState(bin, UpgradeState{Target: rev, Names: []string{"loop-runner", "loop-guard"}}); err != nil {
		t.Fatal(err)
	}
	// Another build (the old one, after the rollback) never rolls back.
	if back, err := CheckRollback(bin, "bbbbbbb"); back || err != nil {
		t.Fatalf("another build rolled back: %v %v", back, err)
	}
	// The new build's first start, and one restart, are allowed.
	for i := 1; i <= UpgradeFailsMax; i++ {
		if back, err := CheckRollback(bin, rev); back || err != nil {
			t.Fatalf("start %d rolled back: %v %v", i, back, err)
		}
	}
	back, err := CheckRollback(bin, rev)
	if !back || err != nil {
		t.Fatalf("third unconfirmed start did not roll back: %v %v", back, err)
	}
	for _, n := range []string{"loop-runner", "loop-guard"} {
		if got := readFile(t, filepath.Join(bin, n)); got != string(script("old")) {
			t.Fatalf("%s not restored: %q", n, got)
		}
	}
	st, _ := loadUpgradeState(bin)
	if st.Target != "" || st.Fails[rev] != UpgradeFailsMax || st.Notice == nil || st.Notice.Revision != rev {
		t.Fatalf("state after rollback: %+v", st)
	}
	// No state at all: nothing to do.
	if back, err := CheckRollback(t.TempDir(), rev); back || err != nil {
		t.Fatalf("no state: %v %v", back, err)
	}
}

// upgradeRig is a rig whose demo repo is the loop (qa_after_deploy), with main at before and after
// on the remote, and a bin dir holding the old loop-runner and loop-guard.
type upgradeRig struct {
	*rig
	before, after string
	bin           string
	builds        int
}

func newUpgradeRig(t *testing.T) *upgradeRig {
	g := newRig(t, fakeclaude.Good)
	rc := g.r.Cfg.Repos["demo"]
	rc.QAAfterDeploy = true
	g.r.Cfg.Repos["demo"] = rc
	clone := filepath.Join(t.TempDir(), "clone")
	gitT(t, filepath.Dir(clone), "clone", "-q", g.remote, clone)
	u := &upgradeRig{rig: g, before: gitT(t, clone, "rev-parse", "HEAD"), bin: t.TempDir()}
	os.WriteFile(filepath.Join(clone, "x.txt"), []byte("x"), 0o644)
	gitT(t, clone, "add", "x.txt")
	gitT(t, clone, "commit", "-q", "-m", "x")
	gitT(t, clone, "push", "-q", "origin", "main")
	u.after = gitT(t, clone, "rev-parse", "HEAD")
	writeBin(t, u.bin, "loop-runner", script("old"))
	writeBin(t, u.bin, "loop-guard", script("old"))
	g.r.BinDir = u.bin
	// The build prints the revision it was asked for, as the real `loop-runner version` does.
	g.r.UpgradeBuild = func(_ context.Context, rev, out string, names []string) error {
		u.builds++
		for _, n := range names {
			writeBin(t, out, n, script("loop-runner "+rev))
		}
		return nil
	}
	return u
}

func (u *upgradeRig) failed() (store.Event, bool) {
	e, ok, err := u.st.LastEvent(u.ctx, store.KindLoopFailed)
	if err != nil {
		u.t.Fatal(err)
	}
	return e, ok
}

func TestUpgradeToLoopdsNewerBuild(t *testing.T) {
	u := newUpgradeRig(t)
	u.loopdBuild.Set(u.after, "")
	u.r.Revision = u.before
	u.r.Upgrade(u.ctx)
	if got := readFile(t, filepath.Join(u.bin, "loop-runner")); got != string(script("loop-runner "+u.after)) {
		t.Fatalf("loop-runner not swapped: %q; log:\n%s", got, u.logs.String())
	}
	for _, n := range []string{"loop-runner", "loop-guard"} {
		if got := readFile(t, filepath.Join(u.bin, n+".prev")); got != string(script("old")) {
			t.Fatalf("%s.prev: %q", n, got)
		}
	}
	if !u.r.Draining() {
		t.Fatal("not draining after the swap")
	}
	st, _ := loadUpgradeState(u.bin)
	if st.Target != u.after || len(st.Names) != 2 {
		t.Fatalf("state: %+v", st)
	}
	// The new build, once it reaches loopd, confirms the upgrade: no rollback at its next start.
	u.r.draining.Store(false)
	u.r.Revision = u.after
	u.r.Upgrade(u.ctx)
	if st, _ := loadUpgradeState(u.bin); st.Target != "" {
		t.Fatalf("not confirmed: %+v", st)
	}
	if back, _ := CheckRollback(u.bin, u.after); back {
		t.Fatal("rolled back a confirmed build")
	}
}

// A busy runner (#: the dev box's 8 slots never went idle, so it stayed on its old build all day)
// builds the new build at its first check, then claims nothing new; it swaps and drains once its
// live runs end, without building again.
func TestUpgradeOnABusyRunner(t *testing.T) {
	u := newUpgradeRig(t)
	u.loopdBuild.Set(u.after, "")
	u.r.Revision = u.before
	id := u.toBuild("an item")
	held := func(what string) {
		t.Helper()
		u.r.Upgrade(u.ctx)
		if got := readFile(t, filepath.Join(u.bin, "loop-runner")); u.builds != 1 || got != string(script("old")) || u.r.Draining() {
			t.Fatalf("%s: built %d, loop-runner %q, draining %v; log:\n%s", what, u.builds, got, u.r.Draining(), u.logs.String())
		}
		if !u.r.upgradeHold.Load() {
			t.Fatalf("%s: still claiming with a build waiting", what)
		}
	}
	u.r.runMu.RLock() // a claim with its run in flight
	held("live run")
	if claimed, err := u.r.ClaimAndRun(u.ctx); claimed || err != nil {
		t.Fatalf("claimed with an upgrade waiting: %v %v", claimed, err)
	}
	held("live run, next check")
	u.r.runMu.RUnlock()
	u.r.live = map[int64]*liveRun{7: {lease: "l", ended: make(chan struct{})}} // a run's cleanup
	held("run still ending")
	u.r.live = nil
	u.r.Upgrade(u.ctx)
	if got := readFile(t, filepath.Join(u.bin, "loop-runner")); u.builds != 1 || got != string(script("loop-runner "+u.after)) || !u.r.Draining() {
		t.Fatalf("idle: built %d, loop-runner %q, draining %v", u.builds, got, u.r.Draining())
	}
	if u.item(id).Item.Stage != "build" {
		t.Fatal("the item was claimed during the upgrade")
	}
	if left, _ := filepath.Glob(filepath.Join(u.bin, ".upgrade-*")); len(left) > 0 {
		t.Fatalf("build dir left: %v", left)
	}
}

// loopd moving back off the build prepared (a revert) lets the runner claim again.
func TestUpgradeDroppedWhenLoopdMovesOn(t *testing.T) {
	u := newUpgradeRig(t)
	u.loopdBuild.Set(u.after, "")
	u.r.Revision = u.before
	u.r.runMu.RLock()
	u.r.Upgrade(u.ctx)
	u.r.runMu.RUnlock()
	if !u.r.upgradeHold.Load() {
		t.Fatal("no hold with a build waiting")
	}
	u.loopdBuild.Set(u.before, "")
	u.r.Upgrade(u.ctx)
	if u.r.upgradeHold.Load() || u.r.prepared != nil {
		t.Fatal("still holding claims for a build loopd no longer runs")
	}
	if left, _ := filepath.Glob(filepath.Join(u.bin, ".upgrade-*")); len(left) > 0 {
		t.Fatalf("build dir left: %v", left)
	}
}

// An upgrade holds the claims off: no lane claims while it builds and swaps.
func TestNoClaimDuringAnUpgrade(t *testing.T) {
	u := newUpgradeRig(t)
	id := u.toBuild("an item")
	u.r.runMu.Lock()
	if claimed, err := u.r.ClaimAndRun(u.ctx); claimed || err != nil {
		t.Fatalf("claimed during an upgrade: %v %v", claimed, err)
	}
	u.r.runMu.Unlock()
	if !u.runOnce() || u.item(id).Item.Stage == "build" {
		t.Fatalf("not claimed once the upgrade let go: stage %s", u.item(id).Item.Stage)
	}
}

// The real build path: the mirror holds this repo, buildFromMirror builds the shipped binaries at
// HEAD with CGO off, and the real loop-runner passes the smoke test and is swapped in.
func TestUpgradeBuildsTheRealLoopRunner(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the loop's binaries")
	}
	u := newUpgradeRig(t)
	top := gitT(t, ".", "rev-parse", "--show-toplevel")
	rev := gitT(t, top, "rev-parse", "HEAD")
	key, repo := u.r.loopRepo()
	mirror := u.r.mirrorPath(key)
	os.RemoveAll(mirror)
	gitT(t, top, "clone", "-q", "--mirror", top, mirror)
	u.r.UpgradeBuild = nil
	names, step, err := u.r.upgradeTo(u.ctx, key, repo, rev)
	if err != nil {
		t.Fatalf("step %q: %v", step, err)
	}
	if len(names) != 2 {
		t.Fatalf("swapped %v", names)
	}
	out, err := exec.Command(filepath.Join(u.bin, "loop-runner"), "version").Output()
	if err != nil || strings.TrimSpace(string(out)) != "loop-runner "+rev {
		t.Fatalf("swapped-in loop-runner says %q (%v), want loop-runner %s", out, err, rev)
	}
}

func TestUpgradeNeverDowngrades(t *testing.T) {
	for _, c := range []struct{ name, loopd, own string }{
		{"same build", "after", "after"},
		{"loopd behind", "before", "after"},
		{"loopd's revision unknown", "", "before"},
		{"own revision unknown", "after", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := newUpgradeRig(t)
			pick := map[string]string{"before": u.before, "after": u.after, "": ""}
			u.loopdBuild.Set(pick[c.loopd], "")
			u.r.Revision = pick[c.own]
			u.r.Upgrade(u.ctx)
			if u.builds != 0 || u.r.Draining() {
				t.Fatalf("built %d, draining %v", u.builds, u.r.Draining())
			}
		})
	}
}

func TestUpgradeFailsTwiceThenSaysSo(t *testing.T) {
	u := newUpgradeRig(t)
	u.loopdBuild.Set(u.after, "")
	u.r.Revision = u.before
	u.r.UpgradeBuild = func(context.Context, string, string, []string) error {
		u.builds++
		return errors.New("go: not found")
	}
	u.r.Upgrade(u.ctx)
	if _, ok := u.failed(); ok {
		t.Fatal("told loopd after one failure")
	}
	u.r.Upgrade(u.ctx)
	e, ok := u.failed()
	if !ok || e.Data["what"] != "upgrade" || e.Data["step"] != "build" || e.Data["revision"] != u.after || e.Actor != "runner:devbox" {
		t.Fatalf("second failure: %v %+v", ok, e)
	}
	u.r.Upgrade(u.ctx)
	if u.builds != 2 {
		t.Fatalf("tried the failed revision again: %d builds", u.builds)
	}
	if got := readFile(t, filepath.Join(u.bin, "loop-runner")); got != string(script("old")) || u.r.Draining() {
		t.Fatalf("old build not kept: %q, draining %v", got, u.r.Draining())
	}
}

func TestUpgradeSmokeTestKeepsTheOldBuild(t *testing.T) {
	u := newUpgradeRig(t)
	u.loopdBuild.Set(u.after, "")
	u.r.Revision = u.before
	u.r.UpgradeBuild = func(_ context.Context, rev, out string, names []string) error {
		for _, n := range names {
			writeBin(t, out, n, []byte("#!/bin/sh\nexit 2\n")) // a bad binary
		}
		return nil
	}
	u.r.Upgrade(u.ctx)
	u.r.Upgrade(u.ctx)
	if got := readFile(t, filepath.Join(u.bin, "loop-runner")); got != string(script("old")) || u.r.Draining() {
		t.Fatalf("bad build swapped in: %q", got)
	}
	if _, err := os.Stat(filepath.Join(u.bin, "loop-runner.prev")); err == nil {
		t.Fatal("a .prev without a swap")
	}
	if e, ok := u.failed(); !ok || e.Data["step"] != "smoke test (loop-runner version)" {
		t.Fatalf("not told: %v %+v", ok, e)
	}
}

func TestUpgradeTellsARollback(t *testing.T) {
	u := newUpgradeRig(t)
	saveUpgradeState(u.bin, UpgradeState{Notice: &UpgradeNotice{What: "upgrade", Step: "start (rolled back to the old build)", Revision: u.after},
		Fails: map[string]int{u.after: UpgradeFailsMax}})
	u.loopdBuild.Set(u.after, "")
	u.r.Revision = u.before
	u.r.Upgrade(u.ctx)
	if e, ok := u.failed(); !ok || e.Data["step"] != "start (rolled back to the old build)" {
		t.Fatalf("rollback not told: %v %+v", ok, e)
	}
	if st, _ := loadUpgradeState(u.bin); st.Notice != nil || u.builds != 0 {
		t.Fatalf("notice kept or the bad build retried: %+v, %d builds", st, u.builds)
	}
}

type fakeDeploys struct {
	LandGitHub
	run DeployRun
}

func (f *fakeDeploys) LastDeploy(context.Context, string) (DeployRun, error) { return f.run, nil }

func TestUpgradeReportsAFailedDeployOnce(t *testing.T) {
	u := newUpgradeRig(t)
	u.r.Revision = u.before
	u.loopdBuild.Set(u.before, "")
	f := &fakeDeploys{run: DeployRun{ID: 9, SHA: u.after, Conclusion: "success"}}
	u.r.Land = f
	u.r.Upgrade(u.ctx)
	if _, ok := u.failed(); ok {
		t.Fatal("told a green deploy")
	}
	f.run = DeployRun{ID: 10, SHA: u.after, Conclusion: "failure", Step: "deploy: flyctl deploy"}
	u.r.Upgrade(u.ctx)
	u.r.Upgrade(u.ctx)
	e, ok := u.failed()
	if !ok || e.Data["what"] != "deploy" || e.Data["step"] != "deploy: flyctl deploy" {
		t.Fatalf("deploy failure: %v %+v", ok, e)
	}
	evs, err := u.st.EventsBetween(u.ctx, t0.Add(-1), u.loopdClk.Now().Add(1))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		if e.Kind == store.KindLoopFailed {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("told %d times", n)
	}
}

func TestFailedStep(t *testing.T) {
	j := `{"jobs":[{"name":"deploy","steps":[{"name":"checkout","conclusion":"success"},{"name":"flyctl deploy (twice)","conclusion":"failure"},{"name":"healthz","conclusion":"skipped"}]}]}`
	if got := FailedStep([]byte(j)); got != "deploy: flyctl deploy (twice)" {
		t.Fatalf("got %q", got)
	}
	if got := FailedStep([]byte("nope")); got != "" {
		t.Fatalf("bad json: %q", got)
	}
}

func TestMainResultIgnoresTheLoopDeploy(t *testing.T) {
	runs := []WorkflowRun{
		{Workflow: "ci", Status: "completed", Conclusion: "success"},
		{Workflow: DeployWorkflow, Status: "completed", Conclusion: "failure"},
	}
	if res, failing := MainResult(runs); res != "green" || failing != nil {
		t.Fatalf("a failed deploy made main %s %v", res, failing)
	}
	runs[1].Status = "in_progress"
	if res, _ := MainResult(runs); res != "green" {
		t.Fatalf("a running deploy held main's result: %q", res)
	}
	if res, _ := MainResult(runs[1:]); res != "" {
		t.Fatalf("only a deploy run: %q", res)
	}
}

// A swap that fails twice tells loopd as a build failure does (#132).
func TestUpgradeSwapFailsTwiceThenSaysSo(t *testing.T) {
	u := newUpgradeRig(t)
	u.loopdBuild.Set(u.after, "")
	u.r.Revision = u.before
	// loop-guard.prev a non-empty directory: the old loop-guard cannot move aside.
	os.MkdirAll(filepath.Join(u.bin, "loop-guard.prev", "x"), 0o755)
	u.r.Upgrade(u.ctx)
	if _, ok := u.failed(); ok {
		t.Fatal("told loopd after one failure")
	}
	u.r.Upgrade(u.ctx)
	e, ok := u.failed()
	if !ok || e.Data["what"] != "upgrade" || e.Data["step"] != "swap" || e.Data["revision"] != u.after {
		t.Fatalf("second swap failure: %v %+v; log:\n%s", ok, e, u.logs.String())
	}
	if got := readFile(t, filepath.Join(u.bin, "loop-runner")); got != string(script("old")) || u.r.Draining() {
		t.Fatalf("old build not kept: %q, draining %v", got, u.r.Draining())
	}
}

// A build dir a crash left behind (.upgrade-*) is swept at the runner's first upgrade check (#132).
func TestUpgradeSweepsStaleBuildDirs(t *testing.T) {
	u := newUpgradeRig(t)
	u.loopdBuild.Set(u.before, "")
	u.r.Revision = u.before
	stale := filepath.Join(u.bin, ".upgrade-123")
	os.Mkdir(stale, 0o755)
	writeBin(t, stale, "loop-runner", script("half"))
	u.r.Upgrade(u.ctx)
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale build dir kept: %v", err)
	}
}

// A runner holding its claims for an upgrade says so to loopd, which shows it as the runner's
// state, and clears it once the hold ends (#132).
func TestUpgradeHoldIsARunnerState(t *testing.T) {
	u := newUpgradeRig(t)
	u.loopdBuild.Set(u.after, "")
	u.r.Revision = u.before
	state := func() string {
		t.Helper()
		sts, err := u.st.RunnerStates(u.ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range sts {
			if s.Name == "devbox" {
				return s.State
			}
		}
		return ""
	}
	u.r.runMu.RLock()
	u.r.Upgrade(u.ctx)
	u.r.runMu.RUnlock()
	if got := state(); got != RunnerUpgrading {
		t.Fatalf("held: state %q", got)
	}
	u.loopdBuild.Set(u.before, "")
	u.r.Upgrade(u.ctx)
	if got := state(); got != "" {
		t.Fatalf("hold dropped: state %q", got)
	}
}
