package pipeline

import (
	"strings"
	"testing"
)

// The bounce cap: past BounceCap bounces, a review's bounce is a question for the user with a
// decision kind, never generic notes (docs/decisions/2026-12-24-review-finishes.md).
func TestBounceCap(t *testing.T) {
	notes := map[string]string{"notes": "add a test for the empty case"}
	ask := map[string]string{"notes": "n", "question": "Keep the cache, or drop it and re-read?", "decision_kind": "design"}
	cases := []struct {
		name     string
		bounces  int
		qwen     bool
		fields   map[string]string
		code     string
		stage    Stage
		question string
	}{
		{"first bounce goes to build", 0, false, notes, "", Build, ""},
		{"second bounce goes to the user, as before", 1, false, notes, "", NeedsYou, "add a test for the empty case"},
		{"third generic bounce refused", 2, false, notes, CodeMissingField, "", ""},
		{"third bounce asks one question", 2, false, ask, "", NeedsYou, DecisionPrefix + "design): Keep the cache, or drop it and re-read?"},
		{"later bounces too", 5, false, ask, "", NeedsYou, DecisionPrefix + "design): "},
		{"unknown decision kind", 2, false, map[string]string{"notes": "n", "question": "q?", "decision_kind": "vibes"}, CodeInvalidField, "", ""},
		{"question without a kind", 2, false, map[string]string{"notes": "n", "question": "q?"}, CodeInvalidField, "", ""},
		// A qwen build's bounce is qwen's failure, not the item's (it never counts).
		{"qwen build not capped", 2, true, notes, "", Build, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			it := item(Review)
			it.BounceCount = c.bounces
			if c.qwen {
				it.BuiltBy, it.Builder = BuilderQwen, BuilderQwen
			}
			tr, err := ApplyAdvance(it, Advance{Outcome: Bounce, Agent: "reviewer", Fields: c.fields}, t0)
			wantCode(t, err, c.code)
			if c.code != "" {
				return
			}
			if tr.Item.Stage != c.stage {
				t.Fatalf("stage %s, want %s", tr.Item.Stage, c.stage)
			}
			if c.question != "" && !strings.HasPrefix(tr.Item.Question, c.question) {
				t.Fatalf("question %q, want %q", tr.Item.Question, c.question)
			}
			if c.stage == NeedsYou && tr.Item.ReturnStage != Build {
				t.Fatalf("returns to %s, want build", tr.Item.ReturnStage)
			}
		})
	}
}

// A review's own fix goes back to review as a new head, and the reviewer becomes that head's
// builder: it can never approve its own fix.
func TestReviewerFix(t *testing.T) {
	fix := func(from string) Advance {
		return Advance{Outcome: BackToReview, Agent: "reviewer-1", HoldRules: DefaultHoldRules(), ChangedPaths: clean,
			Fields: map[string]string{"notes": "added the missing test", "head_sha": sha2, FieldReviewerFix: "true", FieldFixedFrom: from}}
	}
	cases := []struct {
		name  string
		stage Stage
		adv   Advance
		code  string
	}{
		{"review fixes its head", Review, fix(sha1), ""},
		{"fix of another head", Review, fix(shaM), CodeSHAMismatch},
		{"land never fixes", Land, fix(sha1), CodeWrongStage},
		{"fix with no agent", Review, func() Advance { a := fix(sha1); a.Agent = ""; return a }(), CodeMissingField},
		{"fix with needs_qa", Review, func() Advance { a := fix(sha1); a.Fields["needs_qa"] = "true"; return a }(), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			it := item(c.stage)
			it.BounceCount = 2
			tr, err := ApplyAdvance(it, c.adv, t0)
			wantCode(t, err, c.code)
			if c.code != "" {
				return
			}
			got := tr.Item
			if got.NeedsQA != (c.adv.Fields["needs_qa"] == "true") {
				t.Fatalf("needs_qa %v", got.NeedsQA)
			}
			if got.Stage != Review || got.HeadSHA != sha2 || got.BuilderAgent != "reviewer-1" || got.BounceCount != 2 {
				t.Fatalf("after the fix: stage %s head %s builder %q bounces %d", got.Stage, got.HeadSHA, got.BuilderAgent, got.BounceCount)
			}
			// The fixer cannot approve its own fix; another review can.
			_, err = ApplyAdvance(got, Advance{Outcome: Approved, Agent: "reviewer-1", Fields: map[string]string{"summary": "s", "head_sha": sha2}}, t0)
			wantCode(t, err, CodeSameAgent)
			tr, err = ApplyAdvance(got, Advance{Outcome: Approved, Agent: "reviewer-2", Fields: map[string]string{"summary": "s", "head_sha": sha2}}, t0)
			wantCode(t, err, "")
			if tr.Item.Stage != Land {
				t.Fatalf("delta check approved: stage %s", tr.Item.Stage)
			}
		})
	}
}

// A held item is never fixed by its review: it merges only on a review of its whole head.
func TestReviewerFixRefusedOnHeld(t *testing.T) {
	it := item(Review)
	it.Risk, it.HoldReason = RiskHold, "auth: internal/api/auth.go"
	_, err := ApplyAdvance(it, Advance{Outcome: BackToReview, Agent: "reviewer-1", HoldRules: DefaultHoldRules(), ChangedPaths: clean,
		Fields: map[string]string{"notes": "n", "head_sha": sha2, FieldReviewerFix: "true", FieldFixedFrom: sha1}}, t0)
	wantCode(t, err, CodeInvalidField)
	// A head that moved outside the loop still goes back to review on a held item.
	_, err = ApplyAdvance(it, Advance{Outcome: BackToReview, Agent: "reviewer-1", HoldRules: DefaultHoldRules(), ChangedPaths: clean,
		Fields: map[string]string{"notes": "head moved", "head_sha": sha2}}, t0)
	wantCode(t, err, "")
}
