package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The loop deploys itself (docs/decisions/2026-12-23-loop-deploys-itself.md). CI's loop-deploy
// workflow deploys loopd to fly after every green main; each runner then follows loopd: when
// loopd's revision (GET /version) is a descendant of its own, it builds that revision from its
// mirror of jarvis-loop, smoke-tests it, swaps its binaries in (keeping each old one as
// <name>.prev) and drains, so the service manager starts the new build once the live runs end.
// A new build that never reaches loopd is rolled back by CheckRollback at its third start. A
// failure reaches the user only the second time, as one line in #loop (Client.LoopFailed).

// DeployWorkflow is the name of jarvis-loop's workflow that deploys loopd (loop-deploy.yml).
const DeployWorkflow = "loop-deploy"

// LoopSlug is jarvis-loop's repo: the runner builds its upgrades from it.
const LoopSlug = "alexberardi/jarvis-loop"

// Shipped are the binaries a runner ships with. Those next to loop-runner are upgraded together.
var Shipped = []string{"loop-runner", "loop", "loop-guard", "loop-harness", "loop-sandbox"}

// UpgradeFailsMax is how often an upgrade to one revision may fail before the runner says so and
// stops trying that revision.
const UpgradeFailsMax = 2

// UpgradeState is the upgrade's record next to the binaries (UpgradeStateFile): it outlives the
// process the upgrade replaced.
type UpgradeState struct {
	// Target is the revision swapped in and not yet confirmed (its runner has not reached loopd);
	// Names the binaries swapped, each with its old build at <name>.prev; Starts how often the new
	// build started unconfirmed.
	Target string   `json:"target,omitempty"`
	Names  []string `json:"names,omitempty"`
	Starts int      `json:"starts,omitempty"`
	// Fails counts the failed upgrades per revision; at UpgradeFailsMax the revision is skipped.
	Fails map[string]int `json:"fails,omitempty"`
	// Notice is a failure still to tell loopd (a rollback is found by the old build).
	Notice *UpgradeNotice `json:"notice,omitempty"`
	// DeployRun is the last failed loop-deploy run told to loopd.
	DeployRun int64 `json:"deploy_run,omitempty"`
}

// UpgradeNotice is a Client.LoopFailed call.
type UpgradeNotice struct {
	What     string `json:"what"`
	Step     string `json:"step"`
	Revision string `json:"revision"`
}

// UpgradeStateFile is the upgrade's record in the binaries' directory.
const UpgradeStateFile = "loop-runner.upgrade.json"

func loadUpgradeState(binDir string) (UpgradeState, error) {
	var st UpgradeState
	b, err := os.ReadFile(filepath.Join(binDir, UpgradeStateFile))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(b, &st)
}

func saveUpgradeState(binDir string, st UpgradeState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := filepath.Join(binDir, UpgradeStateFile+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(binDir, UpgradeStateFile))
}

// CheckRollback runs at the start of a runner built from rev, before anything else: a new build
// that starts a third time without having reached loopd (it crashed, or its config does not load)
// puts the old binaries back, records the failure to tell loopd, and says so: the caller then
// exits for the service manager to start the old build.
func CheckRollback(binDir, rev string) (bool, error) {
	st, err := loadUpgradeState(binDir)
	if err != nil || st.Target == "" || st.Target != rev {
		return false, err
	}
	st.Starts++
	if st.Starts <= UpgradeFailsMax {
		return false, saveUpgradeState(binDir, st)
	}
	for _, n := range st.Names {
		if err := os.Rename(filepath.Join(binDir, n+".prev"), filepath.Join(binDir, n)); err != nil {
			return false, fmt.Errorf("rollback of %s: %w", n, err)
		}
	}
	if st.Fails == nil {
		st.Fails = map[string]int{}
	}
	st.Fails[st.Target] = UpgradeFailsMax
	st.Notice = &UpgradeNotice{What: "upgrade", Step: "start (rolled back to the old build)", Revision: st.Target}
	st.Target, st.Names, st.Starts = "", nil, 0
	return true, saveUpgradeState(binDir, st)
}

// upgradeLoop checks for an upgrade every poll until ctx ends (a drain ends it too).
func (r *Runner) upgradeLoop(ctx context.Context) {
	for ctx.Err() == nil {
		r.Upgrade(ctx)
		t := r.Clock.NewTimer(time.Duration(r.Config().PollSeconds) * time.Second)
		select {
		case <-ctx.Done():
		case <-t.C():
		}
		t.Stop()
	}
}

