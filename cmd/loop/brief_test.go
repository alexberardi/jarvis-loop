package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestWriteBrief(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	var s briefSnap
	s.At, s.ActiveAgents = now, 4
	s.Items = []briefItem{
		{ID: 3, Title: "wake word", Repo: "alexberardi/jarvis-server", Priority: "P2", Stage: "needs_you", Question: "which mic?\nmore detail", AgeInStage: 7200},
		{ID: 4, Title: "hold me", Repo: "alexberardi/jarvis-loop", Priority: "P1", Stage: "held", HoldReason: "touches CI", HeadSHA: "abc123"},
		{ID: 5, Title: "after 4", Priority: "P3", Stage: "build", WaitingOn: []int64{4}},
		{ID: 6, Title: "needs a mac", Priority: "P3", Stage: "build", Unservable: []string{"macos"}},
		{ID: 7, Title: "trusted file", Priority: "P2", Stage: "needs_you"},
		{ID: 8, Title: "flaky build", Priority: "P2", Stage: "build", Stuck: &briefStuck{Level: 2, Since: now.Add(-3 * time.Hour),
			Tried: "4 runs, 2 automatic retries", LastError: "could not push\nmore"}},
		{ID: 10, Title: "slow review", Priority: "P3", Stage: "review", Stuck: &briefStuck{Level: 1, Since: now.Add(-40 * time.Minute)}},
	}
	s.Escalations = []briefEvent{
		{ItemID: 3, At: now.Add(-2 * time.Hour), Data: map[string]any{"recommendation": "old"}},
		{ItemID: 3, At: now.Add(-time.Hour), Data: map[string]any{"recommendation": "use the USB mic", "step": "plug it in"}},
	}
	s.Runway.Unblockers = append(s.Runway.Unblockers,
		struct {
			ItemID int64
			Action string
			Frees  int
			SHA    string `json:"sha"`
		}{ItemID: 4, Action: "approve", Frees: 1},
		struct {
			ItemID int64
			Action string
			Frees  int
			SHA    string `json:"sha"`
		}{ItemID: 7, Action: "trust", SHA: "def456"})
	s.Requests = []request{
		{ID: 2, By: "sam", Text: "turn the porch light on at sunset", CreatedAt: now.Add(-3 * time.Hour), Status: "Heard"},
		{ID: 3, By: "sam", Text: "already followed", Feature: "lights", Status: "Being planned"},
	}
	s.Runners = []briefRunner{{Name: "devbox", LastSeen: now.Add(-time.Minute)}, {Name: "mini", LastSeen: now.Add(-3 * time.Hour)}}
	var b bytes.Buffer
	writeBrief(&b, s, []freeze{{Repo: "alexberardi/jarvis-server", ItemID: 9, Jobs: []string{"test"}}})
	out := b.String()

	for _, want := range []string{
		"FROZEN alexberardi/jarvis-server",
		"REQUESTS (1)", "request 2 from sam, 3h ago, new: turn the porch light on at sunset",
		"→ loop request 2 --feature <name>", `→ loop request 2 --close "<note for them>"`,
		"NEEDS YOU (3)",
		// Unblockers first, in the runway's order; then items it did not rank.
		"1. #4 P1 jarvis-loop", "→ loop approve 4 --sha abc123", "held: touches CI",
		"2. #7 P2", "→ loop trust 7 --sha def456",
		"3. #3 P2 jarvis-server, 2h in needs_you", "asks: which mic? …",
		// The newest escalation wins.
		"first, by hand: plug it in", `→ loop answer 3 "use the USB mic"`,
		"BLOCKED (2)", "after #4", "no runner offers macos",
		"devbox: up", "mini: OFFLINE",
		// Only level 2 is the user's; level 1 is the orchestrator's.
		"STUCK (1)", "#8 P2 (no repo), 3h in build: flaky build", "tried: 4 runs, 2 automatic retries",
		"last error: could not push …", "→ loop show 8",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("brief lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "already followed") {
		t.Errorf("a request a feature follows is in REQUESTS:\n%s", out)
	}
	if strings.Index(out, "REQUESTS") > strings.Index(out, "NEEDS YOU") {
		t.Errorf("REQUESTS is not near the top:\n%s", out)
	}
	if strings.Contains(out, "slow review") {
		t.Errorf("a level-1 stuck item is in the brief:\n%s", out)
	}
	if strings.Contains(out, `"old"`) {
		t.Errorf("an older escalation's recommendation shown:\n%s", out)
	}
}
