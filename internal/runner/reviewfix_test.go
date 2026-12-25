package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

func TestCheckReviewerFix(t *testing.T) {
	rules := pipeline.DefaultHoldRules()
	cases := []struct {
		name    string
		numstat []string
		names   []string
		deny    []string
		err     string
	}{
		{"a missing test", []string{"12\t0\tinternal/x/x_test.go"}, []string{"M\tinternal/x/x_test.go"}, nil, ""},
		{"at the limit", []string{"30\t10\ta.go", "5\t5\tb.md"}, []string{"M\ta.go", "M\tb.md"}, nil, ""},
		{"too big", []string{"40\t11\ta.go"}, []string{"M\ta.go"}, nil, "51 lines"},
		{"binary", []string{"-\t-\tlogo.png"}, []string{"M\tlogo.png"}, nil, "binary"},
		{"nothing changed", nil, nil, nil, "changed nothing"},
		{"hold-list path", []string{"1\t1\tinternal/pipeline/approve.go"}, []string{"M\tinternal/pipeline/approve.go"}, nil, "hold list"},
		{"trusted file", []string{"1\t1\tscripts/e2e"}, []string{"M\tscripts/e2e"}, []string{"scripts/e2e"}, "trusts"},
		{"rename", []string{"0\t0\tdocs/{a.md => b.md}"}, []string{"R100\tdocs/a.md\tdocs/b.md"}, nil, ""},
		{"rename onto the hold list", []string{"0\t0\t{docs => internal/guard}/x.go"}, []string{"R100\tdocs/x.go\tinternal/guard/x.go"}, nil, "hold list"},
		{"rename off the hold list", []string{"0\t0\t{internal/guard => docs}/x.go"}, []string{"R095\tinternal/guard/x.go\tdocs/x.go"}, nil, "hold list"},
		{"type change", []string{"1\t1\tlink"}, []string{"T\tlink"}, nil, "the fix's paths"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := CheckReviewerFix(c.numstat, c.names, rules, pipeline.LoopRepo, c.deny)
			if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
				t.Fatalf("err %v, want %q", err, c.err)
			}
		})
	}
}

func TestReviewerFixFrom(t *testing.T) {
	const a, b, c = "aaaaaaa", "bbbbbbb", "ccccccc"
	fix := EventInfo{Outcome: "back_to_review", Data: map[string]any{"head_sha": b, pipeline.FieldReviewerFix: "true", pipeline.FieldFixedFrom: a, "notes": "added the test"}}
	moved := EventInfo{Outcome: "back_to_review", Data: map[string]any{"head_sha": c, "notes": "head moved"}}
	cases := []struct {
		name      string
		events    []EventInfo
		head      string
		from, not string
	}{
		{"head is the fix", []EventInfo{{Outcome: "pr_opened"}, fix}, b, a, "added the test"},
		{"a later head", []EventInfo{fix, moved}, c, "", ""},
		{"no fix", []EventInfo{{Outcome: "bounce"}}, b, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			from, notes := reviewerFixFrom(tc.events, tc.head)
			if from != tc.from || notes != tc.not {
				t.Fatalf("got %q %q", from, notes)
			}
		})
	}
}

func TestCapBounce(t *testing.T) {
	f := map[string]string{}
	capBounce(f, Result{}, Item{BounceCount: 1})
	if len(f) != 0 {
		t.Fatalf("below the cap: %v", f)
	}
	capBounce(f, Result{Question: "Keep the cache?", DecisionKind: "design"}, Item{BounceCount: 2})
	if f["question"] != "Keep the cache?" || f["decision_kind"] != "design" {
		t.Fatalf("agent's question: %v", f)
	}
	f = map[string]string{}
	capBounce(f, Result{}, Item{BounceCount: 3, BuiltBy: pipeline.BuilderQwen})
	if len(f) != 0 {
		t.Fatalf("a qwen build's bounce is not capped: %v", f)
	}
	capBounce(f, Result{}, Item{BounceCount: 3})
	if !strings.Contains(f["question"], "Sent back 3 times") || f["decision_kind"] != "scope" {
		t.Fatalf("runner's question: %v", f)
	}
}

