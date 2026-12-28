package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// The staging-journey suite (#251, docs/decisions/2026-12-28-staging-journey-suite.md): loopd
// queues a run after merges it covers (pipeline.JourneyRules), holds the user's qa ping of a
// covered item until a run claimed after its merge is green, files a red run as one item, and asks
// the user once for `loop google-consent` when a run found no google-journey.env.

const (
	// KindJourneyCleared (item): a green staging-journey run let the held qa ping through.
	KindJourneyCleared = "journey_cleared"
	// KindJourneyConsentAsked (no item): the one-time ask for `loop google-consent`.
	KindJourneyConsentAsked = "journey_consent_asked"
)

// journeyKey is the regression_items key of the one item a red journey run files.
const journeyKey = "run: " + pipeline.SuiteJourney

// JourneyLookback bounds the merges that queue a journey run when none ran since: the first run
// after this ships is not for a year of merges.
const JourneyLookback = 7 * 24 * time.Hour

// mergeChanged is an item's last merge: when (unix ns, 0 if never) and its changed paths.
func mergeChanged(q querier, id int64) (int64, []string, error) {
	var at int64
	var data string
	err := q.QueryRow(`SELECT at, data FROM events WHERE item_id = ? AND kind = 'advanced' AND outcome = ? ORDER BY id DESC LIMIT 1`,
		id, string(pipeline.Merged)).Scan(&at, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	var d struct {
		Paths []string `json:"changed_paths"`
	}
	_ = json.Unmarshal([]byte(data), &d) // no paths: not covered
	return at, d.Paths, nil
}

// journeyGreen says a passed staging-journey run other than except was claimed after since.
func journeyGreen(q querier, since, except int64) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM regressions WHERE suite = ? AND status = ? AND claimed_at > ? AND id != ?`,
		pipeline.SuiteJourney, RegPassed, since, except).Scan(&n)
	return n > 0, err
}

// journeyHeld says the qa item's ping to the user waits for a green journey run: its merge is one
// the journey covers and no run claimed after it passed.
func journeyHeld(q querier, it pipeline.Item) (bool, error) {
	if it.Stage != pipeline.QA {
		return false, nil
	}
	at, paths, err := mergeChanged(q, it.ID)
	if err != nil || at == 0 || !pipeline.JourneyCovered(it.Repo, paths) {
		return false, err
	}
	green, err := journeyGreen(q, at, 0)
	return !green, err
}

// JourneyHeld says item id's qa ping to the user waits for a green staging-journey run.
func (s *Store) JourneyHeld(ctx context.Context, id int64) (bool, error) {
	it, err := loadItem(s.r, id)
	if err != nil {
		return false, err
	}
	return journeyHeld(s.r, it)
}

// autoJourney queues a staging-journey run (via auto) once the newest merge it covers since the
// last journey run's claim has settled (pipeline.AutoRegressionSettle: a burst shares one run),
// while a regression runner seen can take it. The caller checked that no run is open.
func (s *Store) autoJourney(tx *sql.Tx, cs claimState, now time.Time) error {
	var last int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(claimed_at), 0) FROM regressions WHERE suite = ?`, pipeline.SuiteJourney).Scan(&last); err != nil {
		return err
	}
	since := max(last, now.Add(-JourneyLookback).UnixNano())
	rows, err := tx.Query(`SELECT e.at, e.data, i.repo FROM events e JOIN items i ON i.id = e.item_id
		WHERE e.kind = 'advanced' AND e.outcome = ? AND e.at > ?`, string(pipeline.Merged), since)
	if err != nil {
		return err
	}
	var newest int64
	for rows.Next() {
		var at int64
		var data, repo string
		if err := rows.Scan(&at, &data, &repo); err != nil {
			rows.Close()
			return err
		}
		var d struct {
			Paths []string `json:"changed_paths"`
		}
		_ = json.Unmarshal([]byte(data), &d)
		if pipeline.JourneyCovered(repo, d.Paths) {
			newest = max(newest, at)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if newest == 0 || now.Sub(time.Unix(0, newest)) < pipeline.AutoRegressionSettle ||
		!pipeline.RegressionTaker(pipeline.SuiteResources(pipeline.SuiteJourney), cs.runners, now) {
		return nil
	}
	_, err = s.queueRegression(tx, "loopd", pipeline.SuiteJourney, "auto")
	return err
}

// journeyResult is what a finished journey run does beyond any run's report (data is its
// regression_done event's): a red run files one item (or names the open one an earlier red run
// filed), a green one lets the qa pings it held through, and a run without google-journey.env
// asks the user once for `loop google-consent`.
func (s *Store) journeyResult(tx *sql.Tx, r Regression, tests []RegressionTest, envMissing bool, data map[string]any) error {
	switch r.Status {
	case RegFailed:
		id, existing, err := s.fileJourneyRun(tx, r, tests)
		if err != nil {
			return err
		}
		data["filed"] = id
		if existing {
			data["filed_existing"] = true
		}
	case RegPassed:
		if err := s.clearJourneyHolds(tx, r); err != nil {
			return err
		}
	}
	if !envMissing {
		return nil
	}
	var asked int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM events WHERE kind = ?`, KindJourneyConsentAsked).Scan(&asked); err != nil || asked > 0 {
		return err
	}
	return s.event(tx, Event{Actor: "loopd", Kind: KindJourneyConsentAsked, Data: map[string]any{"regression": r.ID}})
}

// fileJourneyRun files red run r as one item in jarvis-server (its failures in the ask), or
// returns the open item an earlier red run filed.
func (s *Store) fileJourneyRun(tx *sql.Tx, r Regression, tests []RegressionTest) (int64, bool, error) {
	var open int64
	err := tx.QueryRow(`SELECT ri.item_id FROM regression_items ri JOIN items i ON i.id = ri.item_id
		WHERE ri.test = ? AND i.stage NOT IN ('done', 'closed') ORDER BY ri.item_id DESC LIMIT 1`, journeyKey).Scan(&open)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	if open != 0 {
		return open, true, nil
	}
	repo, err := s.ResolveRepo(pipeline.ServerRepo)
	if err != nil {
		repo = "" // triage picks it
	}
	it, err := pipeline.NewItem(fmt.Sprintf("Staging journey red: regression R%d", r.ID), journeyAsk(r, tests), repo, "P1", "finding", s.clock.Now())
	if err != nil {
		return 0, false, err
	}
	if err := s.insertItem(tx, "loopd", &it); err != nil {
		return 0, false, err
	}
	_, err = tx.Exec(`INSERT INTO regression_items (item_id, test, run_id, n) VALUES (?,?,?,0)`, it.ID, journeyKey, r.ID)
	return it.ID, false, err
}

func journeyAsk(r Regression, tests []RegressionTest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The staging-journey regression R%d", r.ID)
	if r.ServerHead != "" {
		fmt.Fprintf(&b, " (jarvis-server %s)", short12(r.ServerHead))
	}
	b.WriteString(" is red: a household's first hour on a fresh install (scripts/e2e journey) broke.\n")
	if r.Error != "" {
		fmt.Fprintf(&b, "\nSuite error: %s\n", clipText(r.Error, 1000))
	}
	for _, t := range tests {
		if !t.Failed() {
			continue
		}
		fmt.Fprintf(&b, "\n- %s, %s", t.Title, t.Status)
		if t.Error != "" {
			fmt.Fprintf(&b, ": %s", clipText(strings.ReplaceAll(t.Error, "\n", " "), 300))
		}
	}
	fmt.Fprintf(&b, "\n\nThe run's report is on the board: /board/regressions/%d. Find why and fix it (the app, or the journey test when "+
		"it is wrong); `scripts/e2e journey` runs it. Later red runs name this item until it is done.", r.ID)
	return b.String()
}

// clearJourneyHolds records, on each qa item waiting for the user whose ping green run r was the
// first to let through (merged before r's claim, no other green run since), that it was cleared.
func (s *Store) clearJourneyHolds(tx *sql.Tx, r Regression) error {
	if r.ClaimedAt == nil {
		return nil
	}
	rows, err := tx.Query(`SELECT id FROM items WHERE stage = 'qa'`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		it, err := loadItem(tx, id)
		if err != nil {
			return err
		}
		if it.QAUser == "" || it.QAUser == pipeline.QAOrchestrator {
			continue // the user is not asked yet: nothing was held
		}
		at, paths, err := mergeChanged(tx, id)
		if err != nil {
			return err
		}
		if at == 0 || at >= r.ClaimedAt.UnixNano() || !pipeline.JourneyCovered(it.Repo, paths) {
			continue
		}
		if earlier, err := journeyGreen(tx, at, r.ID); err != nil || earlier {
			if err != nil {
				return err
			}
			continue
		}
		if err := s.event(tx, Event{ItemID: id, Actor: "loopd", Kind: KindJourneyCleared,
			Data: map[string]any{"regression": r.ID, "reason": pipeline.QAUserReason(it)}}); err != nil {
			return err
		}
	}
	return nil
}
