package pipeline

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// The failures of 2026-12-23..24 that asked the user about the runner (#69, #84/#109, #95), and
// the item failures that must stay the item's.
func TestInfraClass(t *testing.T) {
	cases := []struct{ msg, transient, want string }{
		// #69: the devbox's mise node had no npm.
		{"the runner could not prepare the run: setup \"npm ci\": exit status 127: bash: line 1: npm: command not found", "", InfraSetup},
		{"the runner's verify did not run: verify cannot run: bubblewrap (the fence for setup and verify commands) does not work: /usr/bin/bwrap: exit status 1", "", InfraSetup},
		// #84/#109: the admin UI screenshots step ran before .sandbox/ existed.
		{"runner config: verify \"admin UI screenshots\" failed at once (exit 1 in 0s: ls: cannot access '.sandbox/default/shots': No such file or directory); the step, not the change, nothing was pushed. Last output: done", "", InfraVerifyConfig},
		{"the runner's verify \"e2e\" could not read /home/x/.config: verify_mask hides it from fenced steps, so this is the runner's config, not the change; nothing was pushed", "", InfraVerifyConfig},
		// #95: the review was of a head the PR had moved past.
		{"PR #200 is OPEN at 1b44419aa, but the review is of d1647e9bb; not posted. Last output: approved", "", InfraStaleHead},
		// #70/#92: the memory cap killed the Android build again after its retry.
		{"out of memory: the build agent session peaked at 7.9 GiB (limit 7.5 GiB); the runner's memory cap killed it", ClassOOM, InfraCap},
		// The item's own: stays a failure (needs_you, the orchestrator).
		{"the agent exited (code 1) without a usable .loop/result.json (x). Last output: runner config: npm", "", ""},
		{"PR #200 is MERGED at 1b44419aa, but the review is of d1647e9bb; not posted", "", ""},
		{"the run hit the time cap (90 minutes); work so far is on loop/1-x", "", ""},
		{"could not post the review on PR #4: exit status 1", "", ""},
		{"the runner could not prepare the run: loop/1-shoot-dark-mode-too in the runner's mirror and on the remote have diverged; reconcile them by hand", "", ""},
		// #546: whether the item needs the emulator is the user's call (loop resources), as before.
		{"the runner could not prepare the run: item #2 needs the emulator, which no agent's sandbox can reach (no /dev/kvm, no emulator, maestro or adb), and x has neither a harness", "", ""},
		{"the runner could not prepare the run: git fetch: Could not resolve host: github.com", "network", ""},
	}
	for _, c := range cases {
		if got := InfraClass(c.msg, c.transient); got != c.want {
			t.Errorf("InfraClass(%.80q) = %q, want %q", c.msg, got, c.want)
		}
	}
}

func TestInfraTitleIsOnePerCause(t *testing.T) {
	a := InfraTitle(InfraStaleHead, "devbox", "PR #200 is OPEN at 1b44419aa, but the review is of d1647e9bb; not posted")
	b := InfraTitle(InfraStaleHead, "devbox", "PR #201 is OPEN at 3c3c3c3c3, but the review is of 4d4d4d4d4; not posted")
	if a != b {
		t.Errorf("stale heads on one runner: %q != %q", a, b)
	}
	s1 := InfraTitle(InfraSetup, "devbox", "the runner could not prepare the run: setup \"npm ci\": exit status 127: npm: command not found. Last output: x")
	s2 := InfraTitle(InfraSetup, "devbox", "the runner could not prepare the run: setup \"npm ci\": exit status 127: npm: command not found. Last output: y")
	if s1 != s2 || !strings.HasPrefix(s1, "infra: setup on runner devbox: ") || strings.Contains(s1, "Last output") {
		t.Errorf("setup titles %q, %q", s1, s2)
	}
	if InfraTitle(InfraSetup, "mbp", "the runner could not prepare the run: x") == InfraTitle(InfraSetup, "devbox", "the runner could not prepare the run: x") {
		t.Error("another runner is another cause")
	}
}

func TestApplyInfraWait(t *testing.T) {
	now := time.Date(2026, 12, 24, 1, 0, 0, 0, time.UTC)
	for _, from := range []Stage{Build, Review, Triage} {
		before := Item{ID: 7, Stage: from, DependsOn: []int64{}}
		failed := Transition{Item: toNeedsYou(before, from, "x"), From: from, To: NeedsYou, Outcome: Failed, Kind: "advanced", Data: map[string]any{"error": "e"}}
		tr, ok := ApplyInfraWait(failed, before, 40, InfraSetup, map[int64]Stage{40: NeedsYou}, now)
		if !ok || tr.To == NeedsYou || tr.Item.Question != "" || !slices.Equal(tr.Item.DependsOn, []int64{40}) || tr.Data["infra_item"] != int64(40) || tr.Kind != "waiting" {
			t.Fatalf("%s: %+v %v", from, tr, ok)
		}
		want := Waiting
		if from == Triage {
			want = Triage
		}
		if tr.Item.Stage != want {
			t.Errorf("%s: stage %s, want %s", from, tr.Item.Stage, want)
		}
		if from != Triage && tr.Item.ReturnStage != from {
			t.Errorf("%s: returns to %s", from, tr.Item.ReturnStage)
		}
		// Released once the infra item merges.
		if from != Triage {
			if rel, ok := ApplyRelease(tr.Item, map[int64]Stage{40: QA}); !ok || rel.To != from {
				t.Errorf("%s: release %+v %v", from, rel, ok)
			}
		}
	}
	notFail := Transition{From: Build, To: Review, Outcome: PROpened}
	if _, ok := ApplyInfraWait(notFail, Item{}, 40, InfraSetup, nil, now); ok {
		t.Error("a pr_opened is not parked")
	}
}
