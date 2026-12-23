package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// A message to the orchestrator is kept (so acting for the user can name it) and becomes one
// orchestrator.message event, the trigger for its turn; the same message twice is one event.
func TestOrchMessageRecordsOnce(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	m := OrchestratorMessage{Channel: "D1", TS: "1.1", User: "U0APPROVER", Text: "drop #61", Approver: true, ItemID: 7}
	e, fresh, err := s.OrchMessage(ctx, m)
	if err != nil || !fresh {
		t.Fatalf("first: %v %v", fresh, err)
	}
	if e.Kind != KindOrchMessage || e.ItemID != 0 || e.Data["channel"] != "D1" || e.Data["ts"] != "1.1" || e.Data["text"] != "drop #61" ||
		e.Data["user"] != "U0APPROVER" || e.Data["approver"] != true || e.Data["item_id"] != float64(7) {
		t.Fatalf("event %+v", e)
	}
	if _, fresh, err := s.OrchMessage(ctx, m); err != nil || fresh {
		t.Fatalf("again: %v %v", fresh, err)
	}
	// It starts an orchestrate turn (piece 3's message trigger), once for Slack's retries too.
	q := queued(t, s)
	if q == nil || len(q.Triggers) != 1 || q.Triggers[0].Reason != pipeline.TriggerMessage ||
		q.Triggers[0].ItemID != 7 || q.Triggers[0].Text != "drop #61" {
		t.Fatalf("queued turn: %+v", q)
	}
	// It carries where the message came from, so the turn's reply lands in its thread.
	if tr := q.Triggers[0]; tr.Channel != "D1" || tr.TS != "1.1" || tr.ThreadTS != "" || !tr.Approver || tr.ReplyThread() != "1.1" {
		t.Fatalf("trigger's origin: %+v", tr)
	}
	if _, err := s.UseApproverMessage(ctx, "D1", "1.1", "U0APPROVER", "drop", "61", orch); err != nil {
		t.Fatalf("the recorded message acts for the user: %v", err)
	}
	if _, _, err := s.OrchMessage(ctx, OrchestratorMessage{Channel: "D1", TS: "1.2", ThreadTS: "1.0", User: "U0OTHER", Text: "drop #61"}); err != nil {
		t.Fatal(err)
	}
	if q := queued(t, s); len(q.Triggers) != 2 || q.Triggers[1].ItemID != 0 || q.Triggers[1].Approver || q.Triggers[1].ReplyThread() != "1.0" {
		t.Fatalf("a second message joins the turn: %+v", q.Triggers)
	}
	all, err := s.OrchMessages(ctx, 0, 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("messages: %d %v", len(all), err)
	}
	if all[1].Data["approver"] != false {
		t.Fatalf("someone else's: %+v", all[1])
	}
	since, err := s.OrchMessages(ctx, all[0].ID, 0)
	if err != nil || len(since) != 1 || since[0].ID != all[1].ID {
		t.Fatalf("since: %+v %v", since, err)
	}
	if one, _ := s.OrchMessages(ctx, 0, 1); len(one) != 1 || one[0].ID != all[0].ID {
		t.Fatalf("limit: %+v", one)
	}
}

func TestOrchReply(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, err := s.OrchReply(ctx, orch, "D1", "1.1", " ", ""); code(err) != pipeline.CodeMissingField {
		t.Fatalf("no text: %v", err)
	}
	if _, err := s.OrchReply(ctx, orch, "", "1.1", "hi", ""); code(err) != pipeline.CodeMissingField {
		t.Fatalf("no channel: %v", err)
	}
	e, err := s.OrchReply(ctx, orch, "D1", "1.1", " #35 waits on #34. ", " you asked ")
	if err != nil {
		t.Fatal(err)
	}
	if e.Kind != KindOrchReply || e.Actor != orch || e.Data["channel"] != "D1" || e.Data["thread_ts"] != "1.1" || e.Data["text"] != "#35 waits on #34." || e.Data["reason"] != "you asked" {
		t.Fatalf("event %+v", e)
	}
}

