package store

import (
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// KindInfraSeen is an event on an infra item: an item's run hit its cause (data item, error).
const KindInfraSeen = "infra_seen"

// infraWait parks a run failure of class (pipeline.InfraClass) on the infra item for its cause
// instead of sending the item to needs_you: the open one with the cause's title, or a new P1 in
// the loop's repo, in needs_you for the operator. ok is false when tr applies as it is.
func (s *Store) infraWait(tx *sql.Tx, actor string, before pipeline.Item, tr pipeline.Transition, class, msg string, now time.Time) (pipeline.Transition, bool, error) {
	runner := strings.TrimPrefix(actor, "runner:")
	title := pipeline.InfraTitle(class, runner, msg)
	seen := map[string]any{"item": before.ID, "class": class, "error": clipText(msg, 1200)}
	var id int64
	err := tx.QueryRow(`SELECT id FROM items WHERE source = ? AND title = ? AND stage NOT IN ('done','closed') ORDER BY id LIMIT 1`,
		pipeline.SourceInfra, title).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		q := pipeline.InfraQuestion(class, runner, msg, before.ID)
		it, err := pipeline.NewItem(title, q, s.loopRepoSlug(), "P1", pipeline.SourceInfra, now)
		if err != nil {
			return tr, false, err
		}
		// The operator's from the start: in needs_you with the hand step; an answer sends it to build.
		it.Stage = pipeline.NeedsYou
		if err := s.insertItem(tx, actor, &it); err != nil {
			return tr, false, err
		}
		it.ReturnStage, it.Question = pipeline.Build, q
		if err := saveItem(tx, it); err != nil {
			return tr, false, err
		}
		id = it.ID
	case err != nil:
		return tr, false, err
	}
	if err := s.event(tx, Event{ItemID: id, Actor: actor, Kind: KindInfraSeen, Data: seen}); err != nil {
		return tr, false, err
	}
	stages, err := dependencyStages(tx, []pipeline.Item{{DependsOn: append(slices.Clone(before.DependsOn), id)}})
	if err != nil {
		return tr, false, err
	}
	out, ok := pipeline.ApplyInfraWait(tr, before, id, class, stages, now)
	return out, ok, nil
}

// audience is "operator" for the operator's items, "" for the user's.
func audience(it pipeline.Item) string {
	if pipeline.Operator(it) {
		return "operator"
	}
	return ""
}

// infraClosed is an infra item closed by the operator (its cause handled, or gone): the items
// waiting on it stop depending on it and go back to their stage once nothing else holds them. A
// cause that is not gone fails their next run again, onto a new infra item.
func (s *Store) infraClosed(tx *sql.Tx, dep int64) error {
	rows, err := tx.Query(`SELECT `+itemCols+` FROM items WHERE ',' || depends_on || ',' LIKE ? ORDER BY id`,
		"%,"+strconv.FormatInt(dep, 10)+",%")
	if err != nil {
		return err
	}
	var deps []pipeline.Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			rows.Close()
			return err
		}
		deps = append(deps, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	now := s.clock.Now()
	for _, it := range deps {
		it.DependsOn = slices.DeleteFunc(slices.Clone(it.DependsOn), func(d int64) bool { return d == dep })
		it.UpdatedAt = now
		if err := saveItem(tx, it); err != nil {
			return err
		}
		if err := s.event(tx, Event{ItemID: it.ID, Actor: "loopd", Kind: pipeline.KindUnlinked, From: string(it.Stage), To: string(it.Stage),
			Data: map[string]any{"after": dep, "note": "infra #" + strconv.FormatInt(dep, 10) + " closed: its cause is handled"}}); err != nil {
			return err
		}
	}
	return s.releaseWaiting(tx, now)
}
