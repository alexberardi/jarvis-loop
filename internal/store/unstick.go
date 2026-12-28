package store

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// Self-unstick (item #25, pipeline/unstick.go): the orchestrator's own low-risk fixes for a stall,
// each recorded with data.unstuck (the thread says "Unstuck: …"), and the stall watchdog.

// KindUnmoved is the watchdog's note that an open item had no event for pipeline.UnmovedAfter:
// once per stall (data.since, the item's last move), with an orchestrator turn.
const KindUnmoved = "unmoved"

// OrchResources narrows an unservable item's resources to what a live runner offers
// (pipeline.CheckNarrowResources): the #14 case. The flag goes with the old resources.
func (s *Store) OrchResources(ctx context.Context, actor string, id int64, resources []string, reason string) (pipeline.Item, error) {
	return s.orch(ctx, actor, id, "resources", reason, func(tx *sql.Tx, it pipeline.Item, _ []Event) (pipeline.Transition, error) {
		runners, err := runnersSeen(tx)
		if err != nil {
			return pipeline.Transition{}, err
		}
		want := make([]string, 0, len(resources))
		for _, r := range resources {
			if r = strings.TrimSpace(r); r != "" {
				want = append(want, r)
			}
		}
		if err := pipeline.CheckNarrowResources(it, want, runners, s.clock.Now()); err != nil {
			return pipeline.Transition{}, err
		}
		raw := strings.Join(want, ",")
		if raw == "" {
			raw = "none"
		}
		tr, err := pipeline.ApplyResources(it, raw)
		if err != nil {
			return tr, err
		}
		if _, err := tx.Exec(`DELETE FROM unservable WHERE item_id = ?`, id); err != nil {
			return tr, err
		}
		tr.Data["unstuck"] = true
		return tr, nil
	})
}

// OrchKeep answers keep for an item whose dependency (or waited-on PR) was closed
// (pipeline.ApplyKeep): it goes back to its stage, first linked after the open item after when
// that is not 0 (the closed one's replacement).
func (s *Store) OrchKeep(ctx context.Context, actor string, id, after int64, reason string) (pipeline.Item, error) {
	return s.orch(ctx, actor, id, "keep", reason, func(tx *sql.Tx, it pipeline.Item, evs []Event) (pipeline.Transition, error) {
		e, _ := lastNeedsYou(evs)
		if _, err := pipeline.ApplyKeep(it, e.Kind, reason); err != nil {
			return pipeline.Transition{}, err
		}
		if after != 0 {
			var err error
			if it, err = linkAfter(tx, it, after); err != nil {
				return pipeline.Transition{}, err
			}
		}
		tr, err := pipeline.ApplyKeep(it, e.Kind, reason)
		if err != nil {
			return tr, err
		}
		tr.Data["unstuck"] = true
		if after != 0 {
			tr.Data["after"] = after
		}
		return tr, nil
	})
}

// OrchRebuild sends an item that waits on a verify failure or a red CI back to build, when the
// orchestrator judged the cause a red main or a runner setup fault (pipeline.CheckUnstickRebuild):
// once per head.
func (s *Store) OrchRebuild(ctx context.Context, actor string, id int64, cause, reason string) (pipeline.Item, error) {
	return s.orch(ctx, actor, id, "rebuild", reason, func(_ *sql.Tx, it pipeline.Item, evs []Event) (pipeline.Transition, error) {
		var outcome pipeline.Outcome
		if e, ok := lastNeedsYou(evs); ok {
			outcome = pipeline.Outcome(e.Outcome)
		}
		var rebuilt []string
		for _, e := range evs {
			if e.Kind == "rebuild" && strings.HasPrefix(e.Actor, orchPrefix) {
				rebuilt = append(rebuilt, str(e.Data, "head_sha"))
			}
		}
		if err := pipeline.CheckUnstickRebuild(it, cause, outcome, rebuilt); err != nil {
			return pipeline.Transition{}, err
		}
		tr, err := pipeline.ApplyRebuild(it, pipeline.UnstickRebuildNotes(cause, reason), false)
		if err != nil {
			return tr, err
		}
		tr.Data["unstuck"], tr.Data["cause"], tr.Data["head_sha"] = true, cause, it.HeadSHA
		return tr, nil
	})
}