// Upgrade is one pass: tell loopd a failure still untold, confirm this build once it reaches
// loopd, report a failed loop deploy (a runner that lands), and upgrade to loopd's revision when
// it is newer than this build: it builds at once, then claims nothing new until no run is live,
// swaps and drains (a busy runner upgrades within its longest live run, not at an idle moment).
func (r *Runner) Upgrade(ctx context.Context) {
	if r.BinDir == "" || r.Draining() {
		return
	}
	st, err := loadUpgradeState(r.BinDir)
	if err != nil {
		r.Log.Warn("upgrade: state", "err", err)
		return
	}
	save := func() {
		if err := saveUpgradeState(r.BinDir, st); err != nil {
			r.Log.Warn("upgrade: save state", "err", err)
		}
	}
	if n := st.Notice; n != nil {
		if err := r.Client.LoopFailed(ctx, n.What, n.Step, n.Revision); err != nil {
			r.Log.Warn("upgrade: tell loopd", "err", err)
			return
		}
		st.Notice = nil
		save()
	}
	b, err := r.Client.Version(ctx)
	if err != nil {
		return // loopd unreachable: nothing to compare, and this build is not confirmed
	}
	if st.Target != "" && st.Target == r.Revision {
		r.Log.Info("upgrade: this build reached loopd; the upgrade stands", "revision", short7(r.Revision))
		st.Target, st.Names, st.Starts = "", nil, 0
		save()
	}
	if r.reportDeployFailure(ctx, &st) {
		save()
	}
	rev := b.Revision
	if r.Revision == "" || rev == "" || rev == r.Revision || st.Fails[rev] >= UpgradeFailsMax {
		r.dropPrepared() // loopd moved off the build prepared: claim again
		return
	}
	key, repo := r.loopRepo()
	newer, err := r.buildContains(ctx, key, repo, r.Revision, rev)
	if err != nil || !newer {
		if err != nil {
			r.Log.Warn("upgrade: is loopd's build newer", "revision", short7(rev), "err", err)
		}
		r.dropPrepared()
		return // never a downgrade, nor a side branch
	}
	log := r.Log.With("revision", short7(rev), "runner_revision", short7(r.Revision))
	// Build first, while the live runs go on: a busy runner (8 slots, always one run live) never
	// had an idle moment to build in, and stayed on its old build all day (2026-12-24).
	if p := r.prepared; p == nil || p.rev != rev {
		r.dropPrepared()
		log.Info("upgrade: loopd runs a newer build; building it")
		out, names, step, err := r.buildUpgrade(ctx, key, repo, rev)
		if err != nil {
			r.upgradeFailed(ctx, &st, rev, step, err, log)
			save()
			return
		}
		r.prepared = &preparedUpgrade{rev: rev, out: out, names: names}
		log.Info("upgrade: built; claiming nothing new until the live runs end, then swapping")
		// Claim nothing new: the live runs end within the run cap, then the swap and the restart.
		r.upgradeHold.Store(true)
		// The board and the brief show the hold, so the items it leaves waiting do not just look stuck.
		if err := r.Client.SetState(ctx, RunnerUpgrading); err != nil {
			log.Warn("upgrade: tell loopd the claims are held", "err", err)
		}
	}
	// Swap only on an idle runner: live runs exec loop-guard and loop on every tool call. Holding
	// runMu keeps new claims off (claimAndRunIn) until the drain stops them for good.
	if !r.runMu.TryLock() {
		log.Debug("upgrade: built; waiting for the live runs to end")
		return
	}
	defer r.runMu.Unlock()
	r.liveMu.Lock()
	busy := len(r.live) > 0
	r.liveMu.Unlock()
	if busy {
		log.Debug("upgrade: built; waiting for the live runs' cleanup to end")
		return
	}
	p := r.prepared
	names, step, err := r.swapUpgrade(p.out, p.names)
	r.dropPrepared()
	if err != nil {
		r.upgradeFailed(ctx, &st, rev, step, err, log)
		save()
		return
	}
	st.Target, st.Names, st.Starts = rev, names, 0
	save()
	log.Info("upgrade: swapped in the new build (the old one is <name>.prev); draining", "binaries", names)
	if err := r.Drain(ctx); err != nil {
		log.Warn("upgrade: drain", "err", err)
	}
}

