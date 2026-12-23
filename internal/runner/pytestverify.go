package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The pytest-regressions verify step (docs/decisions/2026-12-23-pytest-regressions-verify.md).
// A Python suite with many tests failing on main too cannot gate on "pytest passed", and a shell
// script that diffs the failure lists with comm is wrong on unsorted input and cannot tell an
// order-dependent test from a regression. So the runner runs it itself, in rounds, each through
// the step's pytest command (Run, default DefaultPytestCommand) with its flags and test ids
// appended:
//
//  1. the change, the whole suite: the candidates failed or errored;
//  2. the change again, the candidates only: one that passes now is flaky;
//  3. the base (a fresh checkout of the mirror's base branch), the rest that it has (a collect
//     run says which): one failing there too is known, not the change's; one passing there, or
//     that the base does not have (a new test), is a suspect;
//  4. each suspect alone, on the change and then on the base (at most maxPytestAlone of them):
//     one that passes alone on the change is order-dependent (flaky); one that fails alone on the
//     base is known; the rest are regressions.
//
// A pytest exit other than 0 or 1 (interrupted, internal error, usage error, no tests) is the
// step's error, not a result: its numbers would be no baseline.

// DefaultPytestCommand runs pytest when a pytest step gives no run.
const DefaultPytestCommand = "python3 -m pytest"

// pytestFlags are appended to every round's command (then the ids): the short summary lists each
// test's outcome, which is what the runner reads.
const pytestFlags = " -p no:cacheprovider -q -rfEp --continue-on-collection-errors"

// maxPytestAlone caps the suspects re-run alone (two runs each); past it they all count.
const maxPytestAlone = 20

// pytestOutcome is one round's tests: passed, and failed or errored. A failed id may be a file
// (a collection error), which fails every test in it.
type pytestOutcome struct{ Passed, Failed map[string]bool }

func (o pytestOutcome) failed(id string) bool {
	file, _, _ := strings.Cut(id, "::")
	return o.Failed[id] || o.Failed[file]
}

var pytestLine = regexp.MustCompile(`^(PASSED|FAILED|ERROR) (.+?)(?: - .*)?$`)

// parsePytest reads pytest -rfEp's short test summary.
func parsePytest(out string) pytestOutcome {
	o := pytestOutcome{Passed: map[string]bool{}, Failed: map[string]bool{}}
	if i := strings.LastIndex(out, "short test summary info"); i >= 0 {
		out = out[i:]
	} else {
		return o
	}
	for _, line := range strings.Split(out, "\n") {
		m := pytestLine.FindStringSubmatch(strings.TrimRight(line, "\r"))
		switch {
		case m == nil:
		case m[1] == "PASSED":
			o.Passed[m[2]] = true
		default:
			o.Failed[m[2]] = true
		}
	}
	return o
}

// parseCollected reads pytest --collect-only -q's test ids.
func parseCollected(out string) map[string]bool {
	ids := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.Contains(line, "::") && !pytestLine.MatchString(line) && !strings.HasPrefix(line, " ") {
			ids[line] = true
		}
	}
	return ids
}

// pytestVerdict is what the rounds came to (each sorted).
type pytestVerdict struct {
	Known, Regressed, Flaky []string
}

// pytestRound runs one round on a side: the ids to run (nil: the whole suite). On the base, an id
// the base does not have is in neither of the outcome's sets.
type pytestRound func(side string, ids []string) (pytestOutcome, error)

