package slack

import (
	"fmt"
	"strings"

	"github.com/alexberardi/jarvis-loop/internal/store"
)

// loopFailedMessage is the one #loop line for a deploy of loopd, or a runner's upgrade, that failed
// twice (store.KindLoopFailed): what failed, at which step, and the revision.
func loopFailedMessage(e store.Event) Message {
	step := Escape(Clip(str(e.Data, "step"), 100, ""))
	rev := Escape(short(str(e.Data, "revision")))
	var text string
	if str(e.Data, "what") == "deploy" {
		text = fmt.Sprintf(":warning: The loopd deploy of `%s` failed twice at step: %s", rev, step)
	} else {
		runner := Escape(strings.TrimPrefix(e.Actor, "runner:"))
		text = fmt.Sprintf(":warning: Runner %s could not upgrade to `%s` (failed twice at step: %s); it stays on its old build", runner, rev, step)
	}
	return Message{Channel: ChannelLoop, Text: text, Blocks: []map[string]any{section(text)}}
}
