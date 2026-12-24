package slack

import (
	"fmt"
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
		{"unclaimed: the orchestrator's", "", ev(pipeline.KindQAUnclaimed, "", map[string]any{"error": "no QA run took it in 6 h", "qa_user": pipeline.QAOrchestrator}),
			"QA process issue: no QA run took it in 6 h. The orchestrator looks at it before you.", false},
		{"unclaimed after the retry: the user's", "", ev(pipeline.KindQAUnclaimed, "", map[string]any{"error": "no QA run took it in 6 h", "qa_user": pipeline.QAUnclaimed}),
			"<@" + Approver + "> #7 Repeat alarms: no QA run took it in 6 h, again after the orchestrator's retry, so it needs your check: Verified or Reopen.", true},
		{"gave up: the orchestrator's", "", ev(pipeline.KindQAFailed, "", map[string]any{"error": "harness down", "gave_up": true, "qa_user": pipeline.QAOrchestrator}),
			"The QA agent gave up after 2 attempts (harness down). The orchestrator looks at it before you: one more QA run, or it asks you, saying why.", false},
		{"gave up after the retry: the user's", "", ev(pipeline.KindQAFailed, "", map[string]any{"error": "harness down", "gave_up": true, "qa_user": pipeline.QAGaveUp}),
			"<@" + Approver + "> #7 Repeat alarms: the QA agent gave up again after the orchestrator's retry (harness down), so it needs your check: Verified or Reopen.", true},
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

// TestAutoQAServable: the merge line drops the ping only when a qa runner can take the item.
func TestAutoQAServable(t *testing.T) {
	e := newBotEnv(t)
	claim := func(name string, caps, repos []string, stages []pipeline.Stage) {
		if _, err := e.st.Claim(e.ctx, name, pipeline.ClaimRequest{Runner: name, Agent: "a", Capabilities: caps, Repos: repos, RunnerStages: stages, Stages: stages}); err != nil {
			t.Fatal(err)
		}
	}
	it := func(repo string, needs ...string) pipeline.Item {
		return pipeline.Item{ID: 7, Stage: pipeline.QA, Repo: repo, MergeSHA: "abc", Resources: needs}
	}
	if e.b.autoQA(e.ctx, it("alexberardi/jarvis-server")) {
		t.Error("no runner seen: auto")
	}
	claim("builder", []string{"emulator"}, nil, []pipeline.Stage{pipeline.Build})
	if e.b.autoQA(e.ctx, it("alexberardi/jarvis-server")) {
		t.Error("only a build runner: auto")
	}
	claim("devbox", nil, []string{"alexberardi/jarvis-server"}, []pipeline.Stage{pipeline.QA})
	for _, c := range []struct {
		name string
		it   pipeline.Item
		want bool
	}{
		{"served", it("alexberardi/jarvis-server"), true},
		{"emulator item, qa runner has none", it("alexberardi/jarvis-server", "emulator"), false},
		{"repo the qa runner lacks", it("alexberardi/jarvis-node-mobile"), false},
		{"user owns it", pipeline.Item{ID: 7, Stage: pipeline.QA, Repo: "alexberardi/jarvis-server", MergeSHA: "abc", QAUser: "attempts"}, false},
	} {
		if got := e.b.autoQA(e.ctx, c.it); got != c.want {
			t.Errorf("%s: autoQA %v, want %v", c.name, got, c.want)
		}
	}
}

// A merge or deploy line that a QA agent will check carries no Verified/Reopen buttons (user,
// 2026-12-23): there is nothing for the user to do. Without a QA runner the hand check stays.
func TestQAAskButtonsOnlyWithoutAutoQA(t *testing.T) {
	e := newBotEnv(t)
	it := pipeline.Item{ID: 7, Title: "Repeat alarms", Stage: pipeline.QA}
	if m := e.b.qaAsk(true, it, "Merged", "pr merged"); len(m.Blocks) != 1 || strings.Contains(m.Text+allBlocks(m), "Verified") {
		t.Fatalf("auto QA line offers the hand check: %+v", m)
	}
	if m := e.b.qaAsk(false, it, "Merged", "pr merged"); len(m.Blocks) != 2 || m.Blocks[1]["block_id"] != "qa" {
		t.Fatalf("hand-check line lacks its buttons: %+v", m)
	}
}

func allBlocks(m Message) string { return fmt.Sprint(m.Blocks) }
