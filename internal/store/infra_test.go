package store

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// #69 on two items: one infra item for the cause, in needs_you for the operator, both items
// waiting on it; dropping it (the operator fixed the box) sends both back to their stage.
func TestInfraFailureParksOnOneInfraItem(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	a, b := add(t, s, "a", ""), add(t, s, "b", "")
	setup := "the runner could not prepare the run: setup \"npm ci\": exit status 127: bash: npm: command not found"
	var infra int64
	for i, it := range []pipeline.Item{a, b} {
		if c := claim(t, s, "x"); c == nil || c.Item.ID != it.ID {
			t.Fatalf("claim %d: %+v", i, c)
		}
		got, err := s.Advance(ctx, runner, it.ID, pipeline.Failed, map[string]string{"error": setup + ". Last output: " + string(rune('a'+i))}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.Stage != pipeline.Triage || got.Question != "" || len(got.DependsOn) != 1 {
			t.Fatalf("item %d: %s %q %v", it.ID, got.Stage, got.Question, got.DependsOn)
		}
		if infra != 0 && got.DependsOn[0] != infra {
			t.Fatalf("second item waits on #%d, not #%d", got.DependsOn[0], infra)
		}
		infra = got.DependsOn[0]
	}
	d, err := s.GetItem(ctx, infra)
	if err != nil {
		t.Fatal(err)
	}
	if it := d.Item; it.Source != pipeline.SourceInfra || it.Priority != "P1" || it.Stage != pipeline.NeedsYou || it.ReturnStage != pipeline.Build || it.Repo != pipeline.LoopRepo || it.Question == "" {
		t.Fatalf("infra item: %+v", it)
	}
	n := 0
	for _, e := range d.Events {
		if e.Kind == KindInfraSeen {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d sightings, want 2", n)
	}
	if c := claim(t, s, "x"); c != nil {
		t.Fatalf("claimed while its infra item is open: %+v", c.Item)
	}
	if _, err := s.Drop(ctx, "cli:alex", infra, "reinstalled npm"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{a.ID, b.ID} {
		d, err := s.GetItem(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if d.Item.Stage != pipeline.Triage || slices.Contains(d.Item.DependsOn, infra) {
			t.Errorf("#%d after the drop: %s %v", id, d.Item.Stage, d.Item.DependsOn)
		}
	}
	if c := claim(t, s, "x"); c == nil {
		t.Fatal("nothing claimable once the cause is handled")
	}
}

// A stale review head parks a review item in waiting, and the infra item's merge releases it.
func TestInfraStaleHeadWaitsAndReleases(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	it := add(t, s, "a", "")
	toReview(t, s, it.ID)
	if c := claim(t, s, "y"); c == nil || c.Item.ID != it.ID {
		t.Fatalf("claim: %+v", c)
	}
	got, err := s.Advance(ctx, runner, it.ID, pipeline.Failed, map[string]string{
		"error": "PR #4 is OPEN at 1b44419aa, but the review is of d1647e9bb; not posted. Last output: ok"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Stage != pipeline.Waiting || got.ReturnStage != pipeline.Review || len(got.DependsOn) != 1 {
		t.Fatalf("parked: %s (return %s) %v", got.Stage, got.ReturnStage, got.DependsOn)
	}
	if _, err := s.Drop(ctx, "cli:alex", got.DependsOn[0], "head moved, fine"); err != nil {
		t.Fatal(err)
	}
	d, err := s.GetItem(ctx, it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Item.Stage != pipeline.Review {
		t.Fatalf("after the drop: %s", d.Item.Stage)
	}
}

// toReview takes item id through triage and build to review.
func toReview(t *testing.T, s *Store, id int64) {
	t.Helper()
	ctx := context.Background()
	for _, st := range []struct {
		out   pipeline.Outcome
		f     map[string]string
		paths []string
	}{
		{pipeline.Reproduced, map[string]string{"area": "a", "size": "S", "risk": "normal", "resources": ""}, nil},
		{pipeline.PROpened, map[string]string{"repo": "o/r", "pr": "4", "branch": "loop/1-x", "head_sha": shaA}, []string{"M x.go"}},
	} {
		if c := claim(t, s, "x"); c == nil || c.Item.ID != id {
			t.Fatalf("claim for %s: %+v", st.out, c)
		}
		evidence(t, s, id)
		if _, err := s.Advance(ctx, runner, id, st.out, st.f, st.paths); err != nil {
			t.Fatalf("%s: %v", st.out, err)
		}
	}
}

// #70/#92: the memory cap kills a build; the first kill is retried, the second waits on an infra
// item (cap), not the user.
func TestInfraCapAfterTheOOMRetry(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	it := add(t, s, "a", "")
	oom := map[string]string{"error": "out of memory: the build agent session peaked at 7.9 GiB (limit 7.5 GiB); the runner's memory cap killed it. Last output: x"}
	for i, want := range []pipeline.Stage{pipeline.Triage, pipeline.Triage} {
		if c := claim(t, s, "x"); c == nil || c.Item.ID != it.ID {
			t.Fatalf("claim %d: %+v", i, c)
		}
		got, err := s.Advance(ctx, runner, it.ID, pipeline.Failed, oom, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.Stage != want || (i == 1) != (len(got.DependsOn) == 1) {
			t.Fatalf("kill %d: %s %v", i+1, got.Stage, got.DependsOn)
		}
		clk.Advance(pipeline.AutoRetryBackoff[0])
	}
	if e := newest(t, s, it.ID); e.Kind != "waiting" || e.Data["infra_class"] != pipeline.InfraCap {
		t.Fatalf("second kill: %+v", e)
	}
}

// #84: the runner's VerifyConfigReason error (verify_test.go asserts this text) parks the item on
// one verify_config infra item, with no bounce and no question to the user (#112).
func TestInfraVerifyConfigWaits(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	it := add(t, s, "a", "")
	if c := claim(t, s, "x"); c == nil || c.Item.ID != it.ID {
		t.Fatalf("claim: %+v", c)
	}
	msg := `runner config: verify "admin UI screenshots" failed at once (exit 2 in 0s: ls: cannot access '.sandbox/shots': No such file or directory); the step, not the change, nothing was pushed`
	got, err := s.Advance(ctx, runner, it.ID, pipeline.Failed, map[string]string{"error": msg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Question != "" || got.BounceCount != 0 || len(got.DependsOn) != 1 {
		t.Fatalf("item: %s %q bounces %d deps %v", got.Stage, got.Question, got.BounceCount, got.DependsOn)
	}
	d, err := s.GetItem(ctx, got.DependsOn[0])
	if err != nil {
		t.Fatal(err)
	}
	if d.Item.Source != pipeline.SourceInfra || !strings.HasPrefix(d.Item.Title, "infra: verify_config ") {
		t.Fatalf("infra item: %q", d.Item.Title)
	}
}
