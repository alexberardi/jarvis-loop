package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// The #14 case: triage asked for emulator + macos, the only runner offers emulator. The flag
// queues an orchestrator look; it may narrow to emulator (never widen), and the item is claimed.
func TestOrchResourcesNarrowsUnservable(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	it := add(t, s, "screenshots", "P2")
	triagedWith(t, s, it, "emulator,macos", "emulator")
	if q := queued(t, s); q == nil || !slices.Contains(reasons(q.Triggers), pipeline.TriggerUnservable) {
		t.Fatalf("no unservable trigger queued: %+v", q)
	}
	for _, x := range []struct {
		res  []string
		code string
	}{{[]string{"emulator", "gpu"}, pipeline.CodeLimit}, {[]string{"macos"}, pipeline.CodeLimit}, {[]string{"emulator", "macos"}, pipeline.CodeInvalidField}} {
		if _, err := s.OrchResources(ctx, orch, it.ID, x.res, "r"); code(err) != x.code {
			t.Fatalf("%v: %v, want %s", x.res, err, x.code)
		}
	}
	if _, err := s.OrchResources(ctx, orch, it.ID, []string{"emulator"}, ""); code(err) != pipeline.CodeMissingField {
		t.Fatalf("no reason: %v", err)
	}
	got, err := s.OrchResources(ctx, orch, it.ID, []string{"emulator"}, "only devbox runs; the screenshots are Android")
	if err != nil || !slices.Equal(got.Resources, []string{"emulator"}) {
		t.Fatalf("%+v %v", got.Resources, err)
	}
	if e := newest(t, s, it.ID); e.Kind != pipeline.KindResources || e.Data["unstuck"] != true || e.Actor != orch {
		t.Fatalf("event %+v", e)
	}
	if b := boardItem(t, s, it.ID); b.Unservable != nil {
		t.Fatalf("still flagged: %v", b.Unservable)
	}
	if c := claim(t, s, "agent-1", "emulator"); c == nil || c.Item.ID != it.ID {
		t.Fatalf("not claimed: %+v", c)
	}
	if got := kindsOf(t, s, it.ID, KindUnservable, KindServable); !slices.Equal(got, []string{KindUnservable}) {
		t.Fatalf("flag events %v", got)
	}
}

