package slack

import (
	"slices"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
	"github.com/alexberardi/jarvis-loop/internal/store"
)

func TestIsQuestion(t *testing.T) {
	for _, c := range []struct {
		text string
		want bool
	}{
		{"what do you need me to do?", true},
		{"<@U0LOOP> why is this stuck? ", true},
		{"what's next?", true},
		{"yes", false},
		{"use the v2 API", false},
		{"use postgres. why? because the rest of the stack already runs it", false},
		{strings.Repeat("a", 120) + "?", false},
	} {
		if got := IsQuestion(c.text); got != c.want {
			t.Errorf("IsQuestion(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}

// toBuild takes the item through triage: it waits in build.
func (e *botEnv) toBuild(id int64) {
	e.t.Helper()
	e.runner(id, "a1", pipeline.Reproduced, map[string]string{"area": "auth", "size": "S", "risk": "normal", "resources": ""})
}

func (e *botEnv) orchMessages() []store.Event {
	e.t.Helper()
	evs, err := e.st.OrchMessages(e.ctx, 0, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	return evs
}

// #22: the approver's reply in a build thread, which no stage step takes, is a message to the
// orchestrator about the item (its turn queued, 👀 on the reply); someone else's stays ignored.
func TestThreadReplyInBuildAsksTheOrchestrator(t *testing.T) {
	e := newBotEnv(t)
	id := e.add("Mac app")
	e.toBuild(id)
	e.calls()
	ts := e.thread(id)

	e.reply("U0SOMEONE", ts, "is this close?")
	if evs := e.orchMessages(); len(evs) != 0 {
		t.Fatalf("someone else's reply became %+v", evs)
	}
	e.reply(Approver, ts, "what do you need me to do?")
	evs := e.orchMessages()
	if len(evs) != 1 {
		t.Fatalf("orchestrator messages %+v, want 1", evs)
	}
	d := evs[0].Data
	// The trigger it queues (TriggerMessage with the item and thread) is store.OrchMessage's, tested there.
	if d["thread_ts"] != ts || d["approver"] != true || d["text"] != "what do you need me to do?" || d["item_id"] != float64(id) {
		t.Fatalf("message data %+v", d)
	}
	cs := e.calls()
	if r := only(t, cs, "reactions.add"); len(r) != 1 || r[0].Body["name"] != reactionSeen {
		t.Fatalf("calls %+v", cs)
	}
	if e.item(id).Item.Stage != pipeline.Build {
		t.Fatalf("stage %s, want build", e.item(id).Item.Stage)
	}
}

// In needs_you a short question goes to the orchestrator instead of being the answer; an answer is
// still recorded.
func TestNeedsYouQuestionAsksTheOrchestrator(t *testing.T) {
	e := newBotEnv(t)
	id := e.add("Mac app")
	e.toNeedsYou(id, "v1 or v2?")
	e.calls()
	ts := e.thread(id)

	e.reply(Approver, ts, "what do you need me to do?")
	if k := e.kinds(id); slices.Contains(k, "answered") || len(e.orchMessages()) != 1 {
		t.Fatalf("kinds %v, messages %d", k, len(e.orchMessages()))
	}
	if e.item(id).Item.Stage != pipeline.NeedsYou {
		t.Fatalf("stage %s", e.item(id).Item.Stage)
	}
	e.reply(Approver, ts, "use the v2 API")
	if k := e.kinds(id); !slices.Contains(k, "answered") || len(e.orchMessages()) != 1 {
		t.Fatalf("kinds %v, messages %d", k, len(e.orchMessages()))
	}
}

// With the @orchestrator app off, the loop bot posts the orchestrator's reply in its thread.
func TestLoopBotPostsOrchestratorReply(t *testing.T) {
	e := newBotEnv(t)
	if _, err := e.st.OrchReply(e.ctx, "orchestrator", ChannelLoop, "1.1", "Add `alexberardi/jarvis-loop` to mini's `repos` <!channel>", ""); err != nil {
		t.Fatal(err)
	}
	posts := only(t, e.calls(), "chat.postMessage")
	if len(posts) != 1 || posts[0].Body["channel"] != ChannelLoop || posts[0].Body["thread_ts"] != "1.1" ||
		!strings.Contains(allText(posts[0]), "mini's `repos`") || strings.Contains(allText(posts[0]), "<!channel>") {
		t.Fatalf("posts %+v", posts)
	}
}

// With the app on, it posts the reply; the loop bot does not post it again.
func TestLoopBotLeavesOrchestratorReplyToTheApp(t *testing.T) {
	e := newOrchEnv(t)
	if _, err := e.st.OrchReply(e.ctx, orchActor, ChannelLoop, "1.1", "nothing is stuck", ""); err != nil {
		t.Fatal(err)
	}
	loop, orch := e.orchCalls()
	if p := only(t, loop, "chat.postMessage"); len(p) != 0 {
		t.Fatalf("loop bot posted %+v", p)
	}
	if p := only(t, orch, "chat.postMessage"); len(p) != 1 {
		t.Fatalf("app posted %+v", p)
	}
}
