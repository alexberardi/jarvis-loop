package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// SetQA marks an item needs_qa before it lands (docs/decisions/2026-10-15-qa.md): once merged it
// waits in qa for the user's check.
func (s *Store) SetQA(ctx context.Context, actor string, id int64) (pipeline.Item, error) {
	return s.human(ctx, actor, id, "qa", pipeline.ApplySetQA)
}

// Verified is the user's check of a qa item passing: qa → done.
func (s *Store) Verified(ctx context.Context, actor string, id int64, words string) (pipeline.Item, error) {
	return s.human(ctx, actor, id, "verified", func(it pipeline.Item) (pipeline.Transition, error) {
		return pipeline.ApplyVerified(it, words)
	})
}

// Reviewed is the user's "As expected" on a done item (pipeline.ApplyReviewed): event reviewed.
func (s *Store) Reviewed(ctx context.Context, actor string, id int64) (pipeline.Item, error) {
	return s.human(ctx, actor, id, "reviewed", pipeline.ApplyReviewed)
}

// Reopen is the user's check of a qa or done item failing: in one transaction it files a new P2 item with
// the words as its ask, linked by reopen_of, and moves the qa item to done (event reopened, with
// the new item's id), and flags the open items that depend on it (dependency_reopened). It returns
// both.
func (s *Store) Reopen(ctx context.Context, actor string, id int64, words string) (old, filed pipeline.Item, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		it, err := loadItem(tx, id)
		if err != nil {
			return err
		}
		tr, err := pipeline.ApplyReopen(it, words)
		if err != nil {
			return err
		}
		old, filed, err = s.reopenTx(tx, actor, it, tr)
		return err
	})
	if err != nil {
		return old, filed, s.refuse(ctx, actor, id, "reopen", err)
	}
	return old, filed, nil
}

// reopenTx stores a reopen transition of it (the user's or a failed proof's): it files the new P2
// item with the transition's (trimmed) words, and records the event with the new item's id.
func (s *Store) reopenTx(tx *sql.Tx, actor string, it pipeline.Item, tr pipeline.Transition) (old, filed pipeline.Item, err error) {
	words := tr.Data["words"].(string)
	now := s.clock.Now()
	n, err := pipeline.NewReopen(it, words, now)
	if err != nil {
		return old, filed, err
	}
	if tr.Kind == pipeline.KindDoneFailed {
		n.Priority = pipeline.DoneProofReopenPriority // a done item's proof failed (doneproof.go); the user's reopen of a done item stays P2
	}
	if err := s.insertItem(tx, actor, &n); err != nil {
		return old, filed, err
	}
	if tr.From == pipeline.Done {
		tr.Item.VerifyReason += " (filed #" + strconv.FormatInt(n.ID, 10) + ")"
	}
	tr.Item.UpdatedAt = now
	if err := saveItem(tx, tr.Item); err != nil {
		return old, filed, err
	}
	tr.Data["reopen_item"] = n.ID
	if err := endQALease(tx, tr, now); err != nil {
		return old, filed, err
	}
	if err := s.event(tx, transitionEvent(it.ID, actor, tr)); err != nil {
		return old, filed, err
	}
	if err := s.dependencyReopened(tx, it.ID, n.ID, words); err != nil {
		return old, filed, err
	}
	return tr.Item, n, s.planItemSettled(tx, tr.Item)
}

// Deployed is a runner reporting that the loop build it runs contains a qa item's merge commit
// (kind deployed, data {revision}; docs/decisions/2026-10-16-qa-after-deploy.md): the deploy wait
// ends and the Slack bot asks the user to check. Any runner may report it, once; a second report,
// or one for an item no longer waiting, is wrong_stage and not recorded as a refusal (two runners
// may race to it).
func (s *Store) Deployed(ctx context.Context, runnerName string, id int64, data map[string]any) (Event, error) {
	var out Event
	for k := range data {
		if k != "revision" {
			return out, errf(pipeline.CodeInvalidField, "deployed data may hold revision, not %q", k)
		}
	}
	rev, _ := data["revision"].(string)
	err := s.tx(ctx, func(tx *sql.Tx) error {
		it, err := loadItem(tx, id)
		if err != nil {
			return err
		}
		tr, err := pipeline.ApplyDeployed(it, rev)
		if err != nil {
			return err
		}
		tr.Item.UpdatedAt = s.clock.Now()
		if err := saveItem(tx, tr.Item); err != nil {
			return err
		}
		out = transitionEvent(id, "runner:"+runnerName, tr)
		return s.event(tx, out)
	})
	if err != nil {
		return out, err
	}
	out.At = s.clock.Now()
	return out, nil
}

