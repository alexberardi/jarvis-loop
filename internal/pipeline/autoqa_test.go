package pipeline

import (
	"strings"
	"testing"
	"time"
)

func qaItem(mut func(*Item)) Item {
	it := Item{ID: 5, Title: "x", Priority: "P3", Stage: QA, MergeSHA: "abc1234", Resources: []string{}, CreatedAt: time.Unix(0, 0)}
	if mut != nil {
		mut(&it)
	}
	return it
}

func TestQAClaimEligibility(t *testing.T) {
	qa := ClaimRequest{Agent: "a", Stages: []Stage{QA}}
	for _, c := range []struct {
		name string
		it   Item
		req  ClaimRequest
		live []LiveLease
		want bool
	}{
		{"qa runner", qaItem(nil), qa, nil, true},
		{"runner without the qa stage", qaItem(nil), ClaimRequest{Agent: "a"}, nil, false},
		{"needs the emulator, offered", qaItem(func(it *Item) { it.Resources = []string{"emulator"} }), ClaimRequest{Agent: "a", Stages: []Stage{QA}, Capabilities: []string{"emulator"}}, nil, true},
		{"needs the emulator, not offered", qaItem(func(it *Item) { it.Resources = []string{"emulator"} }), qa, nil, false},
		{"attempts used", qaItem(func(it *Item) { it.QAAttempts = MaxQAAttempts; it.QAUser = QAOrchestrator }), qa, nil, false},
		{"the orchestrator's retry", qaItem(func(it *Item) { it.QAAttempts = MaxQAAttempts }), qa, nil, true},
		{"the orchestrator's retry used", qaItem(func(it *Item) { it.QAAttempts = MaxQAAttempts + 1 }), qa, nil, false},
		{"left to the user", qaItem(func(it *Item) { it.QAUser = "by_ear" }), qa, nil, false},
		{"awaiting deploy", qaItem(func(it *Item) { it.AwaitingDeploy = true }), qa, nil, false},
		{"not merged", qaItem(func(it *Item) { it.MergeSHA = "" }), qa, nil, false},
		{"already running", qaItem(nil), qa, []LiveLease{{ItemID: 5, Stage: QA, Claude: true}}, false},
		{"agent slots full", qaItem(nil), qa, []LiveLease{{ItemID: 1, Stage: Build}, {ItemID: 2, Stage: Build}, {ItemID: 3, Stage: Build}, {ItemID: 4, Stage: Build}}, false},
	} {
		_, ok := ChooseWork(DefaultControl(), []Item{c.it}, nil, c.live, nil, nil, nil, nil, c.req, nil)
		if ok != c.want {
			t.Errorf("%s: claimed %v, want %v", c.name, ok, c.want)
		}
	}
}

func TestApplyQA(t *testing.T) {
	adv := func(o Outcome, ev int, kv ...string) Advance {
		f := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			f[kv[i]] = kv[i+1]
		}
		return Advance{Outcome: o, Fields: f, Evidence: ev}
	}
	for _, c := range []struct {
		name  string
		it    Item
		a     Advance
		code  string
		stage Stage
		user  string
	}{
		{"verified", qaItem(nil), adv(QAPassed, 1, "summary", "ok"), "", Done, ""},
		{"verified, no evidence", qaItem(nil), adv(QAPassed, 0, "summary", "ok"), CodeEvidenceRequired, "", ""},
		{"verified, no summary", qaItem(nil), adv(QAPassed, 1), CodeMissingField, "", ""},
		{"reopen", qaItem(nil), adv(QAReopen, 1, "summary", "s", "failing_step", "3"), "", Done, ""},
		{"reopen, no step", qaItem(nil), adv(QAReopen, 1, "summary", "s"), CodeMissingField, "", ""},
		{"needs_user", qaItem(nil), adv(QANeedsUser, 1, "summary", "s", "category", "payment", "reason", "r"), "", QA, "payment"},
		{"needs_user, bad category", qaItem(nil), adv(QANeedsUser, 1, "summary", "s", "category", "manual", "reason", "r"), CodeInvalidField, "", ""},
		{"needs_user, no reason", qaItem(nil), adv(QANeedsUser, 1, "summary", "s", "category", "payment"), CodeMissingField, "", ""},
		{"failed, attempts left", qaItem(func(it *Item) { it.QAAttempts = 1 }), adv(Failed, 0, "error", "boom"), "", QA, ""},
		{"failed, last attempt: the orchestrator's", qaItem(func(it *Item) { it.QAAttempts = 2 }), adv(Failed, 0, "error", "boom"), "", QA, QAOrchestrator},
		{"failed after the orchestrator's retry: the user's", qaItem(func(it *Item) { it.QAAttempts = 3 }), adv(Failed, 0, "error", "boom"), "", QA, QAGaveUp},
		{"not qa", qaItem(func(it *Item) { it.Stage = Done }), adv(QAPassed, 1, "summary", "ok"), CodeWrongStage, "", ""},
		{"a build outcome", qaItem(nil), adv(PROpened, 1), CodeUnknownOutcome, "", ""},
	} {
		tr, err := ApplyQA(c.it, c.a)
		got := ""
		if e, ok := err.(*Error); ok {
			got = e.Code
		}
		if got != c.code {
			t.Errorf("%s: code %q (%v), want %q", c.name, got, err, c.code)
			continue
		}
		if c.code == "" && (tr.Item.Stage != c.stage || tr.Item.QAUser != c.user) {
			t.Errorf("%s: %s %q", c.name, tr.Item.Stage, tr.Item.QAUser)
		}
	}
	tr, _ := ApplyQA(qaItem(nil), adv(QAReopen, 1, "summary", "no sound", "failing_step", "3. wait"))
	if w, _ := tr.Data["words"].(string); !strings.Contains(w, "3. wait") || !strings.Contains(w, "no sound") {
		t.Fatalf("reopen words %q", w)
	}
	if tr, _ := ApplyQA(qaItem(func(it *Item) { it.QAAttempts = 1 }), adv(UsageLimit, 0, "error", "limit")); tr.Item.QAAttempts != 0 || !tr.UsagePause {
		t.Fatalf("usage limit %+v", tr)
	}
}

