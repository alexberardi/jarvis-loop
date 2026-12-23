package slack

import (
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/store"
)

func TestLoopFailedIsOneLineInLoop(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	for _, c := range []struct {
		e    store.Event
		want string
	}{
		{store.Event{Actor: "runner:devbox", Kind: store.KindLoopFailed, Data: map[string]any{"what": "deploy", "step": "deploy: flyctl deploy (twice)", "revision": sha}},
			":warning: The loopd deploy of `0123456` failed twice at step: deploy: flyctl deploy (twice)"},
		{store.Event{Actor: "runner:mini", Kind: store.KindLoopFailed, Data: map[string]any{"what": "upgrade", "step": "build", "revision": sha}},
			":warning: Runner mini could not upgrade to `0123456` (failed twice at step: build); it stays on its old build"},
	} {
		m := loopFailedMessage(c.e)
		if m.Channel != ChannelLoop || m.Text != c.want {
			t.Fatalf("%+v", m)
		}
	}
}