// The orchestrator never approves: asked to, it has the approval message posted again, for an item
// held for approval only.
func TestOrchAskApproval(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	it := add(t, s, "x", "")
	if _, err := s.OrchAskApproval(ctx, orch, it.ID, "the user said approve #1"); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("not held: %v", err)
	}
	if e := newest(t, s, it.ID); e.Kind != "refused" || e.Data["action"] != "approval" {
		t.Fatalf("refusal: %+v", e)
	}
	if _, err := s.w.Exec(`UPDATE items SET stage = ?, head_sha = 'abc123' WHERE id = ?`, string(pipeline.Held), it.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OrchAskApproval(ctx, orch, it.ID, ""); code(err) != pipeline.CodeMissingField {
		t.Fatalf("no reason: %v", err)
	}
	e, err := s.OrchAskApproval(ctx, orch, it.ID, "the user said approve #1")
	if err != nil {
		t.Fatal(err)
	}
	if e.Kind != KindOrchApprovalAsked || e.ItemID != it.ID || e.Data["head_sha"] != "abc123" || e.Data["reason"] != "the user said approve #1" {
		t.Fatalf("event %+v", e)
	}
	if d, _ := s.GetItem(ctx, it.ID); d.Item.Stage != pipeline.Held {
		t.Fatalf("stage %s", d.Item.Stage)
	}
}

// Accept records the escalation's recommendation as the user's answer, marked as accepted; never
// for an escalation the item has moved past.
func TestAcceptRecommendation(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	const you = "slack:U0APPROVER"
	it := add(t, s, "x", "")
	stuck(t, s, it.ID, pipeline.Question)
	esc, err := s.OrchEscalate(ctx, orch, it.ID, "no emulator", "open the PR without the PNGs", "a product call")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptRecommendation(ctx, you, 9999); code(err) != pipeline.CodeInvalidField {
		t.Fatalf("no such escalation: %v", err)
	}
	got, err := s.AcceptRecommendation(ctx, you, esc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Stage != pipeline.Triage {
		t.Fatalf("stage %s", got.Stage)
	}
	e := newest(t, s, it.ID)
	if e.Kind != "answered" || e.Actor != you || e.Data["answer"] != "open the PR without the PNGs" || e.Data["accepted"] != float64(esc.ID) {
		t.Fatalf("event %+v", e)
	}
	// Pressed again: the item is no longer waiting on it.
	if _, err := s.AcceptRecommendation(ctx, you, esc.ID); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("twice: %v", err)
	}
	// The item asks something new: the old recommendation does not answer it.
	stuck(t, s, it.ID, pipeline.Question)
	if _, err := s.AcceptRecommendation(ctx, you, esc.ID); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("stale: %v", err)
	}
	// An escalation with no recommendation, or about no item, has nothing to accept.
	clkless, err := s.OrchNote(ctx, orch, "n", "r")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptRecommendation(ctx, you, clkless.ID); code(err) != pipeline.CodeInvalidField {
		t.Fatalf("not an escalation: %v", err)
	}
}

// An escalation whose recommendation needs a hand step first (data.step) holds on Accept: the
// first press records a pending accept and the item stays in needs_you; an accept without that
// press is refused (the API cannot bypass the hold); the second press records the answer and
// re-queues the item once.
func TestAcceptStep(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	const you = "slack:U0APPROVER"
	it := add(t, s, "x", "")
	stuck(t, s, it.ID, pipeline.Question)
	esc, err := s.OrchEscalateNight(ctx, orch, it.ID, "the runner log needs a look", "grep the runner log, then retry it",
		"the log is on your box", "", "", "grep the runner log for item 7")
	if err != nil {
		t.Fatal(err)
	}
	if esc.Data["step"] != "grep the runner log for item 7" {
		t.Fatalf("escalation %+v", esc.Data)
	}
	// The answer before the step is done is refused, from the API too.
	if _, err := s.AcceptRecommendation(ctx, you, esc.ID); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("accept without the pending press: %v", err)
	}
	// First press: a pending accept; the item stays in needs_you, its question standing.
	p, err := s.AcceptPending(ctx, you, esc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != KindOrchAcceptPending || p.ItemID != it.ID || p.Data["escalation"] != float64(esc.ID) ||
		p.Data["step"] != "grep the runner log for item 7" {
		t.Fatalf("pending %+v", p)
	}
	if d, _ := s.GetItem(ctx, it.ID); d.Item.Stage != pipeline.NeedsYou {
		t.Fatalf("the first press moved the item: %s", d.Item.Stage)
	}
	if _, err := s.AcceptPending(ctx, you, esc.ID); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("pending twice: %v", err)
	}
	// Second press: the recommendation is the answer, the item re-queues once.
	got, err := s.AcceptRecommendation(ctx, you, esc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Stage != pipeline.Triage {
		t.Fatalf("stage %s", got.Stage)
	}
	if e := newest(t, s, it.ID); e.Kind != "answered" || e.Data["accepted"] != float64(esc.ID) ||
		e.Data["answer"] != "grep the runner log, then retry it" {
		t.Fatalf("event %+v", e)
	}

	// A pending press on an escalation without a step has nothing to wait for.
	stuck(t, s, it.ID, pipeline.Question)
	clk.Advance(pipeline.OrchEscalateEvery)
	plain, err := s.OrchEscalate(ctx, orch, it.ID, "q", "do it", "r")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptPending(ctx, you, plain.ID); code(err) != pipeline.CodeInvalidField {
		t.Fatalf("pending without a step: %v", err)
	}

	// A new question since the escalation refuses both presses, pending or not.
	clk.Advance(pipeline.OrchEscalateEvery)
	step2, err := s.OrchEscalateNight(ctx, orch, it.ID, "q2", "file the follow-up, then retry", "r", "", "", "file the follow-up")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptPending(ctx, you, step2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Answer(ctx, you, it.ID, "never mind"); err != nil {
		t.Fatal(err)
	}
	stuck(t, s, it.ID, pipeline.Question)
	if _, err := s.AcceptRecommendation(ctx, you, step2.ID); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("done after a newer question: %v", err)
	}
	if _, err := s.AcceptPending(ctx, you, step2.ID); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("pending after a newer question: %v", err)
	}
	// A step needs a recommendation to hold for.
	clk.Advance(pipeline.OrchEscalateEvery)
	if _, err := s.OrchEscalateNight(ctx, orch, it.ID, "q3", "", "r", "", "", "edit runner.json"); code(err) != pipeline.CodeMissingField {
		t.Fatalf("step without a recommendation: %v", err)
	}
}