// judgePytest plays the rounds (see the top of this file) and logs each to log.
func judgePytest(run pytestRound, log io.Writer) (pytestVerdict, error) {
	var v pytestVerdict
	head, err := run("head", nil)
	if err != nil {
		return v, err
	}
	candidates := setKeys(head.Failed)
	fmt.Fprintf(log, "\n[pytest verify] the change: %d passed, %d failed or errored\n", len(head.Passed), len(candidates))
	if len(candidates) == 0 {
		return v, nil
	}
	again, err := run("head", candidates)
	if err != nil {
		return v, err
	}
	var still []string
	for _, id := range candidates {
		if again.failed(id) {
			still = append(still, id)
		} else {
			v.Flaky = append(v.Flaky, id)
		}
	}
	fmt.Fprintf(log, "[pytest verify] re-run on the change: %d fail again; passed now (flaky): %s\n", len(still), listOrNone(v.Flaky))
	if len(still) == 0 {
		return v, nil
	}
	base, err := run("base", still)
	if err != nil {
		return v, err
	}
	var suspects, added []string
	for _, id := range still {
		switch {
		case base.failed(id):
			v.Known = append(v.Known, id)
		case !base.Passed[id]:
			added = append(added, id)
			suspects = append(suspects, id)
		default:
			suspects = append(suspects, id)
		}
	}
	fmt.Fprintf(log, "[pytest verify] on the base: %d fail there too (not counted); pass there or are new (suspects): %s; of them not on the base: %s\n",
		len(v.Known), listOrNone(suspects), listOrNone(added))
	if len(suspects) > maxPytestAlone {
		fmt.Fprintf(log, "[pytest verify] %d suspects, more than %d to re-run alone: all count\n", len(suspects), maxPytestAlone)
		v.Regressed = suspects
		return v, nil
	}
	for _, id := range suspects {
		alone, err := run("head", []string{id})
		if err != nil {
			return v, err
		}
		if !alone.failed(id) {
			fmt.Fprintf(log, "[pytest verify] %s passes alone on the change: order-dependent (flaky)\n", id)
			v.Flaky = append(v.Flaky, id)
			continue
		}
		alone, err = run("base", []string{id})
		if err != nil {
			return v, err
		}
		if alone.failed(id) {
			fmt.Fprintf(log, "[pytest verify] %s fails alone on the base too (not counted)\n", id)
			v.Known = append(v.Known, id)
			continue
		}
		v.Regressed = append(v.Regressed, id)
	}
	slices.Sort(v.Flaky)
	slices.Sort(v.Known)
	return v, nil
}

func setKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func pytestArgs(ids []string) string {
	var b strings.Builder
	for _, id := range ids {
		b.WriteString(" " + shellQuote(id))
	}
	return b.String()
}