func TestOrchKeepOnClosedDependency(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	a, b, c := add(t, s, "a", ""), add(t, s, "b", ""), add(t, s, "c", "")
	triagedWith(t, s, a, "")
	if _, err := s.Link(ctx, user, a.ID, []int64{b.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OrchKeep(ctx, orch, a.ID, 0, "r"); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("not on the question: %v", err)
	}
	if _, err := s.Drop(ctx, user, b.ID, "dup of c"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OrchKeep(ctx, orch, a.ID, a.ID, "r"); code(err) != pipeline.CodeInvalidField {
		t.Fatalf("relink to itself: %v", err)
	}
	got, err := s.OrchKeep(ctx, orch, a.ID, c.ID, "#b was dropped as a duplicate of #c")
	if err != nil || got.Stage != pipeline.Build || !slices.Equal(got.DependsOn, []int64{c.ID}) {
		t.Fatalf("%+v %v", got, err)
	}
	if e := newest(t, s, a.ID); e.Kind != pipeline.KindKept || e.Data["unstuck"] != true || e.Data["after"] != float64(c.ID) {
		t.Fatalf("event %+v", e)
	}
}

func TestOrchRebuildOncePerHead(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	it := add(t, s, "x", "")
	triagedWith(t, s, it, "")
	ask := func(q string) {
		t.Helper()
		if c := claim(t, s, "agent-1"); c == nil || c.Item.ID != it.ID {
			t.Fatalf("claim: %+v", c)
		}
		if _, err := s.Advance(ctx, runner, it.ID, pipeline.Question, map[string]string{"question": q}, nil); err != nil {
			t.Fatal(err)
		}
	}
	ask("which wording do you want?")
	if _, err := s.OrchRebuild(ctx, orch, it.ID, pipeline.RebuildRedMain, "r"); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("product question: %v", err)
	}
	if _, err := s.Answer(ctx, user, it.ID, "the short one"); err != nil {
		t.Fatal(err)
	}
	ask("CI failed on `abc1234`: test (main was red)")
	got, err := s.OrchRebuild(ctx, orch, it.ID, pipeline.RebuildRedMain, "main's fix #9 merged")
	if err != nil || got.Stage != pipeline.Build {
		t.Fatalf("%+v %v", got.Stage, err)
	}
	if e := newest(t, s, it.ID); e.Kind != "rebuild" || e.Data["unstuck"] != true || e.Data["cause"] != pipeline.RebuildRedMain {
		t.Fatalf("event %+v", e)
	}
	ask("CI failed on `abc1234`: test (main was red)")
	if _, err := s.OrchRebuild(ctx, orch, it.ID, pipeline.RebuildRedMain, "again"); code(err) != pipeline.CodeLimit {
		t.Fatalf("second rebuild on the head: %v", err)
	}
}

func TestUnmovedWatchdog(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	tick := func(d time.Duration) {
		t.Helper()
		clk.Advance(d)
		if err := s.OrchTick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	a := add(t, s, "a", "")         // triage, never claimed: stalls
	b := add(t, s, "b", "")         // a blocker, itself stalled
	c := add(t, s, "c", "")         // waits on b while b is open, then on a dropped b
	qa := add(t, s, "qa", "")       // in qa, awaiting the user's look
	auto := add(t, s, "auto", "")   // in qa with an automatic check pending: watched
	agent := add(t, s, "agent", "") // in qa, the QA agent's to take (its own unclaimed timer)
	if _, err := s.Link(ctx, user, c.ID, []int64{b.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.Exec(`UPDATE items SET stage = 'qa', proof = '' WHERE id = ?`, qa.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.Exec(`UPDATE items SET stage = 'qa', proof = ? WHERE id = ?`,
		`{"checks":[{"kind":"command","run":"true","state":"pending"}]}`, auto.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.Exec(`UPDATE items SET stage = 'qa', proof = '', merge_sha = 'abc1234' WHERE id = ?`, agent.ID); err != nil {
		t.Fatal(err)
	}
	tick(pipeline.UnmovedAfter - time.Minute)
	if got := kindsOf(t, s, a.ID, KindUnmoved); got != nil {
		t.Fatalf("unmoved before 2h: %v", got)
	}
	// auto's proof is re-checked with no change: not a move (#238).
	recordEvent(t, s, Event{ItemID: auto.ID, Actor: "runner:" + runner, Kind: KindProofChecked, Data: map[string]any{"changed": false}})
	tick(time.Minute)
	for id, want := range map[int64]int{a.ID: 1, b.ID: 1, c.ID: 0, qa.ID: 0, auto.ID: 1, agent.ID: 0} {
		if got := len(kindsOf(t, s, id, KindUnmoved)); got != want {
			t.Errorf("#%d: %d unmoved events, want %d", id, got, want)
		}
	}
	if q := queued(t, s); q == nil || !slices.Contains(reasons(q.Triggers), pipeline.TriggerUnmoved) {
		t.Fatalf("no unmoved trigger: %+v", q)
	}
	tick(time.Hour)
	if got := kindsOf(t, s, a.ID, KindUnmoved); len(got) != 1 {
		t.Fatalf("one per stall: %v", got)
	}
	if bi := boardItem(t, s, a.ID); bi.Unmoved != 3 {
		t.Fatalf("board unmoved %dh, want 3", bi.Unmoved)
	}
	snap, err := s.OrchSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, si := range snap.Items {
		if si.ID == a.ID && si.Unmoved != int64((3*time.Hour)/time.Second) {
			t.Fatalf("snapshot unmoved %d", si.Unmoved)
		}
	}

	// b is dropped: c's blocker is closed and will never release it, so c is judged by its own
	// stillness from then on.
	if _, err := s.Drop(ctx, user, b.ID, "no"); err != nil {
		t.Fatal(err)
	}
	tick(pipeline.UnmovedAfter)
	if got := kindsOf(t, s, c.ID, KindUnmoved); len(got) != 1 {
		t.Fatalf("c with a closed blocker: %v", got)
	}

	// a moves (claimed and asked): a new stall later is a new look.
	claim(t, s, "agent-1")
	tick(pipeline.UnmovedAfter)
	if bi := boardItem(t, s, qa.ID); bi.Unmoved != 0 {
		t.Fatalf("qa awaiting a person shows unmoved %dh", bi.Unmoved)
	}

	// Stopped: nothing is unmoved.
	if _, err := s.w.Exec(`UPDATE control SET stopped = 1`); err != nil {
		t.Fatal(err)
	}
	if bi := boardItem(t, s, auto.ID); bi.Unmoved != 0 {
		t.Fatalf("stopped loop shows unmoved %dh", bi.Unmoved)
	}
}

// Two items stall at once: each gets its one escalation, past the 10-minute rate limit, but only
// one per stall.
func TestUnmovedEscalationsNotRateLimited(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	a, b := add(t, s, "a", ""), add(t, s, "b", "")
	if _, err := s.OrchEscalate(ctx, orch, 0, "something else", "do x", "r"); err != nil {
		t.Fatal(err)
	}
	clk.Advance(pipeline.UnmovedAfter)
	if err := s.OrchTick(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{a.ID, b.ID} {
		if _, err := s.OrchEscalate(ctx, orch, id, "it has not moved", "answer it", "watchdog"); err != nil {
			t.Fatalf("#%d: %v", id, err)
		}
	}
	if _, err := s.OrchEscalate(ctx, orch, a.ID, "again", "answer it", "r"); code(err) != pipeline.CodeTooSoon {
		t.Fatalf("a second escalation for the stall: %v", err)
	}
}