// unmovedSince is each open item the watchdog judges stalled at now, with when it last moved: its
// newest event other than the orchestrator's bookkeeping, the watchdog's and stuck detector's notes
// and refusals (else its creation), UnmovedAfter ago or more. Left out: the loop stopped, an item a
// run holds or that is parked (not_before), a qa item awaiting a person (not one awaiting the
// orchestrator, #41), and an item waiting on an
// open blocker (an item or a PR: the blocker is judged instead). A dependency that is closed never
// releases its item, so that one is stalled.
func (s *Store) unmovedSince(q querier, now time.Time) (map[int64]time.Time, error) {
	ctl, err := s.loadControl(q)
	if err != nil || ctl.Stopped {
		return nil, err
	}
	rows, err := q.Query(`SELECT ` + itemCols + ` FROM items WHERE stage NOT IN ('done','closed')
		AND id NOT IN (SELECT item_id FROM leases WHERE ended_at IS NULL AND item_id IS NOT NULL)`)
	if err != nil {
		return nil, err
	}
	var open []pipeline.Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		open = append(open, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(open) == 0 {
		return nil, err
	}
	moved := map[int64]time.Time{}
	rows, err = q.Query(`SELECT item_id, MAX(at) FROM events WHERE item_id IN (SELECT id FROM items WHERE stage NOT IN ('done','closed'))
		AND kind NOT LIKE 'orchestrat%' AND kind NOT IN (?, ?, 'refused')
		AND NOT (kind = 'proof_checked' AND COALESCE(json_extract(data, '$.changed'), 0) = 0) GROUP BY item_id`, KindUnmoved, KindStuck)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, at int64
		if err := rows.Scan(&id, &at); err != nil {
			rows.Close()
			return nil, err
		}
		moved[id] = fromNanos(at)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	deps, err := dependencyStages(q, open)
	if err != nil {
		return nil, err
	}
	out := map[int64]time.Time{}
	for _, it := range open {
		if it.NotBefore.After(now) || len(pipeline.OpenWaitPRs(it)) > 0 {
			continue
		}
		if it.Stage == pipeline.QA {
			// The user's, or the QA agent's (its own 6 h unclaimed timer): not stalled.
			if g, _ := pipeline.QAStanding(it); g == pipeline.QANeedsYou || g == pipeline.QAAgent {
				continue
			}
		}
		blocked := false
		for _, d := range waitingOn(it, deps) {
			blocked = blocked || deps[d] != pipeline.Closed
		}
		if blocked {
			continue
		}
		since := later(moved[it.ID], it.CreatedAt)
		if pipeline.Unmoved(since, now) {
			out[it.ID] = since
		}
	}
	return out, nil
}

// orchUnmoved is the stall watchdog: each stalled item (unmovedSince) gets one unmoved event and
// one orchestrator look per stall. The orchestrator fixes it or escalates once with the cause and
// the exact fix (skills/orchestrator/SKILL.md): that escalation is the user's one ping.
func (s *Store) orchUnmoved(tx *sql.Tx, now time.Time) error {
	stalled, err := s.unmovedSince(tx, now)
	if err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(stalled)) {
		since := stalled[id]
		var seen int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM events WHERE item_id = ? AND kind = ? AND json_extract(data, '$.since') = ?`,
			id, KindUnmoved, since.UnixNano()).Scan(&seen); err != nil {
			return err
		}
		if seen > 0 {
			continue
		}
		it, err := loadItem(tx, id)
		if err != nil {
			return err
		}
		h := pipeline.UnmovedHours(since, now)
		if err := s.event(tx, Event{ItemID: id, Actor: "loopd", Kind: KindUnmoved, From: string(it.Stage), To: string(it.Stage),
			Data: map[string]any{"since": since.UnixNano(), "hours": h}}); err != nil {
			return err
		}
		if err := s.queueOrch(tx, pipeline.Trigger{Reason: pipeline.TriggerUnmoved, ItemID: id,
			Text: string(it.Stage) + ", unmoved for " + strconv.Itoa(h) + "h", At: now}); err != nil {
			return err
		}
	}
	return nil
}