// loopRepo is jarvis-loop as this runner's config has it, or from GitHub when its config has no
// repo with qa_after_deploy (a Mac runner without loop work).
func (r *Runner) loopRepo() (string, RepoConfig) {
	cfg := r.Config()
	for _, k := range slices.Sorted(maps.Keys(cfg.Repos)) {
		if cfg.Repos[k].QAAfterDeploy {
			return k, cfg.Repos[k]
		}
	}
	if k, repo, ok := cfg.Repo(LoopSlug); ok {
		return k, repo
	}
	return LoopSlug, RepoConfig{Slug: LoopSlug, Remote: "https://github.com/" + LoopSlug + ".git", Base: "main"}
}

// preparedUpgrade is a new build waiting for the runner to be idle (Upgrade): rev's binaries
// (names) in out, next to the old ones.
type preparedUpgrade struct {
	rev, out string
	names    []string
}

// upgradeFailed counts a failed upgrade to rev at step; at UpgradeFailsMax it tells loopd (or
// keeps the notice for the next pass when loopd cannot be told now).
func (r *Runner) upgradeFailed(ctx context.Context, st *UpgradeState, rev, step string, err error, log *slog.Logger) {
	if st.Fails == nil {
		st.Fails = map[string]int{}
	}
	st.Fails[rev]++
	log.Warn("upgrade failed", "step", step, "attempt", st.Fails[rev], "err", err)
	if st.Fails[rev] >= UpgradeFailsMax {
		st.Notice = &UpgradeNotice{What: "upgrade", Step: step, Revision: rev}
		if r.Client.LoopFailed(ctx, "upgrade", step, rev) == nil {
			st.Notice = nil
		}
	}
}

// dropPrepared removes a prepared build (one swapped, or loopd moved on), and any build dir a
// crashed runner left (.upgrade-*), and lets claims go on. Upgrade's first pass calls it, so a
// restart sweeps them too.
func (r *Runner) dropPrepared() {
	r.prepared = nil
	stale, _ := filepath.Glob(filepath.Join(r.BinDir, ".upgrade-*"))
	for _, d := range stale {
		os.RemoveAll(d)
	}
	if r.upgradeHold.Swap(false) {
		if err := r.Client.SetState(context.Background(), ""); err != nil {
			r.Log.Warn("upgrade: tell loopd the claims go on", "err", err)
		}
	}
}

// upgradeTo builds rev, smoke-tests it and swaps it in for the shipped binaries next to
// loop-runner. It names the binaries swapped, or the step that failed.
func (r *Runner) upgradeTo(ctx context.Context, key string, repo RepoConfig, rev string) (names []string, step string, err error) {
	out, names, step, err := r.buildUpgrade(ctx, key, repo, rev)
	if err != nil {
		return nil, step, err
	}
	defer os.RemoveAll(out)
	return r.swapUpgrade(out, names)
}

// buildUpgrade builds rev and smoke-tests it in a new directory next to the shipped binaries
// (out, which the caller removes). It names the binaries built, or the step that failed.
func (r *Runner) buildUpgrade(ctx context.Context, key string, repo RepoConfig, rev string) (out string, names []string, step string, err error) {
	for _, n := range Shipped {
		if _, err := os.Stat(filepath.Join(r.BinDir, n)); err == nil {
			names = append(names, n)
		}
	}
	if !slices.Contains(names, "loop-runner") {
		return "", nil, "build", fmt.Errorf("no loop-runner in %s", r.BinDir)
	}
	// The new build sits next to the old one, so the swap is a rename on one filesystem.
	out, err = os.MkdirTemp(r.BinDir, ".upgrade-")
	if err != nil {
		return "", nil, "build", err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(out)
			out = ""
		}
	}()
	build := r.UpgradeBuild
	if build == nil {
		build = func(ctx context.Context, rev, out string, names []string) error {
			return r.buildFromMirror(ctx, key, repo, rev, out, names)
		}
	}
	if err := build(ctx, rev, out, names); err != nil {
		return "", nil, "build", err
	}
	// The new loop-runner must run and be the build asked for (its vcs stamp).
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	got, err := exec.CommandContext(sctx, filepath.Join(out, "loop-runner"), "version").Output()
	cancel()
	if err != nil {
		return "", nil, "smoke test (loop-runner version)", err
	}
	// `loop-runner version` prints "loop-runner <rev>" (cmd/loop-runner).
	if v := strings.TrimSpace(string(got)); strings.TrimPrefix(v, "loop-runner ") != rev {
		return "", nil, "smoke test (loop-runner version)", fmt.Errorf("the new build says %q, want %s", v, rev)
	}
	for _, n := range names {
		if _, err := os.Stat(filepath.Join(out, n)); err != nil {
			return "", nil, "build", fmt.Errorf("the build made no %s: %w", n, err)
		}
	}
	return out, names, "", nil
}

