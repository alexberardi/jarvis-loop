package slack

import (
	"fmt"

	"github.com/alexberardi/jarvis-loop/internal/store"
)

// goalMessage is the #loop line for a goal reaching awaiting_approval (store.KindGoalAwaiting):
// approving it is the user's, in the window.
func goalMessage(e store.Event) Message {
	f := Escape(Clip(str(e.Data, "feature"), 60, ""))
	n, _ := e.Data["scenarios"].(int)
	if x, ok := e.Data["scenarios"].(float64); ok {
		n = int(x)
	}
	text := fmt.Sprintf(":dart: Goal %s has %d scenarios to approve: `loop goal %s`", f, n, f)
	return Message{Channel: ChannelLoop, Text: text, Blocks: []map[string]any{section(text)}}
}
