package slack

import (
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
	"github.com/alexberardi/jarvis-loop/internal/store"
)

func TestAutoQALines(t *testing.T) {
	e := newBotEnv(t)
	d := store.Detail{Item: pipeline.Item{ID: 7, Title: "Repeat alarms", Stage: pipeline.QA}}
	ev := func(kind string, o pipeline.Outcome, data map[string]any) store.Event {
		return store.Event{ItemID: 7, Kind: kind, Outcome: string(o), Data: data}
	}
	for _, c := range []struct {
		name, link string
		e          store.Event
		want       string
		buttons    bool
	}{
		{"verified, no base", "", ev("advanced", pipeline.QAPassed, map[string]any{"summary": "it rang", "video": float64(3)}),
			"QA verified by agent: it rang. Done.", false},
		{"verified, with base", "https://loop.jarvisautomation.io", ev("advanced", pipeline.QAPassed, map[string]any{"summary": "it rang", "video": float64(3)}),
			"QA verified by agent: it rang — video: <https://loop.jarvisautomation.io/board/items/7/evidence/3|QA video>. Done.", false},
		{"reopen", "https://loop.jarvisautomation.io", ev("advanced", pipeline.QAReopen, map[string]any{"summary": "silent", "failing_step": "3. wait", "reopen_item": float64(9)}),
			"QA by agent failed at 3. wait: silent. Filed #9 (P2) to fix it; this one is done.", false},
		{"needs_user", "", ev("advanced", pipeline.QANeedsUser, map[string]any{"summary": "it plays", "category": "by_ear", "reason": "loudness"}),
			"<@" + Approver + "> #7 Repeat alarms: QA needs you (by ear): loudness. The agent checked: it plays. Verified or Reopen when you have looked.", true},
		{"failed", "", ev(pipeline.KindQAFailed, "", map[string]any{"error": "harness down", "gave_up": false}),
			"QA run failed (harness down); the QA agent tries once more.", false},
		{"gave up", "", ev(pipeline.KindQAFailed, "", map[string]any{"error": "harness down", "gave_up": true}),
			"<@" + Approver + "> #7 Repeat alarms: the QA agent gave up after 2 attempts (harness down). It waits for your check: Verified or Reopen.", true},
	} {
		e.b.c.LinkBase = c.link
		m, ok := e.b.autoQAMessage(c.e, d)
		if !ok || m.Text != c.want || (len(m.Blocks) > 1) != c.buttons {
			t.Errorf("%s: %v %q (blocks %d)\nwant %q", c.name, ok, m.Text, len(m.Blocks), c.want)
		}
	}
	if _, ok := e.b.autoQAMessage(ev("advanced", pipeline.Merged, nil), d); ok {
		t.Error("a merge is not a QA line")
	}
	if !strings.Contains(e.b.qaAsk(true, d.Item, "Merged", "x").Text, "the QA agent checks it") {
		t.Error("the merge line with auto QA")
	}
}