// swapUpgrade swaps the binaries built in out in for the shipped ones next to loop-runner.
func (r *Runner) swapUpgrade(out string, names []string) ([]string, string, error) {
	// Swap: each old binary to <name>.prev, the new one in; a failure puts back what moved.
	var done []string
	undo := func() {
		for _, n := range done {
			os.Rename(filepath.Join(r.BinDir, n+".prev"), filepath.Join(r.BinDir, n))
		}
	}
	for _, n := range names {
		cur := filepath.Join(r.BinDir, n)
		if err := os.Rename(cur, cur+".prev"); err != nil {
			undo()
			return nil, "swap", err
		}
		done = append(done, n)
		if err := os.Rename(filepath.Join(out, n), cur); err != nil {
			undo()
			return nil, "swap", err
		}
	}
	return names, "", nil
}

// buildFromMirror builds the shipped binaries named at rev into out: a clone of the mirror (so the
// binaries carry rev's vcs stamp, which the deployed reports and the next upgrade read), checked
// out at rev, then `go build` with CGO off for this machine's GOOS/GOARCH.
func (r *Runner) buildFromMirror(ctx context.Context, key string, repo RepoConfig, rev, out string, names []string) error {
	src, err := os.MkdirTemp(r.Config().WorkRoot, "upgrade-src-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(src)
	mirror := r.mirrorPath(key)
	unlock := r.lockMirror(mirror)
	_, err = r.Git.run(ctx, src, "clone", "-q", "--no-checkout", mirror, ".")
	unlock()
	if err != nil {
		return err
	}
	if _, err := r.Git.run(ctx, src, "checkout", "-q", "--detach", rev); err != nil {
		return err
	}
	args := []string{"build", "-o", out + string(filepath.Separator)}
	for _, n := range names {
		args = append(args, "./cmd/"+n)
	}
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = src
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	var buf strings.Builder
	cmd.Stdout, cmd.Stderr = io.Discard, &buf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build: %w: %s", err, clipTail(buf.String(), 500))
	}
	return nil
}

func clipTail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "…" + s[len(s)-n:]
	}
	return s
}

// DeployRuns is what a runner that lands asks GitHub about the loop's deploy (GH).
type DeployRuns interface {
	// LastDeploy is the newest loop-deploy run on main, with the failed step when it failed.
	LastDeploy(ctx context.Context, slug string) (DeployRun, error)
}

// DeployRun is a loop-deploy run.
type DeployRun struct {
	ID         int64
	SHA        string
	Conclusion string
	Step       string // the first failed step, when it failed
}

// reportDeployFailure tells loopd once about a failed loop-deploy run (which already tried the
// deploy twice). Every runner with a GitHub client (r.Land) asks, so several report the same run;
// loopd records one failure per revision (store.LoopFailed). It says whether st changed.
func (r *Runner) reportDeployFailure(ctx context.Context, st *UpgradeState) bool {
	dr, ok := r.Land.(DeployRuns)
	if !ok || r.Land == nil {
		return false
	}
	_, repo := r.loopRepo()
	run, err := dr.LastDeploy(ctx, repo.Slug)
	if err != nil || run.Conclusion != "failure" || run.ID == st.DeployRun {
		return false
	}
	step := run.Step
	if step == "" {
		step = "unknown"
	}
	if err := r.Client.LoopFailed(ctx, "deploy", step, run.SHA); err != nil {
		r.Log.Warn("deploy failure: tell loopd", "run", run.ID, "err", err)
		return false
	}
	st.DeployRun = run.ID
	return true
}
