package runner

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/fakeclaude"
	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// The short summary is all the runner reads: FAILED and ERROR lines fail (a file's ERROR is a
// collection error), PASSED lines pass, and a " - " in the message does not cut the id.
func TestParsePytest(t *testing.T) {
	out := `tests/test_a.py .F
FAILED tests/test_x.py::looks_like_a_summary - in captured output, before the summary
=========================== short test summary info ============================
FAILED tests/test_a.py::TestX::test_bad - AssertionError: boom - x
FAILED tests/test_a.py::test_p[a b] - AssertionError: assert 'a b' == 'c'
ERROR tests/test_b.py
ERROR tests/test_a.py::test_err - RuntimeError: fx
PASSED tests/test_a.py::TestX::test_ok
2 failed, 1 passed, 2 errors in 0.01s
`
	o := parsePytest(out)
	if got, want := setKeys(o.Failed), []string{"tests/test_a.py::TestX::test_bad", "tests/test_a.py::test_err", "tests/test_a.py::test_p[a b]", "tests/test_b.py"}; !slices.Equal(got, want) {
		t.Errorf("failed %q, want %q", got, want)
	}
	if got := setKeys(o.Passed); !slices.Equal(got, []string{"tests/test_a.py::TestX::test_ok"}) {
		t.Errorf("passed %q", got)
	}
	if !o.failed("tests/test_b.py::test_any") || o.failed("tests/test_a.py::TestX::test_ok") {
		t.Error("a file's collection error fails its tests, and only those")
	}
	if o := parsePytest("FAILED tests/a.py::t\n"); len(o.Failed) != 0 {
		t.Errorf("no summary section, yet %v", o.Failed)
	}
}

// The rounds of a pytest-regressions step (#35: #31's verify reported 6 tests failing on main as
// regressions, from comm on unsorted lists, and an order-dependent one).
func TestJudgePytest(t *testing.T) {
	o := func(passed, failed []string) pytestOutcome {
		out := pytestOutcome{Passed: map[string]bool{}, Failed: map[string]bool{}}
		for _, id := range passed {
			out.Passed[id] = true
		}
		for _, id := range failed {
			out.Failed[id] = true
		}
		return out
	}
	type rounds = []pytestOutcome
	for name, tc := range map[string]struct {
		rounds rounds
		want   pytestVerdict
		sides  string
	}{
		"nothing failed": {
			rounds: rounds{o([]string{"t::a"}, nil)},
			sides:  "head:all",
		},
		"failing on main too, listed in any order": {
			rounds: rounds{
				o(nil, []string{"z::b", "a::c", "tests/test_ha.py::T::x"}),
				o(nil, []string{"tests/test_ha.py::T::x", "z::b", "a::c"}),
				o(nil, []string{"a::c", "tests/test_ha.py::T::x", "z::b"}),
			},
			want:  pytestVerdict{Known: []string{"a::c", "tests/test_ha.py::T::x", "z::b"}},
			sides: "head:all head:a::c,tests/test_ha.py::T::x,z::b base:a::c,tests/test_ha.py::T::x,z::b",
		},
		"a collection error on main fails its file's tests": {
			rounds: rounds{o(nil, []string{"f.py::t"}), o(nil, []string{"f.py::t"}), o(nil, []string{"f.py"})},
			want:   pytestVerdict{Known: []string{"f.py::t"}},
			sides:  "head:all head:f.py::t base:f.py::t",
		},
		"passes on the change's re-run: flaky": {
			rounds: rounds{o(nil, []string{"t::a"}), o([]string{"t::a"}, nil)},
			want:   pytestVerdict{Flaky: []string{"t::a"}},
			sides:  "head:all head:t::a",
		},
		"passes alone on the change: order-dependent": {
			rounds: rounds{o(nil, []string{"t::sad"}), o(nil, []string{"t::sad"}), o([]string{"t::sad"}, nil), o([]string{"t::sad"}, nil)},
			want:   pytestVerdict{Flaky: []string{"t::sad"}},
			sides:  "head:all head:t::sad base:t::sad head:t::sad",
		},
		"fails alone on the base: known": {
			rounds: rounds{o(nil, []string{"t::a"}), o(nil, []string{"t::a"}), o([]string{"t::a"}, nil), o(nil, []string{"t::a"}), o(nil, []string{"t::a"})},
			want:   pytestVerdict{Known: []string{"t::a"}},
			sides:  "head:all head:t::a base:t::a head:t::a base:t::a",
		},
		"splits every time, and a new test: regressions": {
			rounds: rounds{
				o(nil, []string{"t::a", "t::new"}), o(nil, []string{"t::a", "t::new"}), o([]string{"t::a"}, nil),
				o(nil, []string{"t::a"}), o([]string{"t::a"}, nil), o(nil, []string{"t::new"}), o(nil, nil),
			},
			want:  pytestVerdict{Regressed: []string{"t::a", "t::new"}},
			sides: "head:all head:t::a,t::new base:t::a,t::new head:t::a base:t::a head:t::new base:t::new",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var sides []string
			i := 0
			run := func(side string, ids []string) (pytestOutcome, error) {
				what := "all"
				if ids != nil {
					what = strings.Join(ids, ",")
				}
				sides = append(sides, side+":"+what)
				if i >= len(tc.rounds) {
					return pytestOutcome{}, fmt.Errorf("round %d not expected", i+1)
				}
				i++
				return tc.rounds[i-1], nil
			}
			got, err := judgePytest(run, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.Known, tc.want.Known) || !slices.Equal(got.Regressed, tc.want.Regressed) || !slices.Equal(got.Flaky, tc.want.Flaky) {
				t.Errorf("verdict %+v, want %+v", got, tc.want)
			}
			if s := strings.Join(sides, " "); s != tc.sides {
				t.Errorf("rounds %s, want %s", s, tc.sides)
			}
		})
	}
}

