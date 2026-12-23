package pipeline

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Automated QA (docs/decisions/2026-12-23-automated-qa.md): a merged item in qa is claimable as a
// QA run by a runner that names the qa stage in its config. A QA agent, not the builder or the
// reviewer, checks the merged change the way a user would, records an MP4 of the check, and
// reports one of three verdicts: verified (done), reopen (a P2 follow-up, as the user's Reopen),
// or needs_user with a category from a fixed list (the item stays in qa for the user). A run that
// fails without a verdict counts as an attempt. The user is the last resort (#41,
// docs/decisions/2026-12-23-qa-agent-first.md): after MaxQAAttempts, or when no QA run takes the
// item, it goes to the orchestrator first, which may give it one more QA run (OrchQARetry); only
// when that one fails too, or the orchestrator escalates, is it the user's.

// The QA verdicts a QA run reports.
const (
	QAPassed    Outcome = "qa_verified"
	QAReopen    Outcome = "qa_reopen"
	QANeedsUser Outcome = "qa_needs_user"
)

// MaxQAAttempts is how many QA runs an item gets before the orchestrator looks at it. Its retry
// sets the attempts to MaxQAAttempts, so the run it gives is numbered past it: a failure there,
// or a qa item no run takes with attempts at MaxQAAttempts, goes to the user.
const MaxQAAttempts = 2

// QAOrchestrator is the QAUser of a qa item that waits for the orchestrator (QA gave up, or no QA
// run took it): not claimable, not the user's yet. TriggerQAGaveUp and TriggerQAUnclaimed are the
// orchestrator turns it queues.
const (
	QAOrchestrator     = "orchestrator"
	TriggerQAGaveUp    = "qa_gave_up"
	TriggerQAUnclaimed = "qa_unclaimed"
)

// QAUserCategories are the only reasons a QA agent may leave an item to the user.
var QAUserCategories = []string{"physical_device", "by_ear", "real_account", "payment", "judgement"}

// QAGaveUp is the QAUser of an item whose QA runs all failed without a verdict, the orchestrator's
// retry included (never an agent's).
const QAGaveUp = "attempts"

// KindQAFailed is a QA run that ended without a verdict (failed, expired, overtime).
const KindQAFailed = "qa_failed"

// QAUnclaimed is the QAUser, and KindQAUnclaimed the event, of a claimable qa item no QA run took
// within QAUnclaimedAfter (no QA runner, or none with its resources): a process issue, so it goes
// to the orchestrator first (QAOrchestrator), and to the user (QAUnclaimed) only after the
// orchestrator's retry went unclaimed too.
const (
	QAUnclaimed      = "unclaimed"
	KindQAUnclaimed  = "qa_unclaimed"
	QAUnclaimedAfter = 6 * time.Hour
)

// QAClaimable reports whether a qa item can be claimed as a QA run now: merged, deployed (for a
// repo that runs only once deployed), not left to the user, and with attempts left.
func QAClaimable(it Item) bool {
	return it.Stage == QA && it.MergeSHA != "" && !it.AwaitingDeploy && it.QAUser == "" && it.QAAttempts <= MaxQAAttempts
}

// QAOrchRetried says the orchestrator's one QA retry was used: the attempts are at or past
// MaxQAAttempts while no attempt ended the item (only OrchQARetry leaves it claimable there).
func QAOrchRetried(it Item) bool { return it.QAAttempts >= MaxQAAttempts && it.QAUser == "" }

// ApplyQA applies a QA run's outcome to its qa item.
func ApplyQA(it Item, a Advance) (Transition, error) {
	if it.Stage != QA {
		return Transition{}, errf(CodeWrongStage, "item is %s, not qa", it.Stage)
	}
	f := fields(a.Fields)
	data := map[string]any{}
	for k, v := range a.Fields {
		data[k] = v
	}
	if a.Agent != "" {
		data["agent"] = a.Agent
	}
	tr := Transition{From: QA, To: QA, Outcome: a.Outcome, Kind: "advanced", Data: data}
	needEvidence := func() error {
		if a.Evidence < 1 {
			return errf(CodeEvidenceRequired, "%s needs at least one evidence file attached under this lease", a.Outcome)
		}
		return nil
	}
	switch a.Outcome {
	case QAPassed, QAReopen, QANeedsUser:
		if _, err := f.need("summary"); err != nil {
			return Transition{}, err
		}
	}
	summary := clipRunes(strings.TrimSpace(a.Fields["summary"]), 400)
	switch a.Outcome {
	case QAPassed:
		if err := needEvidence(); err != nil {
			return Transition{}, err
		}
		it.Stage, it.AwaitingDeploy = Done, false
		it.Verify, it.VerifyReason = DoneVerified, "verified by the QA agent: "+firstLine(summary)
		tr.To = Done
	case QAReopen:
		step, err := f.need("failing_step")
		if err != nil {
			return Transition{}, err
		}
		if err := needEvidence(); err != nil {
			return Transition{}, err
		}
		it.Stage, it.AwaitingDeploy = Done, false
		it.Verify, it.VerifyReason = DoneFailed, "reopened by the QA agent"
		tr.To = Done
		// The words are the follow-up's ask (reopenTx files it, as the user's Reopen does).
		data["words"] = fmt.Sprintf("QA of #%d failed at: %s. %s (the QA video, screenshots and log are evidence on #%d)",
			it.ID, clipRunes(strings.TrimSpace(step), 300), summary, it.ID)
	case QANeedsUser:
		cat, err := f.oneOf("category", QAUserCategories)
		if err != nil {
			return Transition{}, err
		}
		reason, err := f.need("reason")
		if err != nil {
			return Transition{}, err
		}
		it.QAUser, it.Question = cat, clipRunes(reason, 600)
	case Failed:
		msg, err := f.need("error")
		if err != nil {
			return Transition{}, err
		}
		t := QARunFailed(it, msg)
		for k, v := range t.Data {
			data[k] = v
		}
		t.Data = data
		return t, nil
	case UsageLimit:
		if _, err := f.need("error"); err != nil {
			return Transition{}, err
		}
		// The account's limit, not the check's: the attempt is given back.
		it.QAAttempts = max(it.QAAttempts-1, 0)
		tr.Kind, tr.UsagePause = "usage_limit", true
	default:
		return Transition{}, errf(CodeUnknownOutcome, "%s is not an outcome of qa", a.Outcome)
	}
	tr.Item = it
	return tr, nil
}