// Asked to OK trusted files, it has the item's trust message posted again, for an item waiting on
// that OK only: a plain question is refused, and nothing is trusted.
func TestOrchAskTrust(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	it, err := s.AddItem(ctx, user, NewItem{Title: "trusted"})
	if err != nil {
		t.Fatal(err)
	}
	it.Stage, it.ReturnStage, it.Question = pipeline.NeedsYou, pipeline.Build, "verify refused"
	if err := s.tx(ctx, func(tx *sql.Tx) error { return saveItem(tx, it) }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OrchAskApproval(ctx, orch, it.ID, "the user said OK the trusted files"); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("a plain question: %v", err)
	}
	sha := "0123456789abcdef0123456789abcdef01234567"
	it.Trust = &pipeline.Trust{HeadSHA: sha, Paths: []string{"tools/pipeline", "scripts/check"}, Diffstat: "tools/pipeline | 2 +-"}
	if err := s.tx(ctx, func(tx *sql.Tx) error { return saveItem(tx, it) }); err != nil {
		t.Fatal(err)
	}
	e, err := s.OrchAskApproval(ctx, orch, it.ID, "the user said OK the trusted files")
	if err != nil {
		t.Fatal(err)
	}
	if e.Kind != KindOrchApprovalAsked || e.Data["trust"] != true || e.Data[pipeline.FieldTrustSHA] != sha ||
		e.Data[pipeline.FieldTrustPaths] != "tools/pipeline,scripts/check" || e.Data[pipeline.FieldTrustDiffstat] != "tools/pipeline | 2 +-" {
		t.Fatalf("event %+v", e)
	}
	esc, err := s.OrchEscalate(ctx, orch, it.ID, "verify refused tools/pipeline", "OK it", "the item asks for it")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptRecommendation(ctx, user, esc.ID); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("Accept as the OK: %v", err)
	}
	if d, _ := s.GetItem(ctx, it.ID); d.Item.Stage != pipeline.NeedsYou || d.Item.Trust.By != "" {
		t.Fatalf("trusted: %+v", d.Item)
	}
	if _, err := s.Trust(ctx, user, it.ID, sha); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OrchAskApproval(ctx, orch, it.ID, "again"); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("after the OK: %v", err)
	}
}

