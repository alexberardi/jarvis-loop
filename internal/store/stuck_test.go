package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

func stuckTriggers(t *testing.T, s *Store) []int64 {
	t.Helper()
	var ids []int64
	if q := queued(t, s); q != nil {
		for _, tr := range q.Triggers {
			if tr.Reason == pipeline.TriggerStuck {
				ids = append(ids, tr.ItemID)
			}
		}
	}
	return ids
}

func snapItem(t *testing.T, s *Store, id int64) OrchSnapItem {
	t.Helper()
	snap, err := s.OrchSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range snap.Items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("#%d not in the snapshot", id)
	return OrchSnapItem{}
}

// An item that stays in its stage past StuckAfter gets one orchestrator turn per stage entry; its
// retries in the stage do not reset the clock; twice the limit is level 2 (the brief's).
func TestStuckDetector(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	it := add(t, s, "x", "")
	claim(t, s, "a")
	if _, err := s.Advance(ctx, runner, it.ID, pipeline.Failed, map[string]string{
		"error": "the runner could not prepare the run: fatal: unable to access 'https://github.com/o/r.git/': Could not resolve host: github.com"}, nil); err != nil {
		t.Fatal(err)
	}
	clk.Advance(29 * time.Minute)
	s.OrchTick(ctx)
	if got := stuckTriggers(t, s); len(got) != 0 {
		t.Fatalf("stuck too soon: %v", got)
	}
	if st := snapItem(t, s, it.ID).Stuck; st != nil {
		t.Fatalf("snapshot stuck too soon: %+v", st)
	}
	clk.Advance(time.Minute)
	s.OrchTick(ctx)
	if got := stuckTriggers(t, s); len(got) != 1 || got[0] != it.ID {
		t.Fatalf("stuck triggers %v, want #%d", got, it.ID)
	}
	st := snapItem(t, s, it.ID).Stuck
	if st == nil || st.Level != 1 || st.Tried != "1 run, 1 automatic retry" || !strings.Contains(st.LastError, "Could not resolve host") {
		t.Fatalf("stuck %+v", st)
	}
	cl := claimKinds(t, s, "o", pipeline.WorkOrchestrate)
	finish(t, s, cl, "s")
	clk.Advance(30 * time.Minute)
	s.OrchTick(ctx)
	if got := stuckTriggers(t, s); len(got) != 0 {
		t.Fatalf("the same stage entry triggered twice: %v", got)
	}
	if st := snapItem(t, s, it.ID).Stuck; st == nil || st.Level != 2 {
		t.Fatalf("long stuck: %+v", st)
	}
}

// An item never claimed in its stage waits in the queue: idle and the runway cover it, not stuck.
func TestStuckNeedsARun(t *testing.T) {
	s, clk := open(t)
	it := add(t, s, "x", "")
	clk.Advance(2 * time.Hour)
	if st := snapItem(t, s, it.ID).Stuck; st != nil {
		t.Fatalf("an unclaimed item is stuck: %+v", st)
	}
}
