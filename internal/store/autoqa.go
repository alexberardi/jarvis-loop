package store

import (
	"database/sql"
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