// pytestVerify runs a pytest-regressions step and fills res: ExitCode 1 with Regressed, or passed
// (Flaky the ones that did not hold); Err when a round's pytest exited other than 0 or 1, or the
// change's run failed and listed no test. An error is the runner's (a stop, a checkout, the fence).
func (r *Runner) pytestVerify(ctx context.Context, ru *run, st VerifyStep, head, evDir, dir string, log io.Writer, limit time.Duration, res *VerifyResult) error {
	cmd := st.Run
	if strings.TrimSpace(cmd) == "" {
		cmd = DefaultPytestCommand
	}
	deadline := r.Clock.Now().Add(limit)
	baseDir := ""
	defer func() { r.removeBase(ctx, ru, baseDir) }()
	ensureBase := func() error {
		if baseDir != "" {
			return nil
		}
		d, err := r.checkoutBase(ctx, ru, log, "pytest verify")
		baseDir = d
		return err
	}
	n := 0
	// pytest runs a command of round n on side and returns its exit (0 or 1) and output, tee'd to
	// log when shown.
	pytest := func(side, cmdline string, shown bool) (int, string, error) {
		cwd := ru.wt
		if side == "base" {
			if err := ensureBase(); err != nil {
				return 0, "", err
			}
			cwd = baseDir
		}
		left := deadline.Sub(r.Clock.Now())
		if left <= 0 {
			res.TimedOut = true
			return 0, "", errPipelineRound
		}
		// A file, not a buffer: verifyProcess waits for the process only, not for exec's copy goroutine.
		f, err := os.CreateTemp(dir, "pytest-round-*.log")
		if err != nil {
			return 0, "", err
		}
		defer os.Remove(f.Name())
		env := append(r.verifyEnv(ru, head, evDir, ru.verifySandbox), "LOOP_PYTEST_SIDE="+side)
		exit, timedOut, err := r.verifyProcess(ctx, ru, cwd, cmdline, env, []string{dir}, f, st.Name, left)
		f.Close()
		if err != nil {
			return 0, "", err
		}
		b, err := os.ReadFile(f.Name())
		if err != nil {
			return 0, "", err
		}
		out := string(b)
		if shown {
			log.Write(b)
		}
		if timedOut {
			res.TimedOut = true
			return 0, "", errPipelineRound
		}
		if exit != 0 && exit != 1 {
			res.ExitCode = exit
			res.Err = fmt.Sprintf("pytest exited %d on the %s's round %d (%s), so it is no result", exit, sideName(side), n, pytestExit(exit))
			fmt.Fprintf(log, "[pytest verify] %s; its output ends:\n%s\n", res.Err, tail(out, 20))
			return 0, "", errPipelineRound
		}
		return exit, out, nil
	}
	round := func(side string, ids []string) (pytestOutcome, error) {
		n++
		none := pytestOutcome{Passed: map[string]bool{}, Failed: map[string]bool{}}
		if side == "base" {
			// pytest refuses a whole run over one id it cannot find, so run only the ones the base has.
			if err := ensureBase(); err != nil {
				return none, err
			}
			var err error
			if ids, err = r.pytestOnBase(pytest, cmd, baseDir, ids); err != nil {
				return none, err
			}
		}
		what := "the whole suite"
		if ids != nil {
			what = fmt.Sprintf("%d tests", len(ids))
		}
		fmt.Fprintf(log, "\n[pytest verify] round %d, the %s, %s\n", n, sideName(side), what)
		if ids != nil && len(ids) == 0 {
			return none, nil
		}
		exit, out, err := pytest(side, cmd+pytestFlags+pytestArgs(ids), true)
		if err != nil {
			return none, err
		}
		o := parsePytest(out)
		if exit == 1 && len(o.Failed) == 0 {
			res.ExitCode = exit
			res.Err = fmt.Sprintf("pytest failed on the %s's round %d but its summary lists no failed test", sideName(side), n)
			return o, errPipelineRound
		}
		return o, nil
	}
	v, err := judgePytest(round, log)
	if errors.Is(err, errPipelineRound) {
		return nil
	}
	if err != nil {
		return err
	}
	res.Regressed, res.Flaky = v.Regressed, v.Flaky
	if len(v.Regressed) > 0 {
		res.ExitCode = 1
	}
	fmt.Fprintf(log, "\n[pytest verify] regressions: %s; flaky, not counted: %s; failing on the base too: %d\n",
		listOrNone(v.Regressed), listOrNone(v.Flaky), len(v.Known))
	return nil
}

// pytestOnBase is the ids the base checkout dir has: a collect run over their files says which (a
// file id, a collection error on the change, counts when the file is there, and so does any id in
// a file that fails to collect on the base).
func (r *Runner) pytestOnBase(pytest func(side, cmdline string, shown bool) (int, string, error), cmd, dir string, ids []string) ([]string, error) {
	var files []string
	for _, id := range ids {
		file, _, _ := strings.Cut(id, "::")
		if _, err := os.Stat(filepath.Join(dir, file)); err == nil && !slices.Contains(files, file) {
			files = append(files, file)
		}
	}
	kept := []string{}
	if len(files) == 0 {
		return kept, nil
	}
	_, out, err := pytest("base", cmd+" -p no:cacheprovider -q --collect-only --continue-on-collection-errors"+pytestArgs(files), false)
	if err != nil {
		return nil, err
	}
	collected := parseCollected(out)
	// A file that fails to collect on the base keeps its ids: the base round's file ERROR makes them known.
	broken := parsePytest(out).Failed
	for _, id := range ids {
		file, _, _ := strings.Cut(id, "::")
		if collected[id] || broken[file] || !strings.Contains(id, "::") && slices.Contains(files, id) {
			kept = append(kept, id)
		}
	}
	return kept, nil
}

// pytestExit names pytest's exit codes past 1.
func pytestExit(code int) string {
	switch code {
	case 2:
		return "interrupted"
	case 3:
		return "internal error"
	case 4:
		return "usage error"
	case 5:
		return "no tests collected"
	}
	return "not pytest's exit"
}