// RetryQA puts a qa item whose QA failed on the setup (a runner, the harness, a lane) back in
// the QA queue, attempts at 0 (pipeline.QAReset, #53): the user's retry-qa, and the orchestrator's
// (OrchRetryQA). With after (an item that fixes the setup) not done yet, the item waits for it
// instead (qa_wait_on) and loopd resets it once when after reaches done (requeueQAWaiting). The
// event records the actor and reason.
func (s *Store) RetryQA(ctx context.Context, actor string, id, after int64, reason string) (pipeline.Item, error) {
	return s.retryQA(ctx, actor, id, after, reason, nil)
}

// retryQA is RetryQA with check, the orchestrator's limits, run first on the item and its events.
func (s *Store) retryQA(ctx context.Context, actor string, id, after int64, reason string, check func(pipeline.Item, []Event) error) (pipeline.Item, error) {
	// s.orch is the generic "rule with a reason" path; the user's call goes through it too.
	return s.orch(ctx, actor, id, "retry-qa", reason, func(tx *sql.Tx, it pipeline.Item, evs []Event) (pipeline.Transition, error) {
		if check != nil {
			if err := check(it, evs); err != nil {
				return pipeline.Transition{}, err
			}
		}
		tr, err := pipeline.QAReset(it, reason)
		if err != nil || after == 0 {
			return tr, err
		}
		if after == id {
			return pipeline.Transition{}, errf(pipeline.CodeInvalidField, "#%d cannot wait on itself", id)
		}
		fix, err := loadItem(tx, after)
		if err != nil {
			return pipeline.Transition{}, err
		}
		switch fix.Stage {
		case pipeline.Done:
			tr.Data["after"] = after
			return tr, nil
		case pipeline.Closed:
			return pipeline.Transition{}, errf(pipeline.CodeWrongStage, "#%d is closed: it will not land", after)
		}
		it.QAWaitOn = after
		return pipeline.Transition{Item: it, From: pipeline.QA, To: pipeline.QA, Kind: pipeline.KindQAWaitOn, Data: map[string]any{"after": after}}, nil
	})
}

// OrchRetryQA is the orchestrator's retry_qa (the self-unstick, #25 and #53): only with the item
// that fixes the setup, only on a qa item whose QA ran out (not queued, not handed to the user for
// a person), and once per item per fix, so it cannot loop resets; the user's retry-qa has no limit.
func (s *Store) OrchRetryQA(ctx context.Context, actor string, id, after int64, reason string) (pipeline.Item, error) {
	if after == 0 {
		return pipeline.Item{}, s.refuse(ctx, actor, id, "retry-qa", errf(pipeline.CodeInvalidField,
			"after is required: the item that fixes the QA setup (a plain QA retry is retry, once)"))
	}
	return s.retryQA(ctx, actor, id, after, reason, func(it pipeline.Item, evs []Event) error {
		for _, e := range evs {
			if (e.Kind == pipeline.KindQAReset || e.Kind == pipeline.KindQAWaitOn) && fmt.Sprint(e.Data["after"]) == strconv.FormatInt(after, 10) {
				return errf(pipeline.CodeInvalidField, "#%d was already retried after #%d: once per fix; ask the user", id, after)
			}
		}
		if !slices.Contains([]string{pipeline.QAOrchestrator, pipeline.QAGaveUp, pipeline.QAUnclaimed}, it.QAUser) {
			return errf(pipeline.CodeWrongStage, "#%d's QA did not run out (qa_user %q): only a qa item whose QA gave up or went unclaimed is retried", id, it.QAUser)
		}
		return nil
	})
}

// requeueQAWaiting puts the qa items that wait on it back in the QA queue once it reaches done
// (RetryQA's after): event qa_reset by loopd.
func (s *Store) requeueQAWaiting(tx *sql.Tx, it pipeline.Item) error {
	if it.Stage != pipeline.Done {
		return nil
	}
	waiting, err := queryItems(tx, `SELECT `+itemCols+` FROM items WHERE stage = 'qa' AND qa_wait_on = ? ORDER BY id`, it.ID)
	if err != nil {
		return err
	}
	for _, w := range waiting {
		tr, err := pipeline.QAReset(w, "#"+strconv.FormatInt(it.ID, 10)+" landed, which fixes its QA setup")
		if err != nil {
			return err
		}
		tr.Data["after"] = it.ID
		tr.Item.UpdatedAt = s.clock.Now()
		if err := saveItem(tx, tr.Item); err != nil {
			return err
		}
		if err := s.event(tx, transitionEvent(w.ID, "loopd", tr)); err != nil {
			return err
		}
	}
	return nil
}
