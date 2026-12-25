package runner

import (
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
	capBounce(f, Result{}, 1)
	if len(f) != 0 {
		t.Fatalf("below the cap: %v", f)
	}
	capBounce(f, Result{Question: "Keep the cache?", DecisionKind: "design"}, 2)
	if f["question"] != "Keep the cache?" || f["decision_kind"] != "design" {
		t.Fatalf("agent's question: %v", f)
	}
	f = map[string]string{}
	capBounce(f, Result{}, 3)
	if !strings.Contains(f["question"], "Sent back 3 times") || f["decision_kind"] != "scope" {
		t.Fatalf("runner's question: %v", f)
	}
}
