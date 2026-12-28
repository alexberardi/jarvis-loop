package store

import (
	"context"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// coverXGo makes the test merges (repo o/r, "M x.go") ones the journey covers.
func coverXGo(t *testing.T) {
	t.Helper()
	old := pipeline.JourneyRules
	pipeline.JourneyRules = []pipeline.HoldRule{{Name: "settings", Repo: "o/r", Glob: "x.go"}}
	t.Cleanup(func() { pipeline.JourneyRules = old })
}

func reportJourney(t *testing.T, s *Store, id int64, status string, envMissing bool) Regression {
	t.Helper()
	r, err := s.RegressionResult(context.Background(), runner, id, RegressionReport{ServerHead: shaA, GoogleEnvMissing: envMissing,
		Tests: []RegressionReportTest{{Suite: "journey", Title: "Calendar installs from the Pantry onto the agent", Status: status, Error: "timeout"}}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func kindCount(t *testing.T, s *Store, kind string) int {
	t.Helper()
	var n int
	if err := s.r.QueryRow(`SELECT COUNT(*) FROM events WHERE kind = ?`, kind).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// #251: a merge the journey covers queues one staging-journey run once the merges settle, and not
// again for merges that run had.
func TestJourneyAutoQueue(t *testing.T) {
	coverXGo(t)
	s, clk := open(t)
	toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"})
	clk.Advance(pipeline.AutoRegressionSettle - time.Minute)
	if c := claimReg(t, s); c != nil {
		t.Fatalf("claimed before the merge settled: %+v", c.Reg)
	}
	clk.Advance(time.Minute)
	c := claimReg(t, s)
	if c == nil || c.Reg == nil || c.Reg.Suite != pipeline.SuiteJourney || c.Reg.Via != "auto" {
		t.Fatalf("claim %+v", c)
	}
	reportJourney(t, s, c.Reg.ID, "passed", false)
	clk.Advance(time.Hour)
	if c := claimReg(t, s); c != nil {
		t.Fatalf("queued again for merges the last run had: %+v", c.Reg)
	}
}

// #251: a covered item's qa ping is held until a journey run claimed after its merge is green; a
// red run keeps it held and files one item, which a second red run names again; the green run
// records the held ping's release; the consent ask is recorded once.
func TestJourneyHoldsQAPingAndFilesRedRuns(t *testing.T) {
	coverXGo(t)
	s, clk := open(t)
	ctx := context.Background()
	it := toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"})
	if held, err := s.JourneyHeld(ctx, it.ID); err != nil || !held {
		t.Fatalf("held %v %v", held, err)
	}
	qaClaim(t, s)
	if _, err := s.Advance(ctx, runner, it.ID, pipeline.QANeedsUser,
		map[string]string{"summary": "s", "category": "real_account", "reason": "the user's own Google"}, nil); err != nil {
		t.Fatal(err)
	}

	var filed int64
	for i := range 2 {
		clk.Advance(time.Minute)
		r := queueReg(t, s, pipeline.SuiteJourney)
		claimReg(t, s)
		got := reportJourney(t, s, r.ID, "failed", true)
		if got.Status != RegFailed {
			t.Fatalf("status %s", got.Status)
		}
		d := regDoneData(t, s)
		id := int64(d["filed"].(float64))
		if i == 0 {
			filed = id
			if d["filed_existing"] != nil {
				t.Fatal("the first red run named an existing item")
			}
		} else if id != filed || d["filed_existing"] != true {
			t.Fatalf("second red run filed %v, want the open #%d: %v", id, filed, d)
		}
		if held, _ := s.JourneyHeld(ctx, it.ID); !held {
			t.Fatal("a red run let the ping through")
		}
	}
	fd, err := s.GetItem(ctx, filed)
	if err != nil || fd.Item.Priority != "P1" {
		t.Fatalf("filed %+v %v", fd.Item, err)
	}
	if n := kindCount(t, s, KindJourneyConsentAsked); n != 1 {
		t.Fatalf("asked for consent %d times", n)
	}
	if n := kindCount(t, s, KindJourneyCleared); n != 0 {
		t.Fatalf("cleared by red runs: %d", n)
	}
	clk.Advance(time.Minute)
	r := queueReg(t, s, pipeline.SuiteJourney)
	claimReg(t, s)
	if got := reportJourney(t, s, r.ID, "passed", false); got.Status != RegPassed {
		t.Fatalf("status %s", got.Status)
	}
	if held, _ := s.JourneyHeld(ctx, it.ID); held {
		t.Fatal("still held after a green run")
	}
	if n := kindCount(t, s, KindJourneyCleared); n != 1 {
		t.Fatalf("cleared %d times", n)
	}
	// A later green run does not release it again.
	clk.Advance(time.Minute)
	r = queueReg(t, s, pipeline.SuiteJourney)
	claimReg(t, s)
	reportJourney(t, s, r.ID, "passed", false)
	if n := kindCount(t, s, KindJourneyCleared); n != 1 {
		t.Fatalf("cleared %d times", n)
	}
}

// A merge the journey does not cover ("M x.go" in o/r under the real rules) queues no run and
// holds no ping.
func TestJourneyUncovered(t *testing.T) {
	s, clk := open(t)
	it := toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"})
	if held, err := s.JourneyHeld(context.Background(), it.ID); err != nil || held {
		t.Fatalf("held %v %v", held, err)
	}
	clk.Advance(pipeline.AutoRegressionSettle)
	if c := claimReg(t, s); c != nil {
		t.Fatalf("an uncovered merge queued %+v", c.Reg)
	}
}
