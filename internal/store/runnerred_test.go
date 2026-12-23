package store

import (
	"context"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// A pr_opened whose verify failed on main too files one P1 finding per repo, runner and tests; a
// second item with the same failure reuses it (a red_main_seen event), other tests get their own,
// and the items themselves go on to review (#24).
func TestRunnerRedMainFindingIsDeduped(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	items := []pipeline.Item{add(t, s, "a", "P2"), add(t, s, "b", "P2"), add(t, s, "c", "P2")}
	tests := map[int64]string{items[0].ID: "TestOneCameraFeedsHLSAndWebRTCViewers", items[1].ID: "TestOneCameraFeedsHLSAndWebRTCViewers",
		items[2].ID: "TestOpenSoundNearIsOnlySuggested"}
	reds := map[int64]int64{}
	reused := map[int64]bool{}
	// Claims come in the loop's order (a finding is P1, so it comes first): triage, build with the
	// verify fields, and a finding is parked with a question (it stays open).
	for len(reds) < len(items) {
		c := claim(t, s, "agent")
		if c == nil {
			t.Fatalf("nothing to claim; findings so far %v", reds)
		}
		id := c.Item.ID
		evidence(t, s, id)
		var err error
		switch {
		case tests[id] == "":
			_, err = s.Advance(ctx, runner, id, pipeline.Question, map[string]string{"question": "parked"}, nil)
		case c.Item.Stage == pipeline.Triage:
			_, err = s.Advance(ctx, runner, id, pipeline.Reproduced, map[string]string{"area": "a", "size": "S", "risk": "normal", "resources": ""}, nil)
		default:
			f := map[string]string{"repo": "o/r", "pr": "7", "branch": "loop/x", "head_sha": shaA,
				pipeline.FieldFailsOnMain: tests[id], pipeline.FieldFailsOnMainSteps: "race tests", pipeline.FieldFailsOnMainSHA: "89abcdef0123456789abcdef0123456789abcdef",
				pipeline.FieldFailsOnMainLog: "verify-1-race-tests-base.log"}
			var got pipeline.Item
			if got, err = s.Advance(ctx, runner, id, pipeline.PROpened, f, []string{"M x.go"}); err == nil && got.Stage != pipeline.Review {
				t.Fatalf("pr_opened left item %d in %s", id, got.Stage)
			}
			d, _ := s.GetItem(ctx, id)
			ev := d.Events[len(d.Events)-1]
			red, _ := ev.Data["red_main_item"].(float64)
			if ev.Kind != "advanced" || red == 0 {
				t.Fatalf("item %d's pr_opened event: %+v", id, ev)
			}
			reds[id], reused[id] = int64(red), ev.Data["red_main_reused"] == true
		}
		if err != nil {
			t.Fatalf("item %d in %s: %v", id, c.Item.Stage, err)
		}
	}
	a, b, c := items[0].ID, items[1].ID, items[2].ID
	if reds[a] != reds[b] || reds[c] == reds[a] || reused[a] || !reused[b] || reused[c] {
		t.Fatalf("findings %v reused %v: want a's and b's shared, c's its own", reds, reused)
	}
	d, err := s.GetItem(ctx, reds[a])
	if err != nil {
		t.Fatal(err)
	}
	if d.Item.Priority != "P1" || d.Item.Source != "finding" || d.Item.Title != "main red on runner "+runner+" in o/r: TestOneCameraFeedsHLSAndWebRTCViewers" ||
		pipeline.IsMainRed(d.Item) {
		t.Fatalf("finding %+v", d.Item)
	}
	seen := 0
	for _, e := range d.Events {
		if e.Kind == KindRedMainSeen {
			seen++
		}
	}
	if seen != 2 {
		t.Fatalf("%d red_main_seen events, want 2: %+v", seen, d.Events)
	}
	if fs, _ := s.Freezes(ctx); len(fs) != 0 {
		t.Fatalf("a runner's red main froze the repo: %+v", fs)
	}
}