// #41: a QA that gave up or went unclaimed goes to the orchestrator first; its one retry gives one
// more run, and only what fails after it is the user's.
func TestQAOrchestratorFirst(t *testing.T) {
	gave := QARunFailed(qaItem(func(it *Item) { it.QAAttempts = MaxQAAttempts }), "emulator down")
	if gave.Item.QAUser != QAOrchestrator || gave.Data["qa_user"] != QAOrchestrator || gave.Data["gave_up"] != true {
		t.Fatalf("gave up: %+v %v", gave.Item, gave.Data)
	}
	if QAClaimable(gave.Item) {
		t.Fatal("an item waiting for the orchestrator is not claimable")
	}
	if _, err := OrchQARetry(qaItem(nil), "r"); err == nil {
		t.Fatal("retry of a qa item that does not wait for the orchestrator")
	}
	re, err := OrchQARetry(gave.Item, "the emulator is back")
	if err != nil || re.Kind != KindQARetried || !QAClaimable(re.Item) || re.Item.QAUser != "" || !QAOrchRetried(re.Item) {
		t.Fatalf("retry: %+v %v", re, err)
	}
	re.Item.QAAttempts++ // the retried run's claim
	if again := QARunFailed(re.Item, "boom"); again.Item.QAUser != QAGaveUp {
		t.Fatalf("a failure after the retry is the user's: %+v", again.Item)
	}
	if _, err := OrchQARetry(QARunFailed(re.Item, "boom").Item, "r"); err == nil {
		t.Fatal("a second retry")
	}

	un := QAUnclaimedTo(qaItem(nil), "no QA run took it in 6 h")
	if un.Item.QAUser != QAOrchestrator || un.Kind != KindQAUnclaimed || un.Data["qa_user"] != QAOrchestrator {
		t.Fatalf("unclaimed: %+v", un)
	}
	re, _ = OrchQARetry(un.Item, "r")
	if again := QAUnclaimedTo(re.Item, "again"); again.Item.QAUser != QAUnclaimed {
		t.Fatalf("unclaimed after the retry is the user's: %+v", again.Item)
	}
	if r := QAUserReason(gave.Item); !strings.Contains(r, "orchestrator") {
		t.Fatalf("reason %q", r)
	}
}

// #53: a qa item whose QA ran out (attempts, unclaimed, the orchestrator's) is claimable again
// after a reset, with its attempts back at 0; outside qa the reset is refused.
func TestQAReset(t *testing.T) {
	qa := ClaimRequest{Agent: "a", Stages: []Stage{QA}}
	for _, user := range []string{QAGaveUp, QAUnclaimed, QAOrchestrator} {
		it := qaItem(func(it *Item) {
			it.QAAttempts, it.QAUser, it.Question, it.QAWaitOn = MaxQAAttempts+1, user, "maestro missing", 38
		})
		tr, err := QAReset(it, "the emulator lane is fixed")
		if err != nil {
			t.Fatalf("%s: %v", user, err)
		}
		got := tr.Item
		if got.QAAttempts != 0 || got.QAUser != "" || got.Question != "" || got.QAWaitOn != 0 || tr.Kind != KindQAReset || tr.To != QA {
			t.Errorf("%s: reset to %+v (%s)", user, got, tr.Kind)
		}
		if tr.Data["prev_qa_user"] != user || tr.Data["prev_attempts"] != MaxQAAttempts+1 || tr.Data["reason"] != "the emulator lane is fixed" {
			t.Errorf("%s: data %v", user, tr.Data)
		}
		if _, ok := ChooseWork(DefaultControl(), []Item{got}, nil, nil, nil, nil, nil, nil, qa, nil); !ok {
			t.Errorf("%s: not claimable after the reset", user)
		}
	}
	if _, err := QAReset(qaItem(func(it *Item) { it.Stage = Done }), "r"); err == nil {
		t.Error("reset outside qa: want refused")
	}
}
