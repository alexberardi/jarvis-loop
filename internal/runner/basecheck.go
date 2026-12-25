package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// A failed verify step is run again on the change's merge base, on this runner: when the base
// fails it too, with every test the change failed, the failure is main's, not the item's. The step
// then counts as passed ("fails on main too"), the item goes on to its PR, and loopd files one P1
// finding for it (docs/decisions/2026-12-22-verify-fails-on-main-too.md, #24). The base's result is
// cached per runner by base commit and step, so a 10-minute hang on main costs one base run per
// main commit, not one per item.

// baseRun is a step's result on a base commit, as cached.
type baseRun struct {
	Passed  bool     `json:"passed"`
	Failing []string `json:"failing,omitempty"`
	Log     string   `json:"log,omitempty"`
	// How it failed, to match a failure that names nothing only with the same kind (#24 review).
	TimedOut bool `json:"timed_out,omitempty"`
	ExitCode int  `json:"exit_code,omitempty"`
}

// sameFailure says whether the change's failure (names, from failingNames, and res) is the base's
// b: every name the change failed also failed on the base and, when the change named nothing but
// the step, the same kind of failure (both timed out, or the same exit code with neither timing
// out). An entry cached before the kind was stored never matches a nameless failure.
func sameFailure(b baseRun, res VerifyResult, names []string, step string) bool {
	if b.Passed || slices.ContainsFunc(names, func(n string) bool { return !slices.Contains(b.Failing, n) }) {
		return false
	}
	if len(names) == 1 && names[0] == step {
		return b.TimedOut == res.TimedOut && (res.TimedOut || b.ExitCode == res.ExitCode)
	}
	return true
}

// baseRunFits says whether a base run at the step's full timeout ends before the run's deadline
// (zero: no deadline), so the base check never outlives loopd's per-run cap.
func baseRunFits(deadline, now time.Time, timeout time.Duration) bool {
	return deadline.IsZero() || deadline.Sub(now) >= timeout
}

// goHungTestRe is a test go test's -timeout panic lists under "running tests:".
var goHungTestRe = regexp.MustCompile(`^\s+(Test\S*) \([0-9.hms]+\)$`)

// failingNames are what a failed step's output says failed, in order and once each: the tests
// (failLine), the failed packages, and the tests running when go test timed out; the step's name
// when it names none (a plain exit 1, or the step's own timeout).
func failingNames(log, step string) []string {
	var out []string
	addName := func(n string) {
		if n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	hung := false
	for _, l := range strings.Split(strings.ReplaceAll(log, "\r\n", "\n"), "\n") {
		l = ansiRe.ReplaceAllString(l, "")
		if hung {
			if m := goHungTestRe.FindStringSubmatch(l); m != nil {
				addName(m[1])
				continue
			}
			if strings.TrimSpace(l) != "running tests:" {
				hung = false
			}
		}
		if strings.HasPrefix(l, "panic: test timed out") {
			hung = true
		}
		name, _ := failLine(l)
		addName(name)
		if m := goFailPkgRe.FindStringSubmatch(l); m != nil {
			addName(m[1])
		}
	}
	if len(out) == 0 {
		return []string{step}
	}
	return out
}

// checkBase runs a failed step on the change's merge base (or takes this runner's cached result
// for that commit and step) and, when the base fails every test the change failed, sets
// res.FailsOnBase and adds the base's log as evidence. Anything that keeps the comparison from
// being fair (the step was cut short by the run's cap, the base checkout or its run failing on
// its environment, too little time left before the run's deadline for a base run) leaves res as
// it was: failed. An error is only a stop.
func (r *Runner) checkBase(ctx context.Context, ru *run, st VerifyStep, head, dir, tag, headLog string, limit time.Duration, deadline time.Time, res *VerifyResult) error {
	if limit < st.Timeout() {
		return nil
	}
	lg := r.Log.With("item", ru.item.ID, "step", st.Name)
	unlock := r.lockMirror(ru.mirror)
	mb, _, err := r.Git.MergeBase(ctx, ru.mirror, ru.repo.Base, head)
	unlock()
	if err != nil {
		lg.Warn("verify: no merge base to check the failure on", "err", err)
		return nil
	}
	// The setup is in the key: a result from a base run without it (before #163) is not reused.
	sum := sha256.Sum256([]byte(st.Run + "\x00" + strings.Join(ru.repo.Setup, "\n")))
	cache := filepath.Join(r.cfgOf(ru).WorkRoot, "verify-base", Slug(ru.repo.Slug), fmt.Sprintf("%s-%s-%s.json", mb, Slug(st.Name), hex.EncodeToString(sum[:4])))
	var b baseRun
	raw, err := os.ReadFile(cache)
	if err == nil && json.Unmarshal(raw, &b) == nil {
		lg.Info("verify: the base's result for this step is cached", "base", mb, "passed", b.Passed)
	} else {
		if !baseRunFits(deadline, r.Clock.Now(), st.Timeout()) {
			lg.Warn("verify: too little of the run's time cap left to run the step on the base; the step stays failed", "base", mb, "left", deadline.Sub(r.Clock.Now()), "step_timeout", st.Timeout())
			return nil
		}
		ok, err := r.runOnBase(ctx, ru, st, mb, dir, st.Timeout(), &b)
		if err != nil || !ok {
			return err
		}
		// shortcut: the cache is never pruned (a few hundred bytes per main commit and step); prune by age if it grows.
		if raw, err := json.Marshal(b); err == nil {
			if err := os.MkdirAll(filepath.Dir(cache), 0o700); err == nil {
				err = os.WriteFile(cache+".tmp", raw, 0o600)
				if err == nil {
					err = os.Rename(cache+".tmp", cache)
				}
			}
			if err != nil {
				lg.Warn("verify: caching the base's result", "err", err)
			}
		}
	}
	names := failingNames(headLog, st.Name)
	if !sameFailure(b, *res, names, st.Name) {
		lg.Info("verify: the failure is the change's", "base", mb, "base_passed", b.Passed, "change_failing", names, "base_failing", b.Failing,
			"change_timed_out", res.TimedOut, "base_timed_out", b.TimedOut, "change_exit", res.ExitCode, "base_exit", b.ExitCode)
		return nil
	}
	name := tag + "-base.log"
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(b.Log), 0o600); err != nil {
		lg.Warn("verify: writing the base's log", "err", err)
		return nil
	}
	res.FailsOnBase, res.BaseSHA = names, mb
	res.Evidence = append(res.Evidence, EvidenceFile{Name: name, Path: p, Size: int64(len(b.Log))})
	lg.Info("verify: fails on main too; not the change's", "base", mb, "failing", names)
	return nil
}

