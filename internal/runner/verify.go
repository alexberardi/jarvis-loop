package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// The runner's verify step (docs/phases/06b-all-repos.md, option 3 of
// docs/decisions/2026-10-15-runner-choices.md): after a build agent returns ready_for_pr and the
// runner has checked its commit against git, and before anything is pushed, the runner itself runs
// the repo's configured verify steps, outside the agent's sandbox. The commands come from the
// runner's config only; the agent can neither skip nor fake them, and a failure sends the build
// back with the log.

// VerifyLockWait is how long a run waits for another verify on this machine before giving up.
const VerifyLockWait = 30 * time.Minute

// verifyLogTail is how much of a step's output is kept as its log evidence and in the notes.
const (
	verifyLogLines = 80
	verifyLogBytes = 16 << 10
)

// errVerifyStopped: loopd asked to stop, the lease is gone, or the runner is shutting down. The
// build's commits stay in the runner's mirror; nothing is reported or pushed.
var errVerifyStopped = errors.New("verify stopped")

// VerifyResult is how one verify step went.
type VerifyResult struct {
	Name string
	// Skipped says why the step did not run ("" when it ran).
	Skipped  string
	ExitCode int
	TimedOut bool
	// Err is a problem running the step or collecting its output (the step counts as failed).
	Err     string
	Seconds int
	// Log is the tail of its output; LogFile that tail as an evidence file, Evidence the files the
	// step wrote to LOOP_EVIDENCE_DIR (named for upload: verify-<n>-<file>).
	Log      string
	LogFile  EvidenceFile
	Evidence []EvidenceFile
	// Masked is the verify_mask path a failed step could not read ("" for none): the fence hid it,
	// so the failure is the runner's config, not the change.
	Masked string
	// Retried is the first try's status when the step failed on its environment and ran again
	// after a purge ("" when it ran once).
	Retried string
	// Regressed and Flaky are a pipeline or pytest step's (pipelineverify.go, pytestverify.go) confirmed regressions and the
	// suspects that did not confirm (not counted).
	Regressed []string
	Flaky     []string
	// FailsOnBase are what the step failed that failed on the change's merge base BaseSHA too, on
	// this runner (basecheck.go): main's failure, not the change's, so the step counts as passed.
	FailsOnBase []string
	BaseSHA     string
	// Cmd is the step's own command (the first word of its run, past VAR= assignments): the only
	// program whose "not found" VerifyConfigReason blames on runner.json.
	Cmd string `json:"-"`
}

// Passed reports whether the step passed (a skipped step passes).
func (v VerifyResult) Passed() bool {
	return v.Skipped != "" || len(v.FailsOnBase) > 0 || v.Err == "" && !v.TimedOut && v.ExitCode == 0
}

// Status is the step's result in a few words.
func (v VerifyResult) Status() string {
	if v.Retried != "" {
		w := v
		w.Retried = ""
		return w.Status() + " on the second try (the first " + v.Retried + ")"
	}
	if len(v.FailsOnBase) > 0 {
		how := fmt.Sprintf("exit %d, %s", v.ExitCode, duration(v.Seconds))
		if v.TimedOut {
			how = "timed out after " + duration(v.Seconds)
		}
		return fmt.Sprintf("passed (fails on main too: %s; %s)", clip(strings.Join(v.FailsOnBase, ", "), 300), how)
	}
	switch {
	case v.Skipped != "":
		return "skipped (" + v.Skipped + ")"
	case v.Err != "":
		return "failed (" + v.Err + ")"
	case v.TimedOut:
		return fmt.Sprintf("timed out after %s", duration(v.Seconds))
	case len(v.Regressed) > 0:
		return fmt.Sprintf("failed (regressed: %s; %s)", clip(strings.Join(v.Regressed, ", "), 300), duration(v.Seconds))
	case v.ExitCode != 0:
		return fmt.Sprintf("failed (exit %d, %s)", v.ExitCode, duration(v.Seconds))
	case len(v.Flaky) > 0:
		return fmt.Sprintf("passed (%s; flaky, not counted: %s)", duration(v.Seconds), clip(strings.Join(v.Flaky, ", "), 300))
	}
	return fmt.Sprintf("passed (%s)", duration(v.Seconds))
}

// firstFailed is the first failed step, or nil.
func firstFailed(rs []VerifyResult) *VerifyResult {
	for i := range rs {
		if !rs[i].Passed() {
			return &rs[i]
		}
	}
	return nil
}

