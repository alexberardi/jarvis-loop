package slack

import (
	"context"
	"fmt"
	"strings"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
	"github.com/alexberardi/jarvis-loop/internal/store"
)

// The staging-journey suite (#251, docs/decisions/2026-12-28-staging-journey-suite.md): the
// user's qa ping of an item the journey covers waits for a green journey run; the run that turns
// green pings them then; and the first run without google-journey.env asks once for consent.

// journeyHold is m, a qa ping to the user, without the ping while item it waits for a green
// staging-journey run (store.JourneyHeld). A message that pings no one, or an error, passes as is.
func (b *Bot) journeyHold(ctx context.Context, m Message, it pipeline.Item) Message {
	mention := "<@" + Approver + "> "
	if !strings.HasPrefix(m.Text, mention) {
		return m
	}
	if held, err := b.c.Store.JourneyHeld(ctx, it.ID); err != nil || !held {
		return m
	}
	text := strings.TrimPrefix(m.Text, mention) +
		"\nHeld for the staging journey: it touches setup, add-ons, sign-ins or settings, so you are pinged once a staging-journey run after its merge is green."
	return b.withQAButtons(text, it.ID)
}

// journeyClearedMessage is the held ping, once a green staging-journey run let it through.
func (b *Bot) journeyClearedMessage(e store.Event, d store.Detail) Message {
	it := d.Item
	text := fmt.Sprintf("<@%s> %s: the staging journey passed (R%d), so it needs your check: %s. Verified or Reopen when you have looked.",
		Approver, ref(it.ID, it.Title), idOf(e.Data["regression"]), b.field(str(e.Data, "reason"), 500, it.ID))
	return b.withQAButtons(text, it.ID)
}

// journeyConsentMessage asks the user, once, to give the journey its Google sign-in by hand.
func journeyConsentMessage() Message {
	text := fmt.Sprintf("<@%s> The staging-journey suite runs, but its real-Google steps are skipped: the regression runner has no google-journey.env. "+
		"Once, by hand on that runner: `loop google-consent --client FILE`, and sign in as jarvisautomationtest@gmail.com in the browser it opens. "+
		"FILE is the JSON of a *Desktop app* OAuth client, from a Google Cloud project with the Calendar and Gmail APIs on and its consent screen published. "+
		"No password goes anywhere: it stores only the refresh token, in ~/.config/jarvis-loop/google-journey.env (mode 0600). I will not ask again.", Approver)
	return Message{Channel: ChannelLoop, Text: text, Blocks: []map[string]any{section(text)}}
}
