package slack

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/alexberardi/jarvis-loop/internal/store"
)

// A reply in an item's #loop thread that its stage does not take (#22) goes to the orchestrator
// as a message: its turn answers it in the thread with what the user can do, and the loop bot
// posts that answer when the @orchestrator app is off.

// maxQuestionRunes bounds IsQuestion: a long reply ending in "?" is more likely an answer that
// asks something back than a plain question.
const maxQuestionRunes = 120

// IsQuestion decides whether a reply in a needs_you thread is the user asking something ("what do
// you need me to do?") rather than answering: after mentions, it ends with "?" and has at most
// 120 characters. Such a reply goes to the orchestrator instead of being recorded as the answer.
func IsQuestion(text string) bool {
	t := strings.TrimSpace(stripMentions(text))
	return strings.HasSuffix(t, "?") && utf8.RuneCountInString(t) <= maxQuestionRunes
}

// askOrchestrator records the approver's thread reply as a message to the orchestrator about the
// item, which queues its turn; the 👀 says it was heard.
func (b *Bot) askOrchestrator(ctx context.Context, m slackEvent, id int64, text string) {
	_, fresh, err := b.c.Store.OrchMessage(ctx, store.OrchestratorMessage{Channel: m.Channel, TS: m.TS, ThreadTS: m.ThreadTS,
		User: m.User, Text: text, ItemID: id, Approver: true})
	if err != nil {
		b.threadReply(ctx, m.ThreadTS, "Could not pass that to the orchestrator: "+Escape(errMessage(err)))
		return
	}
	if fresh {
		b.try(ctx, "orchestrator asked", func() error { return b.c.API.ReactionsAdd(ctx, m.Channel, m.TS, reactionSeen) })
	}
}

// orchReply posts the orchestrator's answer in its thread, unless the @orchestrator app is on (it
// posts its own).
func (b *Bot) orchReply(ctx context.Context, e store.Event) {
	if b.c.Orchestrator != nil {
		return
	}
	text := Escape(Clip(str(e.Data, "text"), MaxChars-100, ""))
	b.post(ctx, "orchestrator reply", Message{Channel: str(e.Data, "channel"), ThreadTS: str(e.Data, "thread_ts"),
		Text: text, Blocks: []map[string]any{section(text)}})
}