// trustedPaths are the changed paths (new and old) that are one of the repo's deny_write paths,
// under one, or match one as a glob, in order and once each.
func trustedPaths(deny, lines []string) []string {
	paths, err := pipeline.ParseChangedPaths(lines)
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range paths {
		for _, name := range []string{p.Path, p.OldPath} {
			if name != "" && isDenyWrite(deny, name) && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

func isDenyWrite(deny []string, name string) bool {
	for _, d := range deny {
		d = strings.TrimSuffix(filepath.ToSlash(filepath.Clean(d)), "/")
		if name == d || strings.HasPrefix(name, d+"/") || pipeline.GlobMatch(d, name) {
			return true
		}
	}
	return false
}

// regenerates reports whether every trusted path is one of the repo's generated files and their
// generator, run fenced in the worktree at head, leaves the worktree exactly as head has it: the
// agent's bytes are the generator's, so the user need not look (#593). A change to anything else
// trusted (the generator itself) keeps the whole change the user's. The worktree is put back
// either way.
func (r *Runner) regenerates(ctx context.Context, ru *run, head string, paths []string) bool {
	g := ru.repo.Generated
	if g == nil {
		return false
	}
	for _, p := range paths {
		if !slices.ContainsFunc(g.Paths, func(glob string) bool { ok, _ := path.Match(glob, p); return ok }) {
			return false
		}
	}
	if h, err := r.Git.Head(ctx, ru.wt); err != nil || h != head {
		return false
	}
	if st, err := r.Git.run(ctx, ru.wt, "status", "--porcelain", "--untracked-files=all"); err != nil || st != "" {
		return false
	}
	out, err := r.shell(ctx, ru.wt, g.Run, 10*time.Minute)
	st, serr := r.Git.run(ctx, ru.wt, "status", "--porcelain", "--untracked-files=all")
	if st != "" || serr != nil {
		if _, err := r.Git.run(ctx, ru.wt, "reset", "-q", "--hard", head); err != nil {
			r.Log.Warn("putting the worktree back after the generator", "item", ru.item.ID, "err", err)
		}
		if _, err := r.Git.run(ctx, ru.wt, "clean", "-fdq"); err != nil {
			r.Log.Warn("putting the worktree back after the generator", "item", ru.item.ID, "err", err)
		}
	}
	if err != nil || st != "" || serr != nil {
		r.Log.Info("the generated files are not the generator's", "item", ru.item.ID, "err", err, "status", clip(st, 500), "output", clip(out, 500))
		return false
	}
	r.Log.Info("verify trusts the generated files: the generator reproduces them", "item", ru.item.ID, "head", head, "paths", paths)
	return true
}

// trustRefusal is verify refusing a commit that changes trusted files without the approver's OK
// for it: the user must look, and may OK that one commit (pipeline.Trust).
type trustRefusal struct {
	head  string
	paths []string
	// baseFailed is the verify step that failed with the base's version of the trusted files.
	baseFailed string
}

func (e *trustRefusal) Error() string {
	if e.baseFailed == "" {
		return fmt.Sprintf("the change touches %s, one of the files the runner trusts (deny_write); verify does not run the agent's version of it, so the user must look", e.paths[0])
	}
	return fmt.Sprintf("the change touches %s, one of the files the runner trusts (deny_write), and verify %q fails with the base's version of them; verify does not run the agent's version unchecked, so the user must look", e.paths[0], e.baseFailed)
}

// useBaseFiles puts the base's version of paths in the worktree (removing those the base lacks),
// and returns how to put head's back. It refuses when those paths differ from head already.
func (r *Runner) useBaseFiles(ctx context.Context, ru *run, head string, paths []string) (func() error, error) {
	if st, err := r.Git.run(ctx, ru.wt, append([]string{"status", "--porcelain", "--untracked-files=all", "--"}, paths...)...); err != nil || st != "" {
		return nil, fmt.Errorf("the trusted files differ from %s (%v): %s", short7(head), err, clip(st, 300))
	}
	put := func(rev string) error {
		for _, p := range paths {
			if _, err := r.Git.run(ctx, ru.wt, "cat-file", "-e", rev+":"+p); err != nil {
				if err := os.RemoveAll(filepath.Join(ru.wt, p)); err != nil {
					return err
				}
				continue
			}
			if _, err := r.Git.run(ctx, ru.wt, "checkout", "-q", rev, "--", p); err != nil {
				return err
			}
		}
		return nil
	}
	if err := put("refs/remotes/origin/" + ru.repo.Base); err != nil {
		return nil, errors.Join(err, put(head))
	}
	return func() error {
		if err := put(head); err != nil {
			return err
		}
		if st, err := r.Git.run(ctx, ru.wt, append([]string{"status", "--porcelain", "--untracked-files=all", "--"}, paths...)...); err != nil || st != "" {
			return fmt.Errorf("the trusted files differ from %s after putting them back (%v): %s", short7(head), err, clip(st, 300))
		}
		return nil
	}, nil
}

// touchesDenyWrite returns the first changed path (new or old) that is a deny_write path.
func touchesDenyWrite(deny, lines []string) string {
	if ps := trustedPaths(deny, lines); len(ps) > 0 {
		return ps[0]
	}
	return ""
}

// waitResult is how keepAlive ended.
type waitResult int

const (
	waitDone waitResult = iota
	waitTimeout
	waitStopped
)

// keepAlive waits for done while heartbeating the lease (with the verify step it waits on), up to
// limit (0: no limit). It returns waitStopped when loopd says stop, the lease is gone, or the run
// is cancelled (ru.done).
func (r *Runner) keepAlive(ctx context.Context, ru *run, note, step string, done <-chan struct{}, limit time.Duration) waitResult {
	return r.keepAliveIn(ctx, ru, "verify", note, step, done, limit)
}

// keepAliveIn is keepAlive with the activity's phase ("verify", "setup").
func (r *Runner) keepAliveIn(ctx context.Context, ru *run, phase, note, step string, done <-chan struct{}, limit time.Duration) waitResult {
	stepStarted := r.Clock.Now()
	hb := r.Clock.NewTimer(r.heartbeatEvery())
	defer func() { hb.Stop() }()
	var limitC <-chan time.Time
	if limit > 0 {
		lt := r.Clock.NewTimer(limit)
		defer lt.Stop()
		limitC = lt.C()
	}
	for {
		select {
		case <-done:
			return waitDone
		case <-limitC:
			return waitTimeout
		case <-ru.done:
			return waitStopped
		case <-hb.C():
			act := r.stepActivity(phase, step, ru.started, stepStarted)
			act.LockWaitS = ru.lockWaitS(r.Clock.Now())
			stop, err := r.Client.Heartbeat(ctx, ru.lease, note, act)
			var ae *APIError
			if err == nil && stop || errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500 {
				return waitStopped
			}
			if err != nil {
				r.Log.Warn("heartbeat", "item", ru.item.ID, "err", err)
			}
			hb = r.Clock.NewTimer(r.heartbeatEvery())
		}
	}
}

// acquireVerifyLock takes the machine's verify lock (one verify at a time: the GPU model and the
// mobile build dir are single), heartbeating while it waits.
func (r *Runner) acquireVerifyLock(ctx context.Context, ru *run) (func(), error) {
	return r.acquireLock(ctx, ru, r.cfgOf(ru).VerifyLock, "waiting for the verify lock", "another verify")
}

// acquireLock takes the lock file at path, heartbeating with the note wait while it waits (up to
// VerifyLockWait); the wait counts as lock wait (#119). holder names who keeps it, for the error.
func (r *Runner) acquireLock(ctx context.Context, ru *run, path, wait, holder string) (func(), error) {
	if f, err := tryLockFile(path); err != nil {
		return nil, fmt.Errorf("the lock %s: %w", path, err)
	} else if f != nil {
		return func() { closeLock(f) }, nil
	}
	r.Log.Info(wait, "item", ru.item.ID, "lock", path)
	defer r.lockWaiting(ru)()
	var f *os.File
	var lerr error
	got := make(chan struct{})
	go func() {
		f, lerr = lockFile(path)
		close(got)
	}()
	switch r.keepAlive(ctx, ru, wait, wait, got, VerifyLockWait) {
	case waitDone:
	case waitTimeout:
		go func() { <-got; closeLock(f) }()
		return nil, fmt.Errorf("%s held %s for %s", holder, path, VerifyLockWait)
	default:
		go func() { <-got; closeLock(f) }()
		return nil, errVerifyStopped
	}
	if lerr != nil {
		return nil, fmt.Errorf("the lock %s: %w", path, lerr)
	}
	return func() { closeLock(f) }, nil
}

// lockWaiting starts counting a wait of ru on a shared lock (the verify lock, the item's earlier
// run); the func it returns ends it. loopd adds the waits to the run's cap (#119).
func (r *Runner) lockWaiting(ru *run) (done func()) {
	waitStart := r.Clock.Now()
	atomic.StoreInt64(&ru.lockSince, waitStart.UnixNano())
	return func() {
		atomic.AddInt64(&ru.lockWait, int64(r.Clock.Now().Sub(waitStart)))
		atomic.StoreInt64(&ru.lockSince, 0)
	}
}

// lockWaitS is the seconds ru has waited for the verify lock by now, the current wait included.
func (ru *run) lockWaitS(now time.Time) int64 {
	d := time.Duration(atomic.LoadInt64(&ru.lockWait))
	if since := atomic.LoadInt64(&ru.lockSince); since != 0 {
		d += now.Sub(time.Unix(0, since))
	}
	return max(int64(d/time.Second), 0)
}

func closeLock(f *os.File) {
	if f != nil {
		f.Close() // closing the descriptor releases the lock
	}
}

// runVerify runs the repo's verify steps on the build's commit, in order, stopping at the first
// failure. An error is the runner's problem (not the build's): a stop, the lock, a checkout, a
// change to a file verify trusts, or no time left.
func (r *Runner) runVerify(ctx context.Context, ru *run, head string, changed []string) ([]VerifyResult, error) {
	steps := ru.repo.Verify
	if len(steps) == 0 {
		return nil, nil
	}
	if err := r.ProbeFence(); err != nil {
		return nil, fmt.Errorf("verify cannot run: %w", err)
	}
	// baseFirst: the change touches trusted files and nobody OK'd it, so verify first runs the
	// base's version of them on the change (the second check, docs/decisions/2026-12-18-trusted-files-second-check.md).
	var baseFirst []string
	if paths := trustedPaths(ru.repo.DenyWrite, changed); len(paths) > 0 && !r.regenerates(ctx, ru, head, paths) {
		switch {
		case ru.item.Trust.allows(head):
			r.Log.Info("verify runs a trusted-file change on the user's OK", "item", ru.item.ID, "head", head, "by", ru.item.Trust.By)
			ru.trustUsed = head
		default:
			// Another head than the one OK'd: the OK carries only to the same trusted diff.
			switch sum := r.carriedTrust(ctx, ru, head, paths); {
			case sum != "":
				r.Log.Info("the user's OK carries: the trusted files' diff is unchanged", "item", ru.item.ID, "from", ru.item.Trust.HeadSHA, "head", head)
				ru.trustCarried, ru.trustDiffSHA, ru.trustUsed = head, sum, head
			case ru.repo.TrustBaseFirst:
				baseFirst = paths
			default:
				return nil, &trustRefusal{head: head, paths: paths}
			}
		}
	}
	release, err := r.acquireVerifyLock(ctx, ru)
	if err != nil {
		return nil, err
	}
	defer release()
	// An emulator item's steps drive the emulator: never beside another run's harness command (#145).
	releaseEmu, err := r.acquireEmulatorLock(ctx, ru, ru.needsEmulator())
	if err != nil {
		return nil, err
	}
	defer releaseEmu()
	// Stay inside loopd's per-run cap: a verify that would outlive it ends as the runner's own
	// failure, not an overtime. The cap grows by the lock wait, as loopd's does (#119).
	maxRun := r.maxRun(ctx, ru)
	wait := min(time.Duration(atomic.LoadInt64(&ru.lockWait)), pipeline.MaxLockWaitAllowance)
	deadline := ru.started.Add(maxRun - time.Minute + wait)
	if !r.Clock.Now().Before(deadline) {
		return nil, fmt.Errorf("%w: the cap (%d minutes) left no time to verify", errVerifyCapped, int(maxRun.Minutes()))
	}
	paths, _ := pipeline.ParseChangedPaths(changed)
	var out []VerifyResult
	if len(baseFirst) > 0 {
		restore, err := r.useBaseFiles(ctx, ru, head, baseFirst)
		if err != nil {
			return nil, fmt.Errorf("putting the base's trusted files in place: %w", err)
		}
		old, err := r.verifySteps(ctx, ru, steps, head, paths, deadline, len(steps), BaseHarnessPrefix)
		if rerr := restore(); rerr != nil {
			return nil, fmt.Errorf("putting the change's trusted files back: %w", rerr)
		}
		if err != nil {
			return old, err
		}
		if bad := firstFailed(old); bad != nil {
			// The change needs its own version of the harness to pass: that is the user's look.
			return nil, &trustRefusal{head: head, paths: baseFirst, baseFailed: strings.TrimPrefix(bad.Name, BaseHarnessPrefix)}
		}
		r.Log.Info("verify passed with the base's trusted files; now the change's", "item", ru.item.ID, "head", head, "paths", baseFirst)
		out = old
	}
	res, err := r.verifySteps(ctx, ru, steps, head, paths, deadline, 0, "")
	return append(out, res...), err
}

// errVerifyCapped is a verify the run's time cap cut short: the build is fine, the run ran out of
// time. loopd retries it in build (pipeline.ClassVerifyCap, which matches this text), and the runner
// keeps the build's result so the retry only verifies (#230).
var errVerifyCapped = errors.New("the run's time cap cut verify short")

// BaseHarnessPrefix names the verify results of the run with the base's trusted files.
const BaseHarnessPrefix = "base harness: "

// verifySteps runs steps in order on head, stopping at the first failure. Results are numbered
// from offset+1 and named with prefix.
func (r *Runner) verifySteps(ctx context.Context, ru *run, steps []VerifyStep, head string, paths []pipeline.ChangedPath, deadline time.Time, offset int, prefix string) ([]VerifyResult, error) {
	var out []VerifyResult
	for i, st := range steps {
		res := VerifyResult{Name: st.Name}
		if len(st.WhenChanged) > 0 && !anyMatch(st.WhenChanged, paths) {
			res.Skipped = "no changed path matches " + strings.Join(st.WhenChanged, ", ")
			out = append(out, res)
			continue
		}
		limit, capped := st.Timeout(), false
		if !deadline.IsZero() {
			left := deadline.Sub(r.Clock.Now())
			if left <= 0 {
				return out, fmt.Errorf("%w: no time left for verify %q", errVerifyCapped, st.Name)
			}
			if left < limit {
				limit, capped = left, true
			}
		}
		res, err := r.verifyStep(ctx, ru, offset+i+1, st, head, paths, limit, deadline)
		if err == nil && canPurge(ru, st) && verifyEnvFailure(res) {
			// The sandbox did not come up (a home left over, a seeding error): purge and try once
			// more before blaming the change (#327).
			r.Log.Warn("verify failed on its environment; purging and retrying once", "item", ru.item.ID, "step", st.Name, "status", res.Status())
			first := res.Status()
			if !deadline.IsZero() {
				if limit = deadline.Sub(r.Clock.Now()); limit <= 0 {
					return out, fmt.Errorf("%w: no time left to retry verify %q", errVerifyCapped, st.Name)
				}
				capped = limit < st.Timeout()
				limit = min(limit, st.Timeout())
			}
			res, err = r.verifyStep(ctx, ru, offset+i+1, st, head, paths, limit, deadline)
			res.Retried = first
		}
		if err != nil {
			return out, err
		}
		if res.TimedOut && capped {
			return out, fmt.Errorf("%w: verify %q ran into it", errVerifyCapped, st.Name)
		}
		res.Name = prefix + res.Name
		out = append(out, res)
		if !res.Passed() {
			break
		}
	}
	return out, nil
}

// verifyEnvFailure tells whether a failed step never got to test the change: exit 3 (the
// convention for "the harness did not come up", as in PipelineCommand) or envFailure.
func verifyEnvFailure(v VerifyResult) bool {
	return v.Skipped == "" && v.Err == "" && !v.TimedOut && v.Masked == "" &&
		(v.ExitCode == 3 || v.ExitCode != 0 && envFailure(v.ExitCode, v.Log, time.Duration(v.Seconds)*time.Second))
}

// verifyEnv is a verify step's (and its purge's) environment, with sandbox as LOOP_SANDBOX.
func (r *Runner) verifyEnv(ru *run, head, evDir, sandbox string) []string {
	return append(venvEnv(r.agentEnv(), ru.wt),
		"LOOP_ITEM="+strconv.FormatInt(ru.item.ID, 10), "LOOP_HEAD="+head, "LOOP_WORKTREE="+ru.wt,
		"LOOP_EVIDENCE_DIR="+evDir, "LOOP_SANDBOX="+sandbox, "LOOP_REPO="+ru.repo.Slug, "LOOP_BASE="+ru.repo.Base,
		"LOOP_MIRROR="+ru.mirror)
}

// canPurge reports whether this verify step has the repo's harness scripts in a directory it can
// run their down in. The worktree holds them, unless the harness is repo-scoped (harness.repo),
// in which case only a step in that same repo has a checkout of them: for any other step there is
// nothing to purge from, and no point retrying a step that failed on its environment (#546).
func canPurge(ru *run, st VerifyStep) bool {
	h := ru.repo.Harness
	return h != nil && (h.Repo == "" || st.Repo == h.Repo)
}

// harnessDownDir is the directory canPurge's down runs in - the worktree, or the step's own
// checkout (cwd) when it is the harness's repo - and "" when the step cannot purge at all.
func harnessDownDir(ru *run, st VerifyStep, cwd string) string {
	switch {
	case !canPurge(ru, st):
		return ""
	case ru.repo.Harness.Repo == "":
		return ru.wt
	}
	return cwd
}

// purgeSandboxes runs the repo's harness down in scriptDir (see harnessDownDir) for the build
// agent's sandbox name and for verify's, one after the other, and waits for each: a home left by
// the agent's harness or an earlier verify would otherwise make the step's up re-seed it and fail
// (#327). A down that fails or times out is logged, not fatal (there may be nothing to take down).
// An empty scriptDir means no directory in this run holds the scripts; it says so instead of
// running a command that cannot be there, whose non-zero exit would read as "nothing to take
// down" (#546).
func (r *Runner) purgeSandboxes(ctx context.Context, ru *run, dir, head, evDir, scriptDir string, limit time.Duration) error {
	h := ru.repo.Harness
	if h == nil {
		return nil
	}
	if scriptDir == "" {
		r.Log.Warn("verify: the harness down cannot purge here (its scripts are in another repo; give this step repo: "+h.Repo+" to let it)",
			"item", ru.item.ID, "harness_repo", h.Repo)
		return nil
	}
	if t := h.Timeout(); limit <= 0 || t < limit {
		limit = t
	}
	logf, err := os.OpenFile(filepath.Join(dir, "purge.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	for _, name := range []string{ru.sandbox, ru.verifySandbox} {
		fmt.Fprintf(logf, "[down %s]\n", name)
		cmd, err := r.fence(scriptDir, h.Down, r.verifyEnv(ru, head, evDir, name), []string{dir})
		if err != nil {
			return fmt.Errorf("the harness down cannot run fenced: %w", err)
		}
		cmd.Stdout, cmd.Stderr = logf, logf
		ownGroup(cmd)
		if err := cmd.Start(); err != nil {
			r.Log.Warn("verify: harness down could not start", "item", ru.item.ID, "sandbox", name, "err", err)
			continue
		}
		pid := cmd.Process.Pid
		exited := make(chan struct{})
		var state *os.ProcessState
		go func() {
			state, _ = cmd.Process.Wait()
			close(exited)
		}()
		w := r.keepAlive(ctx, ru, "verify: harness down "+name, "harness down", exited, limit)
		if w != waitDone {
			_ = signalGroup(pid, syscall.SIGTERM)
			grace := r.Clock.NewTimer(r.killGrace())
			select {
			case <-exited:
			case <-grace.C():
			}
			grace.Stop()
		}
		_ = signalGroup(pid, syscall.SIGKILL)
		<-exited
		switch {
		case w == waitStopped:
			return errVerifyStopped
		case w == waitTimeout:
			r.Log.Warn("verify: harness down timed out", "item", ru.item.ID, "sandbox", name, "after", limit)
		case state != nil && state.ExitCode() != 0:
			r.Log.Info("verify: harness down failed (nothing to take down?)", "item", ru.item.ID, "sandbox", name, "exit", state.ExitCode())
		}
	}
	return nil
}

func anyMatch(globs []string, paths []pipeline.ChangedPath) bool {
	for _, p := range paths {
		for _, g := range globs {
			if pipeline.GlobMatch(g, p.Path) || p.OldPath != "" && pipeline.GlobMatch(g, p.OldPath) {
				return true
			}
		}
	}
	return false
}

// verifyStep runs one step: in the worktree, or a fresh checkout of another configured repo at its
// base; output to a log in the run dir; files from LOOP_EVIDENCE_DIR collected.
func (r *Runner) verifyStep(ctx context.Context, ru *run, n int, st VerifyStep, head string, paths []pipeline.ChangedPath, limit time.Duration, deadline time.Time) (VerifyResult, error) {
	res := VerifyResult{Name: st.Name, Cmd: stepCmd(st.Run)}
	tag := fmt.Sprintf("verify-%d-%s", n, Slug(st.Name))
	dir := filepath.Join(ru.dir, "verify", tag)
	evDir := filepath.Join(dir, "evidence")
	if err := os.MkdirAll(evDir, 0o700); err != nil {
		return res, err
	}
	cwd := ru.wt
	if st.Repo != "" {
		rc, ok := r.cfgOf(ru).Repos[st.Repo]
		if !ok {
			return res, fmt.Errorf("verify %q: repo %q is not configured", st.Name, st.Repo)
		}
		mirror := r.mirrorPath(st.Repo)
		cwd = filepath.Join(r.cfgOf(ru).WorkRoot, fmt.Sprintf("%d-verify-%s", ru.item.ID, Slug(st.Repo)))
		unlock := r.lockMirror(mirror)
		err := r.Git.EnsureMirror(ctx, mirror, rc)
		if err == nil {
			err = r.Git.AddDetached(ctx, mirror, cwd, "refs/remotes/origin/"+rc.Base)
		}
		unlock()
		if err != nil {
			return res, fmt.Errorf("verify %q: checking out %s: %w", st.Name, st.Repo, err)
		}
		defer func() {
			unlock := r.lockMirror(mirror)
			r.Git.RemoveWorktree(context.WithoutCancel(ctx), mirror, cwd)
			unlock()
		}()
	}
	if err := r.purgeSandboxes(ctx, ru, dir, head, evDir, harnessDownDir(ru, st, cwd), limit); err != nil {
		return res, err
	}
	logPath := filepath.Join(dir, "output.log")
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return res, err
	}
	started := r.Clock.Now()
	r.Log.Info("verify starting", "item", ru.item.ID, "step", st.Name, "dir", cwd)
	switch {
	case st.Pipeline != nil:
		err = r.pipelineVerify(ctx, ru, st, head, evDir, dir, logf, limit, &res)
	case st.Pytest != nil:
		err = r.pytestVerify(ctx, ru, st, head, evDir, dir, logf, limit, &res)
	default:
		// LOOP_CHANGED: the change's paths, one per line, so a step can pick what to run (#186).
		changedFile := filepath.Join(dir, "changed.txt")
		var b strings.Builder
		for _, p := range paths {
			if p.OldPath != "" {
				b.WriteString(p.OldPath + "\n")
			}
			b.WriteString(p.Path + "\n")
		}
		if err = os.WriteFile(changedFile, []byte(b.String()), 0o600); err != nil {
			break
		}
		env := append(r.verifyEnv(ru, head, evDir, ru.verifySandbox), "LOOP_CHANGED="+changedFile)
		res.ExitCode, res.TimedOut, err = r.verifyProcess(ctx, ru, cwd, st.Run, env, []string{dir}, logf, st.Name, limit)
	}
	logf.Close()
	res.Seconds = int(r.Clock.Now().Sub(started).Seconds())
	var se *startError
	switch {
	case errors.Is(err, errVerifyStopped):
		return res, errVerifyStopped
	case errors.As(err, &se):
		res.Err = "could not start: " + se.err.Error()
		return res, nil
	case isOOM(err):
		res.Err = err.Error() // a harness error; its log is attached as any failed step's
	case err != nil:
		return res, fmt.Errorf("verify %q: %w", st.Name, err)
	}
	b, _ := os.ReadFile(logPath)
	res.Log = logTail(string(b))
	if !res.Passed() {
		res.Log = verifyFailLog(string(b))
		res.Masked = maskedRead(string(b), r.cfgOf(ru).VerifyMask)
	}
	tailPath := filepath.Join(dir, tag+".log")
	if err := os.WriteFile(tailPath, []byte(res.Log), 0o600); err != nil {
		return res, err
	}
	res.LogFile = EvidenceFile{Name: tag + ".log", Path: tailPath, Size: int64(len(res.Log))}
	files, skipped, err := EvidenceFiles(dir)
	if err != nil {
		res.Err = "its evidence: " + err.Error()
	}
	if len(skipped) > 0 {
		r.Log.Warn("verify evidence: skipped directories and dotfiles", "item", ru.item.ID, "step", st.Name, "skipped", strings.Join(skipped, ", "))
	}
	for _, f := range files {
		f.Name = tag + "-" + safeName(f.Name)
		res.Evidence = append(res.Evidence, f)
	}
	if !res.Passed() && res.Err == "" && res.Masked == "" && st.Pipeline == nil && st.Pytest == nil && st.Repo == "" && !verifyEnvFailure(res) && VerifyConfigReason(res) == "" {
		// Does main fail it too? (A pipeline or pytest step compares with the base itself; another repo's
		// checkout is at its base already. A step failing on its own config fails on main too: #112.)
		// The base run gets no LOOP_CHANGED, so maestro-filter runs every flow there: a superset of
		// the head's, which keeps "fails on main too" fair (#186).
		if err := r.checkBase(ctx, ru, st, head, dir, tag, string(b), limit, deadline, &res); err != nil {
			return res, err
		}
	}
	r.Log.Info("verify ended", "item", ru.item.ID, "step", st.Name, "status", res.Status())
	return res, nil
}

// startError is a fenced command that could not start (the step fails; not the runner's error).
type startError struct{ err error }

func (e *startError) Error() string { return "could not start: " + e.err.Error() }

// verifyProcess runs cmdline fenced in cwd (writable: besides it), its output to out, keeping the
// lease alive, for at most limit. It returns the exit code and whether it timed out; an error is
// errVerifyStopped, a *startError, or a fence that cannot run it.
func (r *Runner) verifyProcess(ctx context.Context, ru *run, cwd, cmdline string, env, writable []string, out io.Writer, note string, limit time.Duration) (int, bool, error) {
	cmd, err := r.fenceWith(cwd, cmdline, env, fenceOpts{Writable: writable, BigMem: true})
	if err != nil {
		return -1, false, fmt.Errorf("cannot run fenced: %w", err)
	}
	cmd.Stdout, cmd.Stderr = out, out
	ownGroup(cmd)
	if err := cmd.Start(); err != nil {
		return -1, false, &startError{err}
	}
	pid := cmd.Process.Pid
	exited := make(chan struct{})
	var state *os.ProcessState
	go func() {
		state, _ = cmd.Process.Wait()
		close(exited)
	}()
	w := r.keepAlive(ctx, ru, "verify: "+note, note, exited, limit)
	if w != waitDone {
		_ = signalGroup(pid, syscall.SIGTERM)
		grace := r.Clock.NewTimer(r.killGrace())
		select {
		case <-exited:
		case <-grace.C():
		}
		grace.Stop()
	}
	// Whatever the step left in its group goes with it (a harness it started with setsid does
	// not: its own command must take it down).
	_ = signalGroup(pid, syscall.SIGKILL)
	<-exited
	if w == waitStopped {
		return -1, false, errVerifyStopped
	}
	exit := -1
	if state != nil {
		exit = state.ExitCode()
	}
	if u, ok := memStats(cmd); ok {
		r.Log.Info("verify process memory", "item", ru.item.ID, "step", note, "peak_mib", u.Peak>>20, "limit_mib", u.Limit>>20, "oom", u.OOM)
		if err := u.err(note); err != nil {
			return exit, false, err
		}
	}
	return exit, w == waitTimeout, nil
}

// maskedRead is the first mask path the log says could not be read: a file the fence binds
// /dev/null over gives "Permission denied", a path under a dir it puts a tmpfs on "No such file or
// directory" too. "" when the log names none.
func maskedRead(log string, mask []string) string {
	for _, line := range strings.Split(log, "\n") {
		low := strings.ToLower(line)
		denied := strings.Contains(low, "permission denied")
		missing := strings.Contains(low, "no such file or directory")
		if !denied && !missing {
			continue
		}
		for _, p := range mask {
			for rest := line; ; {
				i := strings.Index(rest, p)
				if i < 0 {
					break
				}
				rest = rest[i+len(p):]
				switch {
				case strings.HasPrefix(rest, ":") && denied, strings.HasPrefix(rest, "/"):
					return p
				}
			}
		}
	}
	return ""
}

// verifyFailLog is a failed step's log evidence: the lines around every failure the output marks
// (failLine: --- FAIL, a failed package, a scenario, a panic), redacted and capped as a CI log
// is, plus the plain tail when the last window did not reach the end. go test streams per
// package, so the failing one's FAIL lines often come long before the end: a tail alone was all
// ok lines and the next build could not see what failed (#531).
func verifyFailLog(s string) string {
	text := ExtractCIFailure(s).Text
	if strings.HasSuffix(text, "...\n") {
		text += RedactTokens(logTail(s))
	}
	return text
}

// logTail is the end of a step's output: at most verifyLogLines lines and verifyLogBytes bytes.
func logTail(s string) string {
	s = tail(s, verifyLogLines)
	if len(s) > verifyLogBytes {
		s = "…" + s[len(s)-verifyLogBytes:]
	}
	return s
}

// uploadVerify attaches each step's log tail and evidence to the item, labelled as the runner's.
func (r *Runner) uploadVerify(ctx context.Context, ru *run, rs []VerifyResult) error {
	for _, v := range rs {
		if v.Skipped != "" {
			continue
		}
		label := fmt.Sprintf("runner verify %q: log, %s", v.Name, v.Status())
		if err := r.Client.Upload(ctx, ru.item.ID, v.LogFile.Path, v.LogFile.Name, label); err != nil {
			return err
		}
		for _, f := range v.Evidence {
			if err := r.Client.Upload(ctx, ru.item.ID, f.Path, f.Name, fmt.Sprintf("runner verify %q: %s", v.Name, f.Name)); err != nil {
				return err
			}
		}
	}
	return nil
}

// VerifyFailedReason is the one line loopd, Slack and the user see about a failed verify: the step
// and its result. The end of its output goes separately (VerifyLogTail): to the next build's
// notes, never to Slack.
func VerifyFailedReason(v VerifyResult) string {
	return fmt.Sprintf("Runner verify %q %s; nothing was pushed", v.Name, v.Status())
}

// VerifyMaskedReason is the error for a step that failed on a masked path: only the path, never
// what the step printed.
func VerifyMaskedReason(v VerifyResult) string {
	return fmt.Sprintf("the runner's verify %q could not read %s: verify_mask hides it from fenced steps, "+
		"so this is the runner's config, not the change; nothing was pushed", v.Name, v.Masked)
}

// verifyConfigWithin is how fast a failed step must have ended for VerifyConfigReason to blame its
// config: a step that tested anything takes longer.
const verifyConfigWithin = 10

// verifyConfigLine is the shell's own complaint about a missing command or path: group 1 is what
// is missing ("bash: npx: command not found", "scripts/shots: line 4: cd: .sandbox/x: No such file
// or directory"). Only the step's own command, a cd or an ls counts (verifyConfigBlames): a
// program the step runs failing on a file ("cat: testdata/x.txt: ...", a missing repo script the
// check calls) is the change's.
var verifyConfigLine = regexp.MustCompile(`^\S+: (?:line \d+: )?(cd: )?([^\s:]+): (?:command not found|No such file or directory)$`)

// verifyConfigBlames reports whether log line l says the step's own config is wrong: its command
// cmd missing, a cd into a missing dir, or ls of a missing path.
func verifyConfigBlames(l, cmd string) bool {
	if strings.HasPrefix(l, "ls: cannot access '") {
		return true
	}
	m := verifyConfigLine.FindStringSubmatch(l)
	return m != nil && (m[1] != "" || cmd != "" && m[2] == cmd)
}

// stepCmd is the first word of a step's run past leading VAR=value assignments.
func stepCmd(run string) string {
	for _, f := range strings.Fields(run) {
		if !strings.Contains(f, "=") {
			return f
		}
	}
	return ""
}

// VerifyConfigReason is the error for a step that failed at once on its own config (runner.json):
// its command not found or a path its shell needs missing, within seconds, before it tested the
// change (#84). "" when the failure may be the change's (pipeline.InfraClass reads the "runner
// config: " prefix).
// shortcut: a line-shape guess, not a re-run on the merge base (basecheck.go); upgrade if it misfires.
func VerifyConfigReason(v VerifyResult) string {
	if v.TimedOut || v.Seconds > verifyConfigWithin || len(v.Regressed) > 0 {
		return ""
	}
	why := ""
	for _, l := range strings.Split(v.Log, "\n") {
		if l = strings.TrimSpace(l); verifyConfigBlames(l, v.Cmd) {
			why = l
			break
		}
	}
	if why == "" && v.ExitCode != 127 && v.ExitCode != 126 {
		return ""
	}
	if why == "" {
		why = "command not found"
	}
	return fmt.Sprintf("runner config: verify %q failed at once (exit %d in %ds: %s); the step, not the change, nothing was pushed",
		v.Name, v.ExitCode, v.Seconds, clip(why, 300))
}

// VerifyLogTail is what of a failed step's output goes in the next build run's notes: from the
// first line that marks a failure when the log has one — the plain end cut the FAIL lines off
// (#531) — and the end otherwise.
func VerifyLogTail(v VerifyResult) string {
	lines := strings.Split(strings.TrimRight(v.Log, "\n"), "\n")
	for i, l := range lines {
		if _, ok := failLine(l); ok {
			return clip(strings.Join(lines[i:min(len(lines), i+40)], "\n"), 3000)
		}
	}
	return clip(tail(v.Log, 40), 3000)
}

// maxTrustedDiff caps the trusted files' diff the runner attaches for the user.
const maxTrustedDiff = 1 << 20

// refuseTrusted reports verify's refusal of a trusted-file change: the item goes to the user with
// the commit, its trusted files and their diff stat, and the diff itself as evidence, so the user
// can look and OK that one commit (the Trust button, or `loop trust`). Nothing is pushed.
func (r *Runner) refuseTrusted(ctx context.Context, ru *run, out outcome, tr *trustRefusal) {
	rng := "refs/remotes/origin/" + ru.repo.Base + "..." + tr.head
	stat, err := r.Git.run(ctx, ru.wt, append([]string{"diff", "--stat=100", rng, "--"}, tr.paths...)...)
	if err != nil {
		stat = "(git diff --stat failed: " + clip(err.Error(), 200) + ")"
	}
	sum := ""
	if diff, err := r.trustedDiff(ctx, ru, tr.head, tr.paths); err != nil {
		r.Log.Warn("trusted files' diff", "item", ru.item.ID, "err", err)
	} else if diff != "" {
		sum = diffSHA256(diff) // of the uncut diff: a later head with the same one carries the OK
		f := filepath.Join(ru.dir, "trusted-files.diff")
		if len(diff) > maxTrustedDiff {
			diff = diff[:maxTrustedDiff] + "\n[cut at 1 MB]"
		}
		err := os.WriteFile(f, []byte(diff+"\n"), 0o600)
		if err == nil {
			err = r.Client.Upload(ctx, ru.item.ID, f, "trusted-files.diff", "the trusted files' diff verify refused at "+tr.head)
		}
		if err != nil {
			r.Log.Warn("attaching the trusted files' diff", "item", ru.item.ID, "err", err)
		}
	}
	msg := fmt.Sprintf("%s. Look at it (`loop show %d`, evidence trusted-files.diff); to let verify run commit %s once, use the Trust button or `loop trust %d --sha %s`",
		tr.Error(), ru.item.ID, tr.head, ru.item.ID, tr.head)
	r.advance(ctx, ru, "failed", r.metrics(ru, out, map[string]string{
		"error": msg, pipeline.FieldTrustSHA: tr.head, pipeline.FieldTrustPaths: strings.Join(tr.paths, ","),
		pipeline.FieldTrustDiffstat: clip(stat, 2000), pipeline.FieldTrustDiffSHA: sum}), nil)
}
