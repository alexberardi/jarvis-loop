package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// KindStuck is loopd's note that an item stayed in its stage past pipeline.StuckAfter: once per
// stage entry (data since), with an orchestrator turn.
const KindStuck = "stuck"

// Stuck is what the snapshot (and the brief) says about a stuck item.
type Stuck struct {
	// Level 1 is the orchestrator's; 2 is long stuck, in the user's brief.
	Level int `json:"level"`
	// Since is when the item entered its stage, or became servable (dependencies merged) after that.
	Since time.Time `json:"since"`
	// LastError is the newest error recorded on the item in this stage ("" none).
	LastError string `json:"last_error,omitempty"`
	// Tried is what happened in the stage, counted: runs, automatic retries, orchestrator retries,
	// answers, expired leases.
	Tried string `json:"tried,omitempty"`
}

// stageSince is when the item entered its current stage, and the id of the event that moved it
// there: the newest event into it from another stage, else its creation (event 0).
func stageSince(q querier, it pipeline.Item) (time.Time, int64, error) {
	var at, id int64
	err := q.QueryRow(`SELECT at, id FROM events WHERE item_id = ? AND to_stage = ? AND from_stage != to_stage
		ORDER BY id DESC LIMIT 1`, it.ID, string(it.Stage)).Scan(&at, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return it.CreatedAt, 0, nil
	}
	if err != nil {
		return time.Time{}, 0, err
	}
	return fromNanos(at), id, nil
}

// readySince is when the item last became servable: the newest of its dependencies entering qa or
// done (pipeline.DependencyMet) and its unservable flag clearing; zero when neither happened. The
// stuck and idle clocks run from the later of it and the stage entry, so waiting on a dependency
// does not count as being stuck (#51).
func readySince(q querier, it pipeline.Item) (time.Time, error) {
	args := []any{it.ID, KindServable}
	in := ""
	for _, d := range it.DependsOn {
		in += ",?"
		args = append(args, d)
	}
	query := `SELECT MAX(at) FROM events WHERE (item_id = ? AND kind = ?)`
	if in != "" {
		query += ` OR (item_id IN (` + in[1:] + `) AND to_stage IN ('qa','done') AND from_stage NOT IN ('qa','done'))`
	}
	var at sql.NullInt64
	if err := q.QueryRow(query, args...).Scan(&at); err != nil || !at.Valid {
		return time.Time{}, err
	}
	return fromNanos(at.Int64), nil
}

// stuckInfo is the item's Stuck at now, or nil when it is not stuck: it has been run in its stage
// at least once and is still there past the stage's limit.
func stuckInfo(q querier, it pipeline.Item, now time.Time) (*Stuck, error) {
	if !it.Stage.IsWork() {
		return nil, nil
	}
	since, entered, err := stageSince(q, it)
	if err != nil {
		return nil, err
	}
	ready, err := readySince(q, it)
	if err != nil {
		return nil, err
	}
	since = later(since, ready)
	level := pipeline.StuckLevel(it.Stage, since, now)
	if level == 0 {
		return nil, nil
	}
	st := &Stuck{Level: level, Since: since}
	var lastErr sql.NullString
	err = q.QueryRow(`SELECT json_extract(data, '$.error') FROM events WHERE item_id = ? AND id > ?
		AND json_extract(data, '$.error') IS NOT NULL ORDER BY id DESC LIMIT 1`, it.ID, entered).Scan(&lastErr)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	st.LastError = lastErr.String
	rows, err := q.Query(`SELECT kind, COUNT(*) FROM events WHERE item_id = ? AND id > ?
		AND kind IN ('claimed', ?, 'retried', 'answered', 'lease_expired') GROUP BY kind`, it.ID, entered, pipeline.KindAutoRetried)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	n := map[string]int{}
	for rows.Next() {
		var k string
		var c int
		if err := rows.Scan(&k, &c); err != nil {
			return nil, err
		}
		n[k] = c
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if n["claimed"] == 0 {
		// Never run in this stage: it waits in the queue, which the idle trigger and the runway cover.
		return nil, nil
	}
	var tried []string
	for _, k := range []struct{ kind, one string }{{"claimed", "run"}, {pipeline.KindAutoRetried, "automatic retry"},
		{"retried", "orchestrator retry"}, {"answered", "answer"}, {"lease_expired", "expired lease"}} {
		if c := n[k.kind]; c > 0 {
			word := k.one
			if c > 1 {
				word = plural(word)
			}
			tried = append(tried, fmt.Sprintf("%d %s", c, word))
		}
	}
	st.Tried = strings.Join(tried, ", ")
	return st, nil
}

func plural(w string) string {
	if strings.HasSuffix(w, "y") {
		return strings.TrimSuffix(w, "y") + "ies"
	}
	return w + "s"
}

// orchStuck gives each stuck item an orchestrator turn, once per stage entry (or dependency merge). An item waiting on
// its dependencies, or flagged as needing a resource no runner has, is blocked, not stuck.
func (s *Store) orchStuck(tx *sql.Tx, now time.Time) error {
	rows, err := tx.Query(`SELECT ` + itemCols + ` FROM items WHERE stage IN ('triage','build','review','land')`)
	if err != nil {
		return err
	}
	var open []pipeline.Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			rows.Close()
			return err
		}
		open = append(open, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	deps, err := dependencyStages(tx, open)
	if err != nil {
		return err
	}
	flagged, err := unservableMissing(tx)
	if err != nil {
		return err
	}
	for _, it := range open {
		if len(waitingOn(it, deps)) > 0 || flagged[it.ID] != nil {
			continue
		}
		st, err := stuckInfo(tx, it, now)
		if err != nil || st == nil {
			if err != nil {
				return err
			}
			continue
		}
		var seen int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM events WHERE item_id = ? AND kind = ? AND json_extract(data, '$.since') = ?`,
			it.ID, KindStuck, st.Since.UnixNano()).Scan(&seen); err != nil {
			return err
		}
		if seen > 0 {
			continue
		}
		if err := s.event(tx, Event{ItemID: it.ID, Actor: "loopd", Kind: KindStuck, From: string(it.Stage), To: string(it.Stage),
			Data: map[string]any{"since": st.Since.UnixNano(), "tried": st.Tried, "last_error": clipText(st.LastError, 300)}}); err != nil {
			return err
		}
		if err := s.queueOrch(tx, pipeline.Trigger{Reason: pipeline.TriggerStuck, ItemID: it.ID, Text: string(it.Stage), At: now}); err != nil {
			return err
		}
	}
	return nil
}
