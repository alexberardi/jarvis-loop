package store

import (
	"context"
	"database/sql"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// RunnerDraining is a runner that claims nothing new and waits for its live runs before a
// restart (docs/decisions/2026-10-18-runner-reload-drain.md).
const RunnerDraining = "draining"

// RunnerUpgrading is a runner that holds its claims until its live runs end, to swap in a new
// build and then drain (runner.Upgrade).
const RunnerUpgrading = "upgrading"

// RunnerState is a runner that said it is in a state other than working.
type RunnerState struct {
	Name  string
	State string
	Since time.Time
}

// SetRunnerState records what runnerName says it is doing: RunnerDraining, RunnerUpgrading, or
// "" (working). Its
// next claim clears it too, so a runner that restarted is no longer shown draining.
func (s *Store) SetRunnerState(ctx context.Context, runnerName, state string) error {
	if state != "" && state != RunnerDraining && state != RunnerUpgrading {
		return &pipeline.Error{Code: pipeline.CodeInvalidField, Message: "state must be \"draining\", \"upgrading\" or \"\", got " + strconv.Quote(state)}
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		now := s.clock.Now().UnixNano()
		_, err := tx.Exec(`INSERT INTO runners (name, capabilities, last_seen, state, state_at) VALUES (?, '', ?, ?, ?)
			ON CONFLICT (name) DO UPDATE SET last_seen = excluded.last_seen, state = excluded.state, state_at = excluded.state_at`,
			runnerName, now, state, now)
		return err
	})
}

// RunnerStates are the runners in a state other than working, by name.
func (s *Store) RunnerStates(ctx context.Context) ([]RunnerState, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT name, state, state_at FROM runners WHERE state != '' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunnerState
	for rows.Next() {
		var r RunnerState
		var at int64
		if err := rows.Scan(&r.Name, &r.State, &at); err != nil {
			return nil, err
		}
		r.Since = fromNanos(at)
		out = append(out, r)
	}
	return out, rows.Err()
}

// KindLoopFailed is a deploy of loopd or a runner's self-upgrade that failed twice
// (docs/decisions/2026-12-23-loop-deploys-itself.md), on no item: data.what ("deploy" or
// "upgrade"), data.step (the step that failed) and data.revision. The bot posts it as one line.
const KindLoopFailed = "loop_failed"

var (
	loopFailedWhat = map[string]bool{"deploy": true, "upgrade": true}
	revisionRe     = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
)

// LoopFailed records that runnerName saw the loop's deploy or its own upgrade fail twice at step.
func (s *Store) LoopFailed(ctx context.Context, runnerName, what, step, revision string) error {
	step = strings.TrimSpace(step)
	switch {
	case !loopFailedWhat[what]:
		return &pipeline.Error{Code: pipeline.CodeInvalidField, Message: "what must be \"deploy\" or \"upgrade\", got " + strconv.Quote(what)}
	case step == "" || len(step) > 100 || strings.ContainsAny(step, "\n\r"):
		return &pipeline.Error{Code: pipeline.CodeInvalidField, Message: "step must be one line of at most 100 bytes"}
	case !revisionRe.MatchString(revision):
		return &pipeline.Error{Code: pipeline.CodeInvalidField, Message: "revision must be a commit sha"}
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if what == "deploy" { // one loop-deploy run, however many runners report it
			var seen int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE kind = ?
				AND json_extract(data, '$.what') = 'deploy' AND json_extract(data, '$.revision') = ?`,
				KindLoopFailed, revision).Scan(&seen); err != nil || seen > 0 {
				return err
			}
		}
		return s.event(tx, Event{Actor: "runner:" + runnerName, Kind: KindLoopFailed,
			Data: map[string]any{"what": what, "step": step, "revision": revision}})
	})
}
