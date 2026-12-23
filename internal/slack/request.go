package slack

import (
	"fmt"

	"github.com/alexberardi/jarvis-loop/internal/store"
)

// requestMessage is the #loop line for a request filed on the site (store.KindRequest): the
// filer's display name and the text's start; settling it is the user's, in the window.
func requestMessage(e store.Event) Message {
	text := fmt.Sprintf(":inbox_tray: New request from %s: %s (`loop requests`)",
		Escape(Clip(str(e.Data, "name"), 80, "")), Escape(Clip(str(e.Data, "text"), 110, "")))
	return Message{Channel: ChannelLoop, Text: text, Blocks: []map[string]any{section(text)}}
}