// reviewRig is a PR branch on the remote and a review worktree detached at its head, as
// prepareReview makes it.
func reviewRig(t *testing.T) (r gitRig, wt, head string) {
	r = newGitRig(t)
	bwt := filepath.Join(t.TempDir(), "build")
	if _, err := r.g.AddWorktree(r.ctx, r.mirror, bwt, "loop/1-x", "main", Recorded{}); err != nil {
		t.Fatal(err)
	}
	head = r.commitIn(bwt, "b.txt")
	if err := r.g.PushBranch(r.ctx, r.mirror, "loop/1-x"); err != nil {
		t.Fatal(err)
	}
	gitT(t, r.mirror, "worktree", "remove", "--force", bwt)
	wt = filepath.Join(t.TempDir(), "review")
	if err := r.g.AddDetached(r.ctx, r.mirror, wt, head); err != nil {
		t.Fatal(err)
	}
	return r, wt, head
}

func TestStageReviewFix(t *testing.T) {
	r, wt, head := reviewRig(t)
	os.WriteFile(filepath.Join(wt, "b.txt"), []byte("b, fixed\n"), 0o644)
	os.WriteFile(filepath.Join(wt, "b_test.txt"), []byte("the empty case\n"), 0o644)
	os.MkdirAll(filepath.Join(wt, "out"), 0o755)
	os.WriteFile(filepath.Join(wt, "out", "coverage.out"), []byte("junk\n"), 0o644)
	os.MkdirAll(filepath.Join(wt, ".loop", "evidence"), 0o755)
	os.WriteFile(filepath.Join(wt, ".loop", "evidence", "check.txt"), []byte("ok\n"), 0o644)

	// Build output the result does not name is refused; so is a new file that is not there.
	if _, _, reject, err := r.g.stageReviewFix(r.ctx, wt, head, []string{"b_test.txt"}); err != nil || !strings.Contains(reject, "out/coverage.out") {
		t.Fatalf("stray file: %q %v", reject, err)
	}
	if _, _, reject, err := r.g.stageReviewFix(r.ctx, wt, head, []string{"b_test.txt", "out/coverage.out", "nope.txt"}); err != nil || !strings.Contains(reject, `"nope.txt"`) {
		t.Fatalf("a missing new file: %q %v", reject, err)
	}
	os.RemoveAll(filepath.Join(wt, "out"))
	numstat, names, reject, err := r.g.stageReviewFix(r.ctx, wt, head, []string{"b_test.txt"})
	if err != nil || reject != "" {
		t.Fatalf("%q %v", reject, err)
	}
	if strings.Join(names, ",") != "M\tb.txt,A\tb_test.txt" || len(numstat) != 2 {
		t.Fatalf("staged %q %q", names, numstat)
	}
	// The worktree moved off the reviewed head: never commit over it.
	if _, _, _, err := r.g.stageReviewFix(r.ctx, wt, strings.Repeat("0", 40), nil); err == nil || !strings.Contains(err.Error(), "not the reviewed head") {
		t.Fatalf("moved head: %v", err)
	}
}

func TestCommitAndPushReviewFix(t *testing.T) {
	r, wt, head := reviewRig(t)
	os.WriteFile(filepath.Join(wt, "b.txt"), []byte("b, fixed\n"), 0o644)
	if _, _, reject, err := r.g.stageReviewFix(r.ctx, wt, head, nil); err != nil || reject != "" {
		t.Fatalf("%q %v", reject, err)
	}
	// A refused push leaves the mirror's branch where it was.
	refuse := func(context.Context, string, string) error { return errors.New("rejected: non-fast-forward") }
	if _, err := r.g.commitAndPushReviewFix(r.ctx, wt, r.mirror, "loop/1-x", "review: fix b", refuse); err == nil {
		t.Fatal("a refused push succeeded")
	}
	if got := r.g.revParse(r.ctx, r.mirror, "refs/heads/loop/1-x"); got != head {
		t.Fatalf("the mirror's branch is %s after a refused push, want %s", got, head)
	}
	// The real push: the remote's branch is the fix, on top of the reviewed head, as jarvis-loop.
	gitT(t, wt, "reset", "-q", "--soft", head)
	got, err := r.g.commitAndPushReviewFix(r.ctx, wt, r.mirror, "loop/1-x", "review: fix b", r.g.PushBranch)
	if err != nil {
		t.Fatal(err)
	}
	if remote := gitT(t, r.remote, "rev-parse", "refs/heads/loop/1-x"); remote != got || got == head {
		t.Fatalf("remote %s, fix %s, reviewed %s", remote, got, head)
	}
	if p := gitT(t, r.remote, "rev-parse", got+"^"); p != head {
		t.Fatalf("the fix's parent is %s, want the reviewed head", p)
	}
	if who := gitT(t, r.remote, "log", "-1", "--format=%an", got); who != "jarvis-loop" {
		t.Fatalf("author %q", who)
	}
}