// A message turn sees the conversation so far: a thread's messages and the orchestrator's replies
// in it, oldest first, and nothing from other threads; a DM message outside a thread, the DM's
// last OrchConvDM entries of the last 24 hours.
func TestOrchConversation(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	msg := func(ch, ts, thread, text string) {
		t.Helper()
		if _, _, err := s.OrchMessage(ctx, OrchestratorMessage{Channel: ch, TS: ts, ThreadTS: thread, User: "U0APPROVER", Text: text, Approver: true}); err != nil {
			t.Fatal(err)
		}
	}
	reply := func(ch, thread, text string) {
		t.Helper()
		if _, err := s.OrchReply(ctx, "orchestrator:loop", ch, thread, text, "r"); err != nil {
			t.Fatal(err)
		}
	}
	msg("D1", "1.0", "", "an old one")
	clk.Advance(25 * time.Hour)
	msg("D1", "2.0", "", "what's the issue with #28?")
	reply("D1", "2.0", "#28 fails verify; I recommend `loop rebuild 28`.")
	msg("D1", "3.0", "", "something else")
	reply("D1", "3.0", "other thread")
	msg("D1", "2.1", "2.0", "okay, are you going to do that?")
	msg("C9", "2.2", "2.0", "same ts, another channel")

	texts := func(c []OrchConvLine) string {
		var out []string
		for _, l := range c {
			out = append(out, l.From+": "+l.Text)
		}
		return strings.Join(out, " | ")
	}
	c, err := s.OrchConversation(ctx, "D1", "2.0")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := texts(c), "you: what's the issue with #28? | orchestrator: #28 fails verify; I recommend `loop rebuild 28`. | you: okay, are you going to do that?"; got != want {
		t.Fatalf("thread:\n got %s\nwant %s", got, want)
	}
	if c, err = s.OrchConversation(ctx, "D1", ""); err != nil {
		t.Fatal(err)
	}
	if len(c) != 5 || c[0].Text != "what's the issue with #28?" {
		t.Fatalf("DM, 24 h: %s", texts(c))
	}
	for i := range OrchConvDM + 5 {
		msg("D1", fmt.Sprintf("4.%d", i), "", "more")
	}
	if c, _ = s.OrchConversation(ctx, "D1", ""); len(c) != OrchConvDM {
		t.Fatalf("DM capped: %d lines", len(c))
	}
}