// pytestStep gives the demo repo a pytest step whose command stands in for pytest: it appends
// each round (side, then the ids it selects with loop_pytest_select) to its evidence's rounds.txt
// and prints a short summary; an id given as an argument is a usage error (#55). README.md is on
// both sides, feature.txt (the build's) only on the change:
// README.md::known fails everywhere, ::order only in the suite or a batch, ::flaky only the first
// time, ::reg on the change only; feature.txt::new is a new failing test.
func (g *rig) pytestStep(baseExit int) {
	g.t.Helper()
	// Under WorkRoot, not t.TempDir(): the bwrap fence puts a tmpfs over /tmp (CI on 5e21724).
	fake := filepath.Join(g.r.Cfg.WorkRoot, "fake-pytest.sh")
	script := `sel=; for a in "$@"; do case "$a" in -p) ;; loop_pytest_select) sel=1;; -*|no:*) ;; *) echo "ERROR: id as an argument: $a"; exit 4;; esac; done
ids=()
if [ -n "$sel" ]; then
  [ -f "${PYTHONPATH%%:*}/loop_pytest_select.py" ] || { echo "no plugin on PYTHONPATH=$PYTHONPATH"; exit 4; }
  while read -r id; do [ "$LOOP_PYTEST_SIDE:${id%%::*}" = base:feature.txt ] || ids+=("$id"); done < "$LOOP_PYTEST_IDS"
fi
echo "$LOOP_PYTEST_SIDE ${ids[*]}" >> "$LOOP_EVIDENCE_DIR/rounds.txt"
if [ "$LOOP_PYTEST_SIDE" = base ] && [ ` + fmt.Sprint(baseExit) + ` != 0 ]; then echo "no tests ran"; exit ` + fmt.Sprint(baseExit) + `; fi
if [ -n "$sel" ] && [ ${#ids[@]} = 0 ]; then echo "6 deselected"; exit 5; fi
[ -z "$sel" ] && ids=(README.md::fine README.md::reg README.md::known feature.txt::new README.md::order README.md::flaky)
echo "=================== short test summary info ==================="
rc=0
for id in "${ids[@]}"; do
  fail=
  case "$LOOP_PYTEST_SIDE:$id" in
    *::known|head:*::reg|head:feature.txt::new) fail=1;;
    head:*::order) [ ${#ids[@]} -gt 1 ] && fail=1;;
    head:*::flaky) [ ! -f "$LOOP_EVIDENCE_DIR/flaked" ] && fail=1 && touch "$LOOP_EVIDENCE_DIR/flaked";;
  esac
  if [ -n "$fail" ]; then echo "FAILED $id - AssertionError: no - really"; rc=1; else echo "PASSED $id"; fi
done
exit $rc
`
	if err := os.MkdirAll(g.r.Cfg.WorkRoot, 0o755); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		g.t.Fatal(err)
	}
	g.verifyRepo(VerifyStep{Name: "pytest", Pytest: &PytestVerify{}, Run: "bash " + shellQuote(fake)})
}

func (g *rig) pytestRounds(id int64) string {
	g.t.Helper()
	return g.read(filepath.Join(g.lastRun(id, StageBuild), "verify", "verify-1-pytest", "evidence", "rounds.txt"))
}

