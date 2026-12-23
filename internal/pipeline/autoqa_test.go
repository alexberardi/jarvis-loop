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
		{"attempts used", qaItem(func(it *Item) { it.QAAttempts = MaxQAAttempts }), qa, nil, false},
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
		{"failed, last attempt", qaItem(func(it *Item) { it.QAAttempts = 2 }), adv(Failed, 0, "error", "boom"), "", QA, QAGaveUp},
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
