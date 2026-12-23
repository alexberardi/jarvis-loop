package store

import (
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// Automated QA (docs/decisions/2026-12-23-automated-qa.md): a QA run's verdict on its qa item.

// applyQA stores a QA run's transition, made under lease l: the run's video (its newest MP4
// evidence) goes on the event, a reopen files its follow-up as the user's Reopen does, and the
// rest is an advance like any other.
func (s *Store) applyQA(tx *sql.Tx, actor string, it pipeline.Item, l Lease, tr pipeline.Transition, fields map[string]string, now time.Time) (pipeline.Item, error) {
	if u, ok := usageRunFrom(it.ID, string(l.Stage), fields, now); ok {
		if err := insertUsageRun(tx, u); err != nil {
			return it, err
		}
	}
	var video int
	err := tx.QueryRow(`SELECT COALESCE(MAX(n), 0) FROM evidence WHERE lease_id = ? AND content_type = ?`, l.ID, VideoType).Scan(&video)
	if err != nil {
		return it, err
	}
	if video > 0 {
		tr.Data["video"] = video
	}
	tr.Item.UpdatedAt = now
	if tr.Outcome != pipeline.QAReopen {
		return tr.Item, s.applyAdvance(tx, actor, it.ID, l.ID, tr, fields, now)
	}
	if err := endLease(tx, l.ID, now, "advanced"); err != nil {
		return it, err
	}
	tr.Data["lease"] = l.ID
	old, _, err := s.reopenTx(tx, actor, it, tr)
	return old, err
}

// qaLeaseEnded is a QA run's lease that ended without a verdict (expired, overtime): the attempt
// counted at the claim stands, and an item with none left goes to the user.
func (s *Store) qaLeaseEnded(tx *sql.Tx, l Lease, why string, now time.Time) error {
	it, err := loadItem(tx, l.ItemID)
	if err != nil || it.Stage != pipeline.QA {
		return err
	}
	tr := pipeline.QARunFailed(it, why)
	tr.Item.UpdatedAt = now
	if err := saveItem(tx, tr.Item); err != nil {
		return err
	}
	tr.Data["lease"], tr.Data["runner"] = l.ID, l.Runner
	return s.event(tx, transitionEvent(l.ItemID, "loopd", tr))
}

// qaUnclaimed hands to the user, once, each claimable qa item that no QA run took for
// pipeline.QAUnclaimedAfter although a QA runner that could serve it was seen at some time (so its
// merge line did not ping the user; with no such runner the merge line already did).
func (s *Store) qaUnclaimed(tx *sql.Tx, now time.Time) error {
	runners, err := runnersSeen(tx)
	if err != nil {
		return err
	}
	var qa []pipeline.RunnerSeen
	for _, r := range runners {
		if slices.Contains(r.Stages, pipeline.QA) {
			qa = append(qa, r)
		}
	}
	if len(qa) == 0 {
		return nil
	}
	items, err := qaCandidates(tx)
	if err != nil {
		return err
	}
	for _, it := range items {
		if now.Sub(it.UpdatedAt) < pipeline.QAUnclaimedAfter || !slices.ContainsFunc(qa, func(r pipeline.RunnerSeen) bool {
			return len(pipeline.Unservable(it.Needs(), it.Repo, []pipeline.RunnerSeen{r}, r.LastSeen)) == 0
		}) {
			continue
		}
		why := fmt.Sprintf("no QA run took it in %d h", int(pipeline.QAUnclaimedAfter.Hours()))
		it.QAUser, it.Question, it.UpdatedAt = pipeline.QAUnclaimed, why, now
		if err := saveItem(tx, it); err != nil {
			return err
		}
		tr := pipeline.Transition{Item: it, From: pipeline.QA, To: pipeline.QA, Kind: pipeline.KindQAUnclaimed, Data: map[string]any{"error": why}}
		if err := s.event(tx, transitionEvent(it.ID, "loopd", tr)); err != nil {
			return err
		}
	}
	return nil
}
