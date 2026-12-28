package slack

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
	"github.com/alexberardi/jarvis-loop/internal/store"
)

// #251: an item whose merge touches settings does not ping the user from QA until a staging-journey
// run claimed after the merge is green; that run pings them, with the buttons.
func TestJourneyHoldsTheQAPing(t *testing.T) {
	e := newBotEnv(t)
	id := e.add("voice settings")
	settings := "M web/admin/src/components/settings/Voice.tsx"
	e.runner(id, "a1", pipeline.Reproduced, map[string]string{"area": "app", "size": "S", "risk": "normal", "resources": ""})
	e.runner(id, "builder", pipeline.PROpened, map[string]string{"repo": "jarvis-server", "pr": "142", "branch": "fix/x", "head_sha": shaA}, settings)
	e.runner(id, "reviewer", pipeline.Approved, map[string]string{"summary": "ok", "head_sha": shaA})
	e.runner(id, "lander", pipeline.Merged, map[string]string{"merge_sha": shaM, "head_sha": shaA, "needs_qa": "true"}, settings)
	if c, err := e.st.Claim(e.ctx, "devbox", pipeline.ClaimRequest{Runner: "devbox", Agent: "qa", Stages: []pipeline.Stage{pipeline.QA}}); err != nil || c == nil {
		t.Fatalf("qa claim %+v %v", c, err)
	}
	if _, err := e.st.Advance(e.ctx, "devbox", id, pipeline.QANeedsUser,
		map[string]string{"summary": "it saves", "category": "real_account", "reason": "the user's own Google"}, nil); err != nil {
		t.Fatal(err)
	}
	text := func() string {
		var b strings.Builder
		for _, c := range e.calls() {
			b.WriteString(allText(c) + "\n")
		}
		return b.String()
	}
	held := text()
	if strings.Contains(held, "<@"+Approver+">") || !strings.Contains(held, "QA needs you (real account): the user's own Google.") ||
		!strings.Contains(held, "Held for the staging journey") {
		t.Fatalf("the needs-user line is not held:\n%s", held)
	}

	e.clk.Advance(time.Minute)
	if _, err := e.st.QueueRegression(e.ctx, "slack:U1", pipeline.SuiteJourney, "slack"); err != nil {
		t.Fatal(err)
	}
	c, err := e.st.Claim(e.ctx, "devbox", pipeline.ClaimRequest{Runner: "devbox", Agent: "a", Kinds: []string{pipeline.WorkRegression}})
	if err != nil || c == nil || c.Reg == nil {
		t.Fatalf("claim %+v %v", c, err)
	}
	if _, err := e.st.RegressionResult(e.ctx, "devbox", c.Reg.ID, store.RegressionReport{
		Tests: []store.RegressionReportTest{{Suite: "journey", Title: "the paired agent is running", Status: "passed"}}}); err != nil {
		t.Fatal(err)
	}
	got := text()
	if want := "<@" + Approver + "> #" + strconv.FormatInt(id, 10) + " voice settings: the staging journey passed (R1), so it needs your check: QA agent: needs you (real account): the user's own Google."; !strings.Contains(got, want) {
		t.Fatalf("no release ping %q in:\n%s", want, got)
	}
}

// The held line itself: the needs-user message without the ping, saying why.
func TestJourneyHoldLine(t *testing.T) {
	e := newBotEnv(t)
	m := Message{Text: "<@" + Approver + "> #7 x: QA needs you"}
	if got := e.b.journeyHold(e.ctx, m, pipeline.Item{ID: 999}); got.Text != m.Text {
		t.Fatalf("an unknown item's ping was changed: %q", got.Text)
	}
}

// A red journey run's report names the item it filed, or the open one an earlier run filed.
func TestJourneyFiledLine(t *testing.T) {
	if got := regressionQALine(store.Event{Data: map[string]any{"filed": float64(4)}}); got != "Filed #4 for this red staging journey." {
		t.Errorf("%q", got)
	}
	if got := regressionQALine(store.Event{Data: map[string]any{"filed": float64(4), "filed_existing": true}}); got != "Still red: #4, filed by an earlier run, is open." {
		t.Errorf("%q", got)
	}
	if got := regressionQALine(store.Event{Data: map[string]any{}}); got != "" {
		t.Errorf("%q", got)
	}
}