// runOnBase runs st in a fresh checkout of base, prepared and set up as a build's worktree is, and
// fills b. ok is false when the run tells nothing about the base (it could not check out, prepare,
// set up or start, or failed on its environment).
func (r *Runner) runOnBase(ctx context.Context, ru *run, st VerifyStep, base, dir string, limit time.Duration, b *baseRun) (ok bool, err error) {
	lg := r.Log.With("item", ru.item.ID, "step", st.Name, "base", base)
	cwd := filepath.Join(r.cfgOf(ru).WorkRoot, fmt.Sprintf("%d-verify-base", ru.item.ID))
	unlock := r.lockMirror(ru.mirror)
	err = r.Git.AddDetached(ctx, ru.mirror, cwd, base)
	unlock()
	if err != nil {
		lg.Warn("verify: checking out the base", "err", err)
		return false, nil
	}
	defer func() {
		unlock := r.lockMirror(ru.mirror)
		r.Git.RemoveWorktree(context.WithoutCancel(ctx), ru.mirror, cwd)
		unlock()
	}()
	for _, c := range ru.repo.Prepare {
		if out, err := r.shell(ctx, cwd, c, SetupTimeout); err != nil {
			lg.Warn("verify: prepare in the base checkout", "cmd", c, "err", err, "out", clip(tail(out, 5), 500))
			return false, nil
		}
	}
	// The step needs the repo's dependencies (npm ci, a venv) as on the head (#163).
	if err := r.runSetup(ctx, ru.repo.Setup, cwd, dir); err != nil {
		lg.Warn("verify: setup in the base checkout", "err", err)
		return false, nil
	}
	evDir := filepath.Join(dir, "base-evidence")
	if err := os.MkdirAll(evDir, 0o700); err != nil {
		return false, err
	}
	if err := r.purgeSandboxes(ctx, ru, dir, base, evDir, harnessDownDir(ru, st, ru.wt), limit); err != nil {
		return false, err
	}
	logPath := filepath.Join(dir, "base-output.log")
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return false, err
	}
	onBase := *ru
	onBase.wt = cwd
	lg.Info("verify: running the failed step on the base")
	exit, timedOut, err := r.verifyProcess(ctx, ru, cwd, st.Run, r.verifyEnv(&onBase, base, evDir, ru.verifySandbox), []string{dir}, logf, st.Name+" on the base", limit)
	logf.Close()
	if err != nil {
		if _, start := err.(*startError); start || isOOM(err) {
			lg.Warn("verify: the step did not start on the base", "err", err)
			return false, nil
		}
		return false, err
	}
	out, _ := os.ReadFile(logPath)
	v := VerifyResult{ExitCode: exit, TimedOut: timedOut, Log: string(out)}
	if verifyEnvFailure(v) {
		lg.Warn("verify: the step failed on its environment on the base; no comparison", "exit", exit)
		return false, nil
	}
	b.Passed = v.Passed()
	if !b.Passed {
		b.Failing, b.Log = failingNames(string(out), st.Name), verifyFailLog(string(out))
		b.TimedOut, b.ExitCode = timedOut, exit
	}
	return true, nil
}

// failsOnMainFields are pr_opened's fields for the steps that failed on main too (none when no
// step did): loopd files one red-main finding from them.
func failsOnMainFields(rs []VerifyResult) map[string]string {
	var tests, steps, logs []string
	sha := ""
	for _, v := range rs {
		if len(v.FailsOnBase) == 0 {
			continue
		}
		for _, t := range v.FailsOnBase {
			if !slices.Contains(tests, t) {
				tests = append(tests, t)
			}
		}
		steps = append(steps, fmt.Sprintf("%q", v.Name))
		if n := len(v.Evidence); n > 0 {
			logs = append(logs, v.Evidence[n-1].Name)
		}
		if sha == "" {
			sha = v.BaseSHA
		}
	}
	if len(tests) == 0 {
		return nil
	}
	return map[string]string{pipeline.FieldFailsOnMain: clip(strings.Join(tests, ", "), 1000), pipeline.FieldFailsOnMainSteps: clip(strings.Join(steps, ", "), 500),
		pipeline.FieldFailsOnMainSHA: sha, pipeline.FieldFailsOnMainLog: clip(strings.Join(logs, ", "), 500)}
}
