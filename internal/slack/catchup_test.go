package slack

import (
	"strings"
	"testing"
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
	if txt := allText(cs[1]); !strings.Contains(txt, "Merged — waiting for your check") || cs[1].Body["thread_ts"] == nil {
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
