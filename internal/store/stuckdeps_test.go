package store

import (
	"context"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

func triggersFor(t *testing.T, s *Store, reason string) []int64 {
	var ids []int64
	if q := queued(t, s); q != nil {
		for _, tr := range q.Triggers {
			if tr.Reason == reason {
				ids = append(ids, tr.ItemID)
			}
		}
	}
	return ids
}

// #51: b waited 3h on a; a merges; b must be neither idle nor stuck right after, and the clock
// still runs from the merge.
func TestDependencyMergeRestartsStuckAndIdleClocks(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	var b pipeline.Item
	toMerged(t, s, runner, func(a pipeline.Item) {
		b = addAfter(t, s, "b", "P1", a.ID)
		clk.Advance(3 * time.Hour)
	}, nil)
	s.OrchTick(ctx)
	if got := triggersFor(t, s, pipeline.TriggerIdle); len(got) > 0 {
		t.Errorf("idle a moment after its dependency merged: %v (b=#%d)", got, b.ID)
	}
	if c := claim(t, s, "x"); c == nil || c.Item.ID != b.ID {
		t.Fatalf("claim: %+v", c)
	}
	clk.Advance(time.Minute)
	s.OrchTick(ctx)
	if got := triggersFor(t, s, pipeline.TriggerStuck); len(got) > 0 {
		t.Errorf("stuck a minute after its claim: %v", got)
	}
	if st := snapItem(t, s, b.ID).Stuck; st != nil {
		t.Errorf("snapshot stuck level %d since %s", st.Level, st.Since)
	}
	clk.Advance(pipeline.StuckAfter[pipeline.Triage])
	s.OrchTick(ctx)
	if got := triggersFor(t, s, pipeline.TriggerStuck); len(got) != 1 || got[0] != b.ID {
		t.Errorf("stuck triggers past the limit from the merge: %v, want [%d]", got, b.ID)
	}
	if st := snapItem(t, s, b.ID).Stuck; st == nil || st.Level != 1 {
		t.Errorf("snapshot stuck past the limit: %+v, want level 1", st)
	}
}

// An unclaimed item whose dependency merged goes idle IdleLimits after the merge, not before.
func TestIdleCountsFromDependencyMerge(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	var b pipeline.Item
	toMerged(t, s, runner, func(a pipeline.Item) {
		b = addAfter(t, s, "b", "P1", a.ID)
		clk.Advance(3 * time.Hour)
	}, nil)
	clk.Advance(pipeline.IdleLimits[pipeline.Triage] - time.Minute)
	s.OrchTick(ctx)
	if got := triggersFor(t, s, pipeline.TriggerIdle); len(got) > 0 {
		t.Errorf("idle before the limit from the merge: %v", got)
	}
	clk.Advance(2 * time.Minute)
	s.OrchTick(ctx)
	if got := triggersFor(t, s, pipeline.TriggerIdle); len(got) != 1 || got[0] != b.ID {
		t.Errorf("idle triggers past the limit from the merge: %v, want [%d]", got, b.ID)
	}
}

// An item that waited past StuckAfter with no runner able to serve it is not stuck once one comes:
// the clock runs from the servable event (#51).
func TestServableRestartsStuckClock(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	it := add(t, s, "mac app", "P1")
	triagedWith(t, s, it, "macos", "emulator", "gpu", "voice")
	clk.Advance(2 * pipeline.StuckAfter[pipeline.Build])
	c, err := s.Claim(ctx, "mini", pipeline.ClaimRequest{Runner: "mini", Agent: "agent-1", Capabilities: []string{"macos"}, Stages: []pipeline.Stage{pipeline.Build}})
	if err != nil || c == nil || c.Item.ID != it.ID {
		t.Fatalf("mini claim: %+v %v", c, err)
	}
	if got := kindsOf(t, s, it.ID, KindUnservable, KindServable); len(got) != 2 || got[1] != KindServable {
		t.Fatalf("events %v, want unservable then servable", got)
	}
	clk.Advance(time.Minute)
	s.OrchTick(ctx)
	if got := triggersFor(t, s, pipeline.TriggerStuck); len(got) > 0 {
		t.Errorf("stuck a minute after it became servable: %v", got)
	}
	if st := snapItem(t, s, it.ID).Stuck; st != nil {
		t.Errorf("snapshot stuck level %d since %s", st.Level, st.Since)
	}
	clk.Advance(pipeline.StuckAfter[pipeline.Build])
	s.OrchTick(ctx)
	if got := triggersFor(t, s, pipeline.TriggerStuck); len(got) != 1 || got[0] != it.ID {
		t.Errorf("stuck triggers past the limit from servable: %v, want [%d]", got, it.ID)
	}
	if st := snapItem(t, s, it.ID).Stuck; st == nil || st.Level != 1 {
		t.Errorf("snapshot stuck past the limit: %+v, want level 1", st)
	}
}