// The snapshot of a message turn carries each trigger's conversation: the thread for a reply in a
// thread, the DM's recent history for a DM message outside one.
func TestOrchSnapshotConversations(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, _, err := s.OrchMessage(ctx, OrchestratorMessage{Channel: "D1", TS: "2.0", User: "U0APPROVER", Text: "what's wrong with #1?", Approver: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OrchReply(ctx, "orchestrator:loop", "D1", "2.0", "#1 is stale: I recommend dropping it.", "r"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.OrchMessage(ctx, OrchestratorMessage{Channel: "D1", TS: "2.1", ThreadTS: "2.0", User: "U0APPROVER", Text: "yes do that", Approver: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.OrchMessage(ctx, OrchestratorMessage{Channel: "D1", TS: "3.0", User: "U0APPROVER", Text: "and the rest?", Approver: true}); err != nil {
		t.Fatal(err)
	}
	claimKinds(t, s, "o", pipeline.WorkOrchestrate)
	snap, err := s.OrchSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Conversations) != 2 {
		t.Fatalf("conversations: %+v", snap.Conversations)
	}
	dm, th := snap.Conversations[0], snap.Conversations[1] // in trigger order: 2.0 (outside a thread) first
	if th.Channel != "D1" || th.ThreadTS != "2.0" || len(th.Lines) != 3 || th.Lines[1].From != "orchestrator" || th.Lines[2].Text != "yes do that" {
		t.Fatalf("thread: %+v", th)
	}
	if dm.ThreadTS != "" || len(dm.Lines) != 4 {
		t.Fatalf("DM: %+v", dm)
	}
}

// A step the loop can do itself (#40) is a step action: one Accept runs it as the approver with
// the answer, in one transaction. A resources step sets them (#38's case); an add files the item
// and puts its id in the answer (#31's case); a failing action refuses the lot and the item stays
// in needs_you; Done on a free-text step says what it can see changed.
func TestAcceptStepAction(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	const you = "slack:U0APPROVER"
	it := add(t, s, "x", "")
	// Past triage (resources are triage's before it), failed on its emulator resource.
	it.Stage, it.ReturnStage, it.Question, it.Resources = pipeline.NeedsYou, pipeline.Build, "emulator down", []string{"emulator"}
	if err := s.tx(ctx, func(tx *sql.Tx) error { return saveItem(tx, it) }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OrchEscalateStep(ctx, orch, it.ID, "q", "retry", "r", "", "", "hand", &StepAction{Kind: StepResources, Resources: "none"}); code(err) != pipeline.CodeInvalidField {
		t.Fatalf("step and step_action: %v", err)
	}
	if _, err := s.OrchEscalateStep(ctx, orch, it.ID, "q", "retry", "r", "", "", "", &StepAction{Kind: "drop"}); code(err) != pipeline.CodeInvalidField {
		t.Fatalf("unknown kind: %v", err)
	}
	esc, err := s.OrchEscalateStep(ctx, orch, it.ID, "the emulator is not needed", "retry without the emulator", "r", "", "", "",
		&StepAction{Kind: StepResources, Resources: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if esc.Data["step_does"] != fmt.Sprintf("set #%d's resources to none", it.ID) {
		t.Fatalf("escalation %+v", esc.Data)
	}
	// One press: no pending accept to wait for.
	if _, err := s.AcceptPending(ctx, you, esc.ID); code(err) != pipeline.CodeInvalidField {
		t.Fatalf("pending on a step action: %v", err)
	}
	got, err := s.AcceptRecommendation(ctx, you, esc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Stage != pipeline.Build || len(got.Resources) != 0 {
		t.Fatalf("after accept: %s %v", got.Stage, got.Resources)
	}
	dd, _ := s.GetItem(ctx, it.ID)
	evs := dd.Events
	if r := evs[len(evs)-2]; r.Kind != pipeline.KindResources || r.Actor != you {
		t.Fatalf("resources event %+v", r)
	}

	// An add: the item is filed by the approver and the answer names it.
	clk.Advance(pipeline.OrchEscalateEvery)
	stuckAgain(t, s, it.ID)
	addEsc, err := s.OrchEscalateStep(ctx, orch, it.ID, "needs a verify fix first", "wait for {item}, then retry", "r", "", "", "",
		&StepAction{Kind: StepAdd, Title: "fix verify", Ask: "the flake", Priority: "P1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptRecommendation(ctx, you, addEsc.ID); err != nil {
		t.Fatal(err)
	}
	filed := it.ID + 1
	d, err := s.GetItem(ctx, filed)
	if err != nil || d.Item.Title != "fix verify" || d.Item.Priority != "P1" {
		t.Fatalf("filed %+v %v", d.Item, err)
	}
	if e := d.Events; e[0].Kind != "created" || e[0].Actor != you {
		t.Fatalf("created %+v", e[0])
	}
	if e := newest(t, s, it.ID); e.Kind != "answered" || e.Data["answer"] != fmt.Sprintf("wait for #%d, then retry", filed) {
		t.Fatalf("answer %+v", e)
	}

	// A failing action refuses the lot: nothing filed, the item stays in needs_you.
	clk.Advance(pipeline.OrchEscalateEvery)
	stuckAgain(t, s, it.ID)
	bad, err := s.OrchEscalateStep(ctx, orch, it.ID, "q", "retry", "r", "", "", "", &StepAction{Kind: StepLink, After: []int64{it.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptRecommendation(ctx, you, bad.ID); code(err) != pipeline.CodeInvalidField {
		t.Fatalf("self link: %v", err)
	}
	if d, _ := s.GetItem(ctx, it.ID); d.Item.Stage != pipeline.NeedsYou || len(d.Item.DependsOn) != 0 {
		t.Fatalf("half applied: %s %v", d.Item.Stage, d.Item.DependsOn)
	}
	if e := newest(t, s, it.ID); e.Kind != "refused" {
		t.Fatalf("no refusal: %+v", e)
	}

	// Done on a free-text step says what changed since the escalation, and nothing when nothing did.
	clk.Advance(pipeline.OrchEscalateEvery)
	hand, err := s.OrchEscalateNight(ctx, orch, it.ID, "q", "retry", "r", "", "", "loop resources it none")
	if err != nil {
		t.Fatal(err)
	}
	if seen, err := s.StepSeen(ctx, hand.ID); err != nil || len(seen) != 0 {
		t.Fatalf("seen before the step: %v %v", seen, err)
	}
	if _, err := s.SetResources(ctx, you, it.ID, "emulator"); err != nil {
		t.Fatal(err)
	}
	if seen, _ := s.StepSeen(ctx, hand.ID); len(seen) != 1 || seen[0] != fmt.Sprintf("#%d's resources set to emulator", it.ID) {
		t.Fatalf("seen %v", seen)
	}
}

// stuckAgain puts an item past triage back in needs_you with a question.
func stuckAgain(t *testing.T, s *Store, id int64) {
	t.Helper()
	d, err := s.GetItem(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	it := d.Item
	it.Stage, it.ReturnStage, it.Question = pipeline.NeedsYou, pipeline.Build, "again"
	if err := s.tx(context.Background(), func(tx *sql.Tx) error { return saveItem(tx, it) }); err != nil {
		t.Fatal(err)
	}
}
