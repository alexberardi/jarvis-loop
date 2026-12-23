package slack

import (
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
	"github.com/alexberardi/jarvis-loop/internal/store"
)

func TestGoalAwaitingIsALineInLoop(t *testing.T) {
	e, _, _ := heldSetup(t)
	e.calls()
	// A goal the user starts by hand is drafting: no line. (Agents' drafts reach awaiting through a
	// plan turn; the sandbox scenario 105 plays that end to end.)
	if _, err := e.st.AddScenario(e.ctx, "user:alex", "alarms", pipeline.Scenario{Title: "t", Actors: "a", Steps: "s", Expect: "e", Surface: "web"}); err != nil {
		t.Fatal(err)
	}
	if cs := only(t, e.calls(), "chat.postMessage"); len(cs) != 0 {
		t.Fatalf("posted %+v", cs)
	}
	m := goalMessage(store.Event{Kind: store.KindGoalAwaiting, Data: map[string]any{"feature": "pantry-list", "scenarios": float64(3)}})
	if m.Channel != ChannelLoop || m.Text != ":dart: Goal pantry-list has 3 scenarios to approve: `loop goal pantry-list`" {
		t.Fatalf("%+v", m)
	}
}
