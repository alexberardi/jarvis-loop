package slack

import (
	"strings"
	"testing"
)

func TestNewRequestIsALineInLoop(t *testing.T) {
	e, _, _ := heldSetup(t)
	e.calls()
	if _, err := e.st.AddRequest(e.ctx, "collaborator:sam", "sam@example.com", "turn the porch light on at <sunset>"); err != nil {
		t.Fatal(err)
	}
	cs := only(t, e.calls(), "chat.postMessage")
	if len(cs) != 1 || cs[0].Body["channel"] != ChannelLoop || cs[0].Body["thread_ts"] != nil {
		t.Fatalf("%d posts: %+v", len(cs), cs)
	}
	txt := allText(cs[0])
	if !strings.Contains(txt, "New request from sam: turn the porch light on at &lt;sunset&gt;") || strings.Contains(txt, "example.com") {
		t.Fatalf("post: %s", txt)
	}
}