// QARunFailed is a QA run that ended without a verdict (why): the item stays in qa, claimable
// again while it has attempts left, then the orchestrator's (data qa_user), and the user's only
// when the orchestrator's retry failed too.
func QARunFailed(it Item, why string) Transition {
	why = clipRunes(strings.TrimSpace(why), 600)
	gaveUp := it.QAAttempts >= MaxQAAttempts
	data := map[string]any{"error": why, "attempts": it.QAAttempts, "gave_up": gaveUp}
	if gaveUp {
		it.QAUser, it.Question = QAOrchestrator, why
		if it.QAAttempts > MaxQAAttempts {
			it.QAUser = QAGaveUp
		}
		data["qa_user"] = it.QAUser
	}
	return Transition{Item: it, From: QA, To: QA, Kind: KindQAFailed, Data: data}
}

// QAUnclaimedTo is where a qa item no QA run took goes (why): the orchestrator, or the user once
// the orchestrator's retry went unclaimed too.
func QAUnclaimedTo(it Item, why string) Transition {
	user := QAOrchestrator
	if QAOrchRetried(it) {
		user = QAUnclaimed
	}
	it.QAUser, it.Question = user, why
	return Transition{Item: it, From: QA, To: QA, Kind: KindQAUnclaimed, Data: map[string]any{"error": why, "qa_user": user}}
}

// KindQARetried is the orchestrator's retry of a qa item that waited for it.
const KindQARetried = "qa_retried"

// OrchQARetry is the orchestrator's one QA retry (#41): a qa item that waits for it (QAOrchestrator)
// is claimable again for one more run; a failure there, or no run taking it, is the user's.
func OrchQARetry(it Item, reason string) (Transition, error) {
	if it.Stage != QA || it.QAUser != QAOrchestrator {
		return Transition{}, errf(CodeWrongStage, "#%d does not wait for the orchestrator in qa: only a qa item whose QA gave up or went unclaimed is retried, once", it.ID)
	}
	data := map[string]any{"question": it.Question, "reason": reason, "attempts": it.QAAttempts}
	it.QAUser, it.Question, it.QAAttempts = "", "", MaxQAAttempts
	return Transition{Item: it, From: QA, To: QA, Kind: KindQARetried, Data: data}, nil
}

// KindQAReset is a qa item put back in the QA queue with its attempts at 0 (#53); KindQAWaitOn is
// one set to be put back once the item that fixes its QA setup reaches done (data after).
const (
	KindQAReset  = "qa_reset"
	KindQAWaitOn = "qa_wait_on"
)

// QAReset puts a qa item back in the QA queue (#53): its attempts at 0, not the user's or the
// orchestrator's, no longer waiting for a fix. For an item whose QA failed on the setup (a runner,
// the harness, a lane), not on the item.
func QAReset(it Item, reason string) (Transition, error) {
	if it.Stage != QA {
		return Transition{}, errf(CodeWrongStage, "#%d is %s, not qa: only a qa item's QA is retried", it.ID, it.Stage)
	}
	data := map[string]any{"reason": reason, "prev_qa_user": it.QAUser, "prev_attempts": it.QAAttempts}
	it.QAAttempts, it.QAUser, it.Question, it.QAWaitOn = 0, "", "", 0
	return Transition{Item: it, From: QA, To: QA, Kind: KindQAReset, Data: data}, nil
}

// QAUserReason is the line that says why a qa item waits for the user after automated QA, "" when
// it does not (yet).
func QAUserReason(it Item) string {
	switch {
	case it.QAUser == "":
		return ""
	case it.QAUser == QAGaveUp:
		return fmt.Sprintf("QA agent gave up after %d attempts, the orchestrator's retry included: %s", it.QAAttempts, it.Question)
	case it.QAUser == QAOrchestrator:
		return "QA could not reach a verdict; the orchestrator retries it or asks you: " + it.Question
	case slices.Contains(QAUserCategories, it.QAUser):
		return fmt.Sprintf("QA agent: needs you (%s): %s", strings.ReplaceAll(it.QAUser, "_", " "), it.Question)
	}
	return it.Question
}