// The whole step through the runner: a test failing on main too, a flaky one and an
// order-dependent one are not counted; one that passes alone on main, and a new one, fail it.
func TestPytestVerifyRegressions(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	g.pytestStep(0)
	id := g.toBuild("Add a feature")
	g.runOnce()
	d := g.item(id)
	if d.Item.Stage != pipeline.Build || d.Item.BounceCount != 1 || d.Item.PR != 0 {
		t.Fatalf("stage %s bounces %d pr %d (question %q); log:\n%s", d.Item.Stage, d.Item.BounceCount, d.Item.PR, d.Item.Question, g.logs.String())
	}
	if got, want := g.pytestRounds(id), "head \n"+
		"head README.md::flaky README.md::known README.md::order README.md::reg feature.txt::new\n"+
		"base README.md::known README.md::order README.md::reg\n"+
		"head README.md::order\n"+
		"head README.md::reg\n"+
		"base README.md::reg\n"+
		"head feature.txt::new\n"+
		"base \n"; got != want {
		t.Errorf("rounds:\n%s\nwant:\n%s", got, want)
	}
	ev := g.advanced(id)
	reason, _ := ev.Data["reason"].(string)
	logTail, _ := ev.Data["log_tail"].(string)
	if reason != `Runner verify "pytest" failed (regressed: README.md::reg, feature.txt::new; 0s); nothing was pushed` ||
		!strings.Contains(logTail, "[pytest verify] regressions: README.md::reg, feature.txt::new; flaky, not counted: README.md::flaky, README.md::order; failing on the base too: 1") {
		t.Fatalf("event %s %+v", ev.Outcome, ev.Data)
	}
	if _, err := os.Stat(filepath.Join(g.r.Cfg.WorkRoot, "1-verify-base")); err == nil {
		t.Error("the base checkout is left behind")
	}
}

// A pytest exit past 1 on the base (here 4, a usage error) is the step's error, not a baseline
// that makes every failure a regression.
func TestPytestVerifyBaseHarnessError(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	g.pytestStep(4)
	id := g.toBuild("Add a feature")
	g.runOnce()
	ev := g.advanced(id)
	if reason, _ := ev.Data["reason"].(string); !strings.Contains(reason, `failed (pytest exited 4 on the base's round 3 (usage error), so it is no result)`) {
		t.Fatalf("event %s %+v", ev.Outcome, ev.Data)
	}
}

// A re-run round with real pytest (#55, on jarvis-node-setup 4d7bff5): a conftest that fails to
// import made round 1 list its directory, and passing that id back to pytest is a usage error
// (exit 4). Collecting the whole suite and deselecting with loop_pytest_select judges it instead;
// a round none of whose ids exist is pytest's exit 5.
func TestPytestSelectPlugin(t *testing.T) {
	if err := exec.Command("python3", "-m", "pytest", "--version").Run(); err != nil {
		t.Skipf("no pytest here: %v", err)
	}
	dir, plugin := t.TempDir(), t.TempDir()
	for f, body := range map[string]string{
		"sub/conftest.py":   "import not_a_module\n",
		"sub/test_s.py":     "def test_s(): pass\n",
		"tests/test_a.py":   "def test_ok(): pass\ndef test_bad(): assert False\n",
		"tests/test_b.py":   "def test_b(): pass\n",
		"tests/__init__.py": "",
	} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(plugin, "loop_pytest_select.py"), pytestSelect, 0o644); err != nil {
		t.Fatal(err)
	}
	pytest := func(ids []string) (int, pytestOutcome, string) {
		args := strings.Fields("-m pytest" + pytestFlags)
		cmd := exec.Command("python3", args...)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
		if ids != nil {
			f := filepath.Join(plugin, "ids.txt")
			if err := os.WriteFile(f, []byte(strings.Join(ids, "\n")+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd.Args = append(cmd.Args, "-p", "loop_pytest_select")
			cmd.Env = append(cmd.Env, "LOOP_PYTEST_IDS="+f, "PYTHONPATH="+plugin)
		}
		out, _ := cmd.CombinedOutput()
		return cmd.ProcessState.ExitCode(), parsePytest(string(out)), string(out)
	}
	exit, head, out := pytest(nil)
	if want := []string{"sub", "tests/test_a.py::test_bad"}; exit != 1 || !slices.Equal(setKeys(head.Failed), want) {
		t.Fatalf("round 1 exit %d failed %q, want 1 %q; output:\n%s", exit, setKeys(head.Failed), want, out)
	}
	ids := append(setKeys(head.Failed), "tests/test_gone.py::test_x")
	exit, again, out := pytest(ids)
	if exit != 1 || !again.failed("tests/test_a.py::test_bad") || !again.failed("sub") || len(again.Passed) != 0 {
		t.Fatalf("round 2 exit %d failed %q passed %q; output:\n%s", exit, setKeys(again.Failed), setKeys(again.Passed), out)
	}
	exit, flaky, out := pytest([]string{"tests/test_b.py", "tests/test_a.py::test_ok"})
	if want := []string{"tests/test_a.py::test_ok", "tests/test_b.py::test_b"}; exit != 1 || !slices.Equal(setKeys(flaky.Passed), want) {
		// exit 1: sub's conftest error is collected in every round.
		t.Fatalf("file and test ids: exit %d passed %q, want 1 %q; output:\n%s", exit, setKeys(flaky.Passed), want, out)
	}
	if err := os.Remove(filepath.Join(dir, "sub", "conftest.py")); err != nil {
		t.Fatal(err)
	}
	if exit, _, out := pytest([]string{"tests/test_gone.py::test_x"}); exit != 5 {
		t.Fatalf("no id collected: exit %d, want 5; output:\n%s", exit, out)
	}
}
