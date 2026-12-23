package slack

import (
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// An item that reached qa while Slack was off gets its thread and its QA message when the bot
// starts; one that already has a thread is left alone, and a second start posts nothing.
func TestCatchUpPostsWaitingItems(t *testing.T) {
	e := newBotEnv(t)
	seen := e.add("already threaded")
	e.toQA(seen)
	e.calls() // the attached bot threads it
	unseen := e.add("reached qa while Slack was off")
	e.toQA(unseen) // queued on the first bot, which never drains again
	b := e.newBot()
	b.CatchUp(e.ctx)
	cs := only(t, e.f.take(), "chat.postMessage")
	if len(cs) != 2 {
		t.Fatalf("posts %d, want the parent and the QA message", len(cs))
	}
	if txt := allText(cs[0]); !strings.Contains(txt, "reached qa while Slack was off") {
		t.Fatalf("parent: %s", txt)
	}
	if txt := allText(cs[1]); !strings.Contains(txt, "Merged — waiting for the QA agent") || cs[1].Body["thread_ts"] == nil {
		t.Fatalf("qa message: %s", txt)
	}
	if _, ts, _ := e.st.SlackThread(e.ctx, unseen); ts == "" {
		t.Fatal("thread not recorded")
	}
	b.CatchUp(e.ctx)
	if cs := only(t, e.f.take(), "chat.postMessage"); len(cs) != 0 {
		t.Fatalf("second catch-up posted %d", len(cs))
	}
}

// A loop change that was deployed while Slack was off gets the deployed ask with its buttons,
// not the "once it's deployed" note of the merge.
func TestCatchUpDeployedQA(t *testing.T) {
	e := newBotEnv(t)
	id := e.add("loop change")
	e.runner(id, "a1", pipeline.Reproduced, map[string]string{"area": "loop", "size": "S", "risk": "normal", "resources": ""})
	e.runner(id, "builder", pipeline.PROpened, map[string]string{"repo": "jarvis-server", "pr": "142", "branch": "fix/x", "head_sha": shaA},
		"M internal/x.go")
	e.runner(id, "reviewer", pipeline.Approved, map[string]string{"summary": "tests cover it", "head_sha": shaA})
	e.runner(id, "lander", pipeline.Merged, map[string]string{"merge_sha": shaM, "head_sha": shaA, "qa_after_deploy": "true"}, "M internal/x.go")
	if _, err := e.st.Deployed(e.ctx, "r1", id, map[string]any{"revision": "abcdef0123456789abcdef0123456789abcdef01"}); err != nil {
		t.Fatal(err)
	}
	b := e.newBot()
	b.CatchUp(e.ctx)
	cs := only(t, e.f.take(), "chat.postMessage")
	if len(cs) != 2 {
		t.Fatalf("posts %d, want the parent and the deployed ask", len(cs))
	}
	if txt := allText(cs[1]); !strings.Contains(txt, "Deployed — waiting for the QA agent") {
		t.Fatalf("ask: %s", txt)
	}
	if ids := actionIDs(cs[1]); len(ids) != 2 || ids[0] != "qa_verified" {
		t.Fatalf("buttons %v", ids)
	}
}
