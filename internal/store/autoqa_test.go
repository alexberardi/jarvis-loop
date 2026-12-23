package store

import (
	"context"
	"database/sql"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// mp4Head is the start of an MP4 (an ftyp box), which http.DetectContentType sniffs as video/mp4.
const mp4Head = "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"

func qaClaim(t *testing.T, s *Store, caps ...string) *Claim {
	t.Helper()
	c, err := s.Claim(context.Background(), runner, pipeline.ClaimRequest{Runner: runner, Agent: "qa-1", Capabilities: caps,
		Stages: []pipeline.Stage{pipeline.QA}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func video(t *testing.T, s *Store, id int64) Evidence {
	t.Helper()
	ev, err := s.AddEvidence(context.Background(), runner, id, "the QA run", "qa.mp4", strings.NewReader(mp4Head+"frames"))
	if err != nil {
		t.Fatal(err)
	}
	if ev.ContentType != VideoType {
		t.Fatalf("content type %q", ev.ContentType)
	}
	return ev
}

// A merged qa item is claimed only by a runner that names the qa stage and has its resources;
// a verified run with its video moves it to done, with the video's number on the event.
func TestAutoQAClaimAndVerified(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	it := toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"})
	if c := claim(t, s, "a"); c != nil {
		t.Fatalf("a runner without the qa stage claimed %+v", c)
	}
	c := qaClaim(t, s)
	if c == nil || c.Item.ID != it.ID || c.Stage != pipeline.QA || c.Item.QAAttempts != 1 {
		t.Fatalf("qa claim: %+v", c)
	}
	if again := qaClaim(t, s); again != nil {
		t.Fatalf("a second QA run of the same item: %+v", again)
	}
	if _, err := s.Advance(ctx, runner, it.ID, pipeline.QAPassed, map[string]string{"summary": "works"}, nil); code(err) != pipeline.CodeEvidenceRequired {
		t.Fatalf("verified without evidence: %v", err)
	}
	ev := video(t, s, it.ID)
	got, err := s.Advance(ctx, runner, it.ID, pipeline.QAPassed, map[string]string{"summary": "the alarm rang at 7:00"}, nil)
	if err != nil || got.Stage != pipeline.Done || got.Verify != pipeline.DoneVerified {
		t.Fatalf("verified: %+v %v", got, err)
	}
	e := lastEvent(t, s, it.ID, "advanced")
	if e == nil || e.Outcome != string(pipeline.QAPassed) || e.Data["video"] != float64(ev.N) {
		t.Fatalf("event: %+v", e)
	}
}

func TestAutoQANeedsResources(t *testing.T) {
	s, _ := open(t)
	it := toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"})
	if _, err := s.w.Exec(`UPDATE items SET resources = 'emulator' WHERE id = ?`, it.ID); err != nil {
		t.Fatal(err)
	}
	if c := qaClaim(t, s); c != nil {
		t.Fatalf("claimed without the emulator: %+v", c)
	}
	if c := qaClaim(t, s, "emulator"); c == nil {
		t.Fatal("not claimed with the emulator")
	}
}

// needs_user takes only a known category; the item stays in qa, no longer claimable, and the
// user's Verified still works.
func TestAutoQANeedsUser(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	it := toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"})
	qaClaim(t, s)
	for _, cat := range []string{"", "too_hard", "manual"} {
		f := map[string]string{"summary": "s", "category": cat, "reason": "r"}
		if _, err := s.Advance(ctx, runner, it.ID, pipeline.QANeedsUser, f, nil); err == nil {
			t.Fatalf("category %q taken", cat)
		}
	}
	got, err := s.Advance(ctx, runner, it.ID, pipeline.QANeedsUser,
		map[string]string{"summary": "s", "category": "by_ear", "reason": "the chime's loudness"}, nil)
	if err != nil || got.Stage != pipeline.QA || got.QAUser != "by_ear" || got.Question != "the chime's loudness" {
		t.Fatalf("needs_user: %+v %v", got, err)
	}
	if c := qaClaim(t, s); c != nil {
		t.Fatalf("claimed after needs_user: %+v", c)
	}
	if got, err := s.Verified(ctx, user, it.ID, "Verified button"); err != nil || got.Stage != pipeline.Done {
		t.Fatalf("the user's verified: %+v %v", got, err)
	}
}

// A reopen files the P2 follow-up with the failing step, as the user's Reopen does.
func TestAutoQAReopen(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	it := toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"})
	qaClaim(t, s)
	video(t, s, it.ID)
	if _, err := s.Advance(ctx, runner, it.ID, pipeline.QAReopen, map[string]string{"summary": "no sound"}, nil); code(err) != pipeline.CodeMissingField {
		t.Fatalf("reopen without failing_step: %v", err)
	}
	got, err := s.Advance(ctx, runner, it.ID, pipeline.QAReopen, map[string]string{"summary": "the alarm never rang", "failing_step": "3. wait for 7:00"}, nil)
	if err != nil || got.Stage != pipeline.Done || got.Verify != pipeline.DoneFailed {
		t.Fatalf("reopen: %+v %v", got, err)
	}
	e := lastEvent(t, s, it.ID, "advanced")
	n, _ := e.Data["reopen_item"].(float64)
	d, err := s.GetItem(ctx, int64(n))
	if err != nil || d.Item.ReopenOf != it.ID || d.Item.Priority != pipeline.ReopenPriority || !strings.Contains(d.Item.Ask, "3. wait for 7:00") {
		t.Fatalf("filed: %+v %v", d.Item, err)
	}
	if d, _ := s.GetItem(ctx, it.ID); d.Lease != nil {
		t.Fatalf("lease still live: %+v", d.Lease)
	}
}

// Failed runs count as attempts; after two the item is the user's, with the reason. An expired
// lease counts too, and an overtime one does not go to needs_you.
func TestAutoQAAttempts(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	it := toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"})
	qaClaim(t, s)
	got, err := s.Advance(ctx, runner, it.ID, pipeline.Failed, map[string]string{"error": "harness down"}, nil)
	if err != nil || got.Stage != pipeline.QA || got.QAUser != "" {
		t.Fatalf("first failure: %+v %v", got, err)
	}
	if e := lastEvent(t, s, it.ID, pipeline.KindQAFailed); e == nil || e.Data["gave_up"] != false {
		t.Fatalf("qa_failed: %+v", e)
	}
	if c := qaClaim(t, s); c == nil || c.Item.QAAttempts != 2 {
		t.Fatalf("second claim: %+v", c)
	}
	clk.Advance(time.Duration(pipeline.DefaultControl().MaxRunMinutes+1) * time.Minute)
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	// #41: two runs without a verdict go to the orchestrator, not the user.
	d, _ := s.GetItem(ctx, it.ID)
	if d.Item.Stage != pipeline.QA || d.Item.QAUser != pipeline.QAOrchestrator || !strings.Contains(d.Item.Question, "QA run") {
		t.Fatalf("after the second attempt: %+v", d.Item)
	}
	if q := queued(t, s); q == nil || !slices.Contains(reasons(q.Triggers), pipeline.TriggerQAGaveUp) {
		t.Fatalf("no qa_gave_up turn: %+v", q)
	}
	if c := qaClaim(t, s); c != nil {
		t.Fatalf("a third attempt before the orchestrator: %+v", c)
	}
	// Its one retry gives one more run; that one failing is the user's.
	if _, err := s.OrchRetry(ctx, "orchestrator:t", it.ID, "the harness is back"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OrchRetry(ctx, "orchestrator:t", it.ID, "again"); err == nil {
		t.Fatal("a retry of an item that does not wait for the orchestrator")
	}
	if c := qaClaim(t, s); c == nil || c.Item.QAAttempts != 3 {
		t.Fatalf("the orchestrator's run: %+v", c)
	}
	if _, err := s.Advance(ctx, runner, it.ID, pipeline.Failed, map[string]string{"error": "harness down again"}, nil); err != nil {
		t.Fatal(err)
	}
	d, _ = s.GetItem(ctx, it.ID)
	if d.Item.QAUser != pipeline.QAGaveUp || !strings.HasPrefix(pipeline.QAUserReason(d.Item), "QA agent gave up after 3 attempts") {
		t.Fatalf("after the orchestrator's run: %+v %q", d.Item, pipeline.QAUserReason(d.Item))
	}
	if _, err := s.OrchRetry(ctx, "orchestrator:t", it.ID, "once more"); err == nil {
		t.Fatal("a second orchestrator retry")
	}
	if c := qaClaim(t, s); c != nil {
		t.Fatalf("a fifth attempt: %+v", c)
	}
}

// A usage limit gives the attempt back.
func TestAutoQAUsageLimit(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	it := toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"})
	qaClaim(t, s)
	got, err := s.Advance(ctx, runner, it.ID, pipeline.UsageLimit, map[string]string{"error": "limit"}, nil)
	if err != nil || got.Stage != pipeline.QA || got.QAAttempts != 0 {
		t.Fatalf("usage limit: %+v %v", got, err)
	}
}

// MP4s may be up to MaxVideoBytes, other evidence stays at MaxEvidenceBytes; videos expire after
// VideoRetention, their rows kept.
func TestVideoEvidenceLimitAndRetention(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	it := add(t, s, "x", "")
	claim(t, s, "a")
	big := io.MultiReader(strings.NewReader(mp4Head), io.LimitReader(zeros{}, MaxEvidenceBytes+1))
	ev, err := s.AddEvidence(ctx, runner, it.ID, "", "qa.mp4", big)
	if err != nil || ev.ContentType != VideoType {
		t.Fatalf("a 20 MB+ MP4: %+v %v", ev, err)
	}
	tooBig := io.MultiReader(strings.NewReader(mp4Head), io.LimitReader(zeros{}, MaxVideoBytes))
	if _, err := s.AddEvidence(ctx, runner, it.ID, "", "huge.mp4", tooBig); code(err) != CodeTooLarge {
		t.Fatalf("over 60 MB: %v", err)
	}
	if _, err := s.AddEvidence(ctx, runner, it.ID, "", "big.bin", io.LimitReader(zeros{}, MaxEvidenceBytes+1)); code(err) != CodeTooLarge {
		t.Fatalf("a 20 MB+ non-video: %v", err)
	}
	evidence(t, s, it.ID)
	clk.Advance(VideoRetention - time.Minute)
	if n, err := s.ExpireVideos(ctx); err != nil || n != 0 {
		t.Fatalf("early expiry: %d %v", n, err)
	}
	clk.Advance(time.Minute)
	if n, err := s.ExpireVideos(ctx); err != nil || n != 1 {
		t.Fatalf("expiry: %d %v", n, err)
	}
	if _, _, err := s.OpenEvidence(ctx, it.ID, ev.N); code(err) != CodeNotFound || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired video: %v", err)
	}
	if _, f, err := s.OpenEvidence(ctx, it.ID, ev.N+1); err != nil {
		t.Fatalf("the log went with the video: %v", err)
	} else {
		f.Close()
	}
	d, _ := s.GetItem(ctx, it.ID)
	if len(d.Evidence) != 2 {
		t.Fatalf("rows: %+v", d.Evidence)
	}
}

// A claimable qa item that no QA run takes for 6 h is a process issue (#41): it goes to the
// orchestrator once, with why (no QA runner at all here), and to the user only when the
// orchestrator's retry goes unclaimed too.
func TestAutoQAUnclaimed(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	it := toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"})
	clk.Advance(pipeline.QAUnclaimedAfter - time.Minute)
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if e := lastEvent(t, s, it.ID, pipeline.KindQAUnclaimed); e != nil {
		t.Fatalf("handed over early: %+v", e)
	}
	clk.Advance(2 * time.Minute)
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	e := lastEvent(t, s, it.ID, pipeline.KindQAUnclaimed)
	if e == nil || e.Data["qa_user"] != pipeline.QAOrchestrator {
		t.Fatalf("not handed to the orchestrator: %+v", e)
	}
	d, err := s.GetItem(ctx, it.ID)
	if err != nil || d.Item.QAUser != pipeline.QAOrchestrator || pipeline.QAClaimable(d.Item) || d.Item.Question != "no QA run took it in 6 h; no runner offers the qa stage" {
		t.Fatalf("item: %+v %v", d.Item, err)
	}
	if q := queued(t, s); q == nil || !slices.Contains(reasons(q.Triggers), pipeline.TriggerQAUnclaimed) {
		t.Fatalf("no qa_unclaimed turn: %+v", q)
	}
	clk.Advance(pipeline.QAUnclaimedAfter + time.Minute)
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if n := countEvents(t, s, pipeline.KindQAUnclaimed); n != 1 {
		t.Fatalf("%d hand-overs, want 1", n)
	}
	// The orchestrator's retry, unclaimed again: the user's.
	if _, err := s.OrchRetry(ctx, "orchestrator:t", it.ID, "a QA runner is coming back"); err != nil {
		t.Fatal(err)
	}
	clk.Advance(pipeline.QAUnclaimedAfter + time.Minute)
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if e := lastEvent(t, s, it.ID, pipeline.KindQAUnclaimed); e == nil || e.Data["qa_user"] != pipeline.QAUnclaimed {
		t.Fatalf("not the user's after the retry: %+v", e)
	}
	if d, _ := s.GetItem(ctx, it.ID); d.Item.QAUser != pipeline.QAUnclaimed {
		t.Fatalf("item: %+v", d.Item)
	}
}

// gaveUp is a merged qa item whose QA runs and the orchestrator's retry all failed (QAGaveUp).
func gaveUp(t *testing.T, s *Store) pipeline.Item {
	t.Helper()
	ctx := context.Background()
	it := toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"})
	for i := 0; i < pipeline.MaxQAAttempts+1; i++ {
		if i == pipeline.MaxQAAttempts {
			if _, err := s.OrchRetry(ctx, "orchestrator:t", it.ID, "r"); err != nil {
				t.Fatal(err)
			}
		}
		if c := qaClaim(t, s); c == nil || c.Item.ID != it.ID {
			t.Fatalf("claim %d: %+v", i, c)
		}
		if _, err := s.Advance(ctx, runner, it.ID, pipeline.Failed, map[string]string{"error": "maestro not in the fence"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	d, _ := s.GetItem(ctx, it.ID)
	if d.Item.QAUser != pipeline.QAGaveUp {
		t.Fatalf("not given up: %+v", d.Item)
	}
	return d.Item
}

// #53: the user's retry-qa puts a qa item whose QA gave up back in the queue, attempts at 0,
// with who and why on its event; outside qa, or without a reason, it is refused.
func TestRetryQA(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	it := gaveUp(t, s)
	if _, err := s.RetryQA(ctx, "user:alex", it.ID, 0, ""); err == nil {
		t.Fatal("a retry without a reason")
	}
	got, err := s.RetryQA(ctx, "user:alex", it.ID, 0, "#38 fixed the emulator lane")
	if err != nil || got.QAAttempts != 0 || got.QAUser != "" {
		t.Fatalf("retry-qa: %+v %v", got, err)
	}
	e := lastEvent(t, s, it.ID, pipeline.KindQAReset)
	if e == nil || e.Actor != "user:alex" || e.Data["reason"] != "#38 fixed the emulator lane" || e.Data["prev_qa_user"] != pipeline.QAGaveUp {
		t.Fatalf("event: %+v", e)
	}
	if c := qaClaim(t, s); c == nil || c.Item.ID != it.ID || c.Item.QAAttempts != 1 {
		t.Fatalf("claim after the reset: %+v", c)
	}
	other := toMerged(t, s, runner, nil, nil) // done, not qa
	if _, err := s.RetryQA(ctx, "user:alex", other.ID, 0, "r"); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("retry-qa of a done item: %v", err)
	}
}

// #53: a qa item set to wait on the fix of its QA setup goes back in the queue once, by loopd,
// when the fix reaches done; a wait on an item already done resets at once.
func TestRetryQAAfterFix(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	it := gaveUp(t, s)
	fix := toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"}) // the lane's fix, in qa
	if _, err := s.RetryQA(ctx, "user:alex", it.ID, it.ID, "r"); err == nil {
		t.Fatal("waiting on itself")
	}
	got, err := s.RetryQA(ctx, "user:alex", it.ID, fix.ID, "the lane is broken; the fix re-queues it")
	if err != nil || got.QAWaitOn != fix.ID || got.QAUser != pipeline.QAGaveUp {
		t.Fatalf("wait: %+v %v", got, err)
	}
	if e := lastEvent(t, s, it.ID, pipeline.KindQAWaitOn); e == nil || e.Data["after"] != float64(fix.ID) {
		t.Fatalf("wait event: %+v", e)
	}
	if _, err := s.Verified(ctx, "user:alex", fix.ID, "the lane works"); err != nil {
		t.Fatal(err)
	}
	d, _ := s.GetItem(ctx, it.ID)
	if d.Item.QAAttempts != 0 || d.Item.QAUser != "" || d.Item.QAWaitOn != 0 {
		t.Fatalf("after the fix landed: %+v", d.Item)
	}
	e := lastEvent(t, s, it.ID, pipeline.KindQAReset)
	if e == nil || e.Actor != "loopd" || !strings.Contains(str(e.Data, "reason"), "#"+strconv.FormatInt(fix.ID, 10)) {
		t.Fatalf("reset event: %+v", e)
	}
	// Once: the fix's later done transitions (a review) do not reset it again.
	if _, err := s.Reviewed(ctx, "user:alex", fix.ID); err != nil {
		t.Fatal(err)
	}
	if n := countEvents(t, s, pipeline.KindQAReset); n != 1 {
		t.Fatalf("%d resets, want 1", n)
	}
}

// A wait on an item already done is a reset now; on a closed one, refused.
func TestRetryQAAfterDone(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	it := gaveUp(t, s)
	fix := toMerged(t, s, runner, nil, nil) // done
	got, err := s.RetryQA(ctx, "user:alex", it.ID, fix.ID, "r")
	if err != nil || got.QAWaitOn != 0 || got.QAUser != "" || got.QAAttempts != 0 {
		t.Fatalf("wait on a done item: %+v %v", got, err)
	}
	if _, err := s.OrchRetryQA(ctx, "orchestrator:t", it.ID, 0, "r"); err == nil {
		t.Fatal("the orchestrator's retry_qa without after")
	}
}

// The orchestrator's retry_qa is once per item per fix, and only for a qa item whose QA ran out
// (review of #53): a second one with the same after, already done or landed since, is refused, so
// it cannot loop resets; a queued item or one handed to the user for a person is refused too.
func TestOrchRetryQAOnce(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	// after already done: once, then refused.
	it := gaveUp(t, s)
	done := toMerged(t, s, runner, nil, nil)
	if _, err := s.OrchRetryQA(ctx, "orchestrator:t", it.ID, done.ID, "the lane was fixed"); err != nil {
		t.Fatal(err)
	}
	d, _ := s.GetItem(ctx, it.ID) // its QA runs out again
	d.Item.QAUser = pipeline.QAOrchestrator
	saveTestItem(t, s, d.Item)
	if _, err := s.OrchRetryQA(ctx, "orchestrator:t", it.ID, done.ID, "again"); code(err) != pipeline.CodeInvalidField {
		t.Fatalf("a second retry_qa with the same after: %v", err)
	}
	// after not done yet: wait, land, reset; then the same after is refused once QA ran out again.
	it2 := gaveUp(t, s)
	fix := toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"})
	if got, err := s.OrchRetryQA(ctx, "orchestrator:t", it2.ID, fix.ID, "waits on the fix"); err != nil || got.QAWaitOn != fix.ID {
		t.Fatalf("wait: %+v %v", got, err)
	}
	if _, err := s.Verified(ctx, "user:alex", fix.ID, "the lane works"); err != nil {
		t.Fatal(err)
	}
	d, _ = s.GetItem(ctx, it2.ID) // its QA runs out again
	d.Item.QAUser = pipeline.QAGaveUp
	saveTestItem(t, s, d.Item)
	if _, err := s.OrchRetryQA(ctx, "orchestrator:t", it2.ID, fix.ID, "again"); code(err) != pipeline.CodeInvalidField {
		t.Fatalf("retry_qa with an after that already re-queued it: %v", err)
	}
	// The user's retry-qa stays unlimited.
	if _, err := s.RetryQA(ctx, "user:alex", it.ID, done.ID, "by hand"); err != nil {
		t.Fatal(err)
	}
	// Still queued (qa_user "") or the user's for a person: refused.
	queued := toMerged(t, s, runner, nil, map[string]string{"needs_qa": "true"})
	if _, err := s.OrchRetryQA(ctx, "orchestrator:t", queued.ID, done.ID, "r"); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("retry_qa of a queued item: %v", err)
	}
	d, _ = s.GetItem(ctx, queued.ID)
	d.Item.QAUser, d.Item.Question = "by_ear", "the voice"
	saveTestItem(t, s, d.Item)
	if _, err := s.OrchRetryQA(ctx, "orchestrator:t", queued.ID, done.ID, "r"); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("retry_qa of an item that needs a person: %v", err)
	}
}

func saveTestItem(t *testing.T, s *Store, it pipeline.Item) {
	t.Helper()
	if err := s.tx(context.Background(), func(tx *sql.Tx) error { return saveItem(tx, it) }); err != nil {
		t.Fatal(err)
	}
}
