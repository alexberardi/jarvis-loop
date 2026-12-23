package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// KindRedMainSeen is an event on a runner's red-main finding: another item hit the same failure.
const KindRedMainSeen = "red_main_seen"

// runnerRed files the P1 finding for a pr_opened whose verify failed on main too
// (pipeline.FieldFailsOnMain), or, when one for the same repo, runner and tests is open, records
// the sighting on it. It returns the finding's id and whether it was reused. It freezes nothing.
func (s *Store) runnerRed(tx *sql.Tx, actor string, culprit pipeline.Item, fields map[string]string, now time.Time) (int64, bool, error) {
	tests := strings.Split(fields[pipeline.FieldFailsOnMain], ", ")
	runner := strings.TrimPrefix(actor, "runner:")
	title := pipeline.RunnerRedTitle(culprit.Repo, runner, tests)
	sha := fields[pipeline.FieldFailsOnMainSHA]
	seen := map[string]any{"item": culprit.ID, "base_sha": sha, "steps": fields[pipeline.FieldFailsOnMainSteps], "log": fields[pipeline.FieldFailsOnMainLog]}
	var id int64
	err := tx.QueryRow(`SELECT id FROM items WHERE repo = ? AND source = 'finding' AND title = ? AND stage NOT IN ('done','closed') ORDER BY id LIMIT 1`,
		culprit.Repo, title).Scan(&id)
	switch {
	case err == nil:
		return id, true, s.event(tx, Event{ItemID: id, Actor: actor, Kind: KindRedMainSeen, Data: seen})
	case !errors.Is(err, sql.ErrNoRows):
		return 0, false, err
	}
	ask := pipeline.RunnerRedAsk(culprit.Repo, runner, fields[pipeline.FieldFailsOnMainSteps], strings.Join(tests, ", "), sha, culprit.ID, fields[pipeline.FieldFailsOnMainLog])
	it, err := pipeline.NewItem(title, ask, culprit.Repo, "P1", "finding", now)
	if err != nil {
		return 0, false, err
	}
	if err := s.insertItem(tx, actor, &it); err != nil {
		return 0, false, err
	}
	return it.ID, false, s.event(tx, Event{ItemID: it.ID, Actor: actor, Kind: KindRedMainSeen, Data: seen})
}
