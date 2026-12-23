package store

import (
	"context"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// A runner says it is draining (loop-runner drain); its next claim, after the restart, says it
// works again. The orchestrator's snapshot shows the state too.
func TestRunnerDrainingUntilItClaims(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if err := s.SetRunnerState(ctx, "devbox", "asleep"); code(err) != pipeline.CodeInvalidField {
		t.Fatalf("an unknown state: %v", err)
	}
	if err := s.SetRunnerState(ctx, "devbox", RunnerDraining); err != nil {
		t.Fatal(err)
	}
	got, err := s.RunnerStates(ctx)
	if err != nil || len(got) != 1 || got[0].Name != "devbox" || got[0].State != RunnerDraining || !got[0].Since.Equal(t0) {
		t.Fatalf("states %+v %v", got, err)
	}
	snap, err := s.OrchSnapshot(ctx)
	if err != nil || len(snap.Runners) != 1 || snap.Runners[0].State != RunnerDraining {
		t.Fatalf("snapshot runners %+v %v", snap.Runners, err)
	}
	if _, err := s.Claim(ctx, "devbox", pipeline.ClaimRequest{Runner: "devbox", Agent: "devbox-1"}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.RunnerStates(ctx); err != nil || len(got) != 0 {
		t.Fatalf("still %+v after a claim (%v)", got, err)
	}
}

// A deploy or upgrade that failed twice is one event on no item; only a known what, a one-line
// step and a commit sha get in (the bot posts them to Slack).
func TestLoopFailed(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	const sha = "0123456789abcdef0123456789abcdef01234567"
	for _, c := range []struct{ what, step, rev string }{
		{"reboot", "build", sha},
		{"upgrade", "", sha},
		{"upgrade", "build\nlog line", sha},
		{"deploy", "flyctl deploy", "main; rm -rf"},
	} {
		if err := s.LoopFailed(ctx, "devbox", c.what, c.step, c.rev); code(err) != pipeline.CodeInvalidField {
			t.Fatalf("%+v: %v", c, err)
		}
	}
	if err := s.LoopFailed(ctx, "devbox", "deploy", "deploy: flyctl deploy", sha); err != nil {
		t.Fatal(err)
	}
	e, ok, err := s.LastEvent(ctx, KindLoopFailed)
	if err != nil || !ok || e.ItemID != 0 || e.Actor != "runner:devbox" || e.Data["step"] != "deploy: flyctl deploy" || e.Data["revision"] != sha {
		t.Fatalf("%+v %v %v", e, ok, err)
	}
}

// A failed loop-deploy is one run on GitHub, whichever runners see it: one event per revision.
// Each runner's upgrade is its own failure.
func TestLoopFailedDeployOncePerRevision(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	const a, b = "0123456789abcdef0123456789abcdef01234567", "89abcdef0123456789abcdef0123456789abcdef"
	for _, c := range []struct{ runner, what, rev string }{
		{"devbox", "deploy", a}, {"mini", "deploy", a}, {"mini", "deploy", b},
		{"devbox", "upgrade", a}, {"mini", "upgrade", a},
	} {
		if err := s.LoopFailed(ctx, c.runner, c.what, "flyctl deploy", c.rev); err != nil {
			t.Fatal(err)
		}
	}
	count := func(what, rev string) (n int) {
		if err := s.w.QueryRow(`SELECT COUNT(*) FROM events WHERE kind = ? AND json_extract(data, '$.what') = ? AND json_extract(data, '$.revision') = ?`,
			KindLoopFailed, what, rev).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if d, db, u := count("deploy", a), count("deploy", b), count("upgrade", a); d != 1 || db != 1 || u != 2 {
		t.Fatalf("deploy %s: %d, deploy %s: %d, upgrade %s: %d; want 1, 1, 2", a, d, b, db, a, u)
	}
}
