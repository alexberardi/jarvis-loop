package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// Goals (pipeline/goals.go, docs/decisions/2026-12-23-goals-and-scenarios.md): one per feature.
// A plan turn's scenarios draft it (draftGoal); the user approves and changes it (goalauth.go says
// who may).

// Goal events, none on an item. KindGoalAwaiting is a goal reaching awaiting_approval: the bot
// posts it in #loop.
const (
	KindGoalAwaiting = "goal_awaiting"
	KindGoalApproved = "goal_approved"
	KindGoalChanged  = "goal_changed"
	KindGoalDropped  = "goal_dropped"
)

// GoalItem is an item of a goal's feature.
type GoalItem struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Stage string `json:"stage"`
}

// GoalView is a goal with its feature's items (dropped ones left out) and how many are done.
type GoalView struct {
	pipeline.Goal
	Items []GoalItem `json:"items"`
	Done  int        `json:"items_done"`
	Total int        `json:"items_total"`
	// ScenariosSHA names the list (pipeline.ScenariosSHA): the user's approval and edits give it.
	ScenariosSHA string `json:"scenarios_sha256"`
}

const goalCols = `feature, title, status, plan_id, scenarios, created_at, updated_at, COALESCE(approved_at, 0), approved_by, user_edited`

func scanGoal(row scanner) (pipeline.Goal, error) {
	var g pipeline.Goal
	var sc string
	var created, updated, approved int64
	if err := row.Scan(&g.Feature, &g.Title, &g.Status, &g.PlanID, &sc, &created, &updated, &approved, &g.ApprovedBy, &g.UserEdited); err != nil {
		return g, err
	}
	if err := json.Unmarshal([]byte(sc), &g.Scenarios); err != nil {
		return g, err
	}
	g.CreatedAt, g.UpdatedAt, g.ApprovedAt = fromNanos(created), fromNanos(updated), nanosPtr(approved)
	return g, nil
}

// loadGoal is the feature's goal, or nil.
func loadGoal(q interface {
	QueryRow(string, ...any) *sql.Row
}, feature string) (*pipeline.Goal, error) {
	g, err := scanGoal(q.QueryRow(`SELECT `+goalCols+` FROM goals WHERE feature = ?`, feature))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &g, nil
}

func saveGoal(tx *sql.Tx, g pipeline.Goal) error {
	sc, err := json.Marshal(g.Scenarios)
	if err != nil {
		return err
	}
	var approved any
	if g.ApprovedAt != nil {
		approved = g.ApprovedAt.UnixNano()
	}
	_, err = tx.Exec(`INSERT INTO goals (feature, title, status, plan_id, scenarios, created_at, updated_at, approved_at, approved_by, user_edited)
		VALUES (?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(feature) DO UPDATE SET title = excluded.title, status = excluded.status, plan_id = excluded.plan_id,
		scenarios = excluded.scenarios, updated_at = excluded.updated_at, approved_at = excluded.approved_at, approved_by = excluded.approved_by,
		user_edited = excluded.user_edited`,
		g.Feature, g.Title, string(g.Status), g.PlanID, string(sc), g.CreatedAt.UnixNano(), g.UpdatedAt.UnixNano(), approved, g.ApprovedBy, g.UserEdited)
	return err
}

// draftGoal applies a plan turn's scenarios to the plan's feature's goal (pipeline.ApplyGoalDraft:
// refused, code goal_locked, once the user approved it or changed it by hand), as actor (the
// runner).
func (s *Store) draftGoal(tx *sql.Tx, actor string, p pipeline.Plan, list []pipeline.Scenario, now time.Time) error {
	feature := pipeline.FeatureSlug(p.Title)
	have, err := loadGoal(tx, feature)
	if err != nil {
		return err
	}
	g, awaiting, err := pipeline.ApplyGoalDraft(have, feature, p.Title, p.ID, list, now)
	if err != nil {
		return err
	}
	if err := saveGoal(tx, g); err != nil {
		return err
	}
	kind := KindGoalChanged
	if awaiting {
		kind = KindGoalAwaiting
	}
	// No PlanID on the event: the bot's plan threads are not where a goal is announced.
	return s.event(tx, Event{Actor: actor, Kind: kind,
		Data: map[string]any{"feature": feature, "plan": p.ID, "scenarios": len(g.Scenarios), "status": string(g.Status)}})
}

// Goals lists every goal with its items, newest first; open leaves out done and dropped ones.
func (s *Store) Goals(ctx context.Context, open bool) ([]GoalView, error) {
	q := `SELECT ` + goalCols + ` FROM goals`
	if open {
		q += ` WHERE status NOT IN ('done','dropped')`
	}
	rows, err := s.r.QueryContext(ctx, q+` ORDER BY created_at DESC, feature`)
	if err != nil {
		return nil, err
	}
	var goals []pipeline.Goal
	for rows.Next() {
		g, err := scanGoal(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		goals = append(goals, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]GoalView, 0, len(goals))
	for _, g := range goals {
		v, err := s.goalView(ctx, g)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Goal is one feature's goal (the name is normalized as a feature).
func (s *Store) Goal(ctx context.Context, feature string) (GoalView, error) {
	f, err := pipeline.ParseFeature(feature)
	if err != nil {
		return GoalView{}, err
	}
	g, err := loadGoal(s.r, f)
	if err != nil {
		return GoalView{}, err
	}
	if g == nil {
		return GoalView{}, errf(CodeNotFound, "no goal for feature %q", f)
	}
	return s.goalView(ctx, *g)
}

func (s *Store) goalView(ctx context.Context, g pipeline.Goal) (GoalView, error) {
	v := GoalView{Goal: g, Items: []GoalItem{}, ScenariosSHA: pipeline.ScenariosSHA(g.Scenarios)}
	rows, err := s.r.QueryContext(ctx, `SELECT id, title, stage FROM items WHERE feature = ? AND stage != ? ORDER BY id`, g.Feature, string(pipeline.Closed))
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var it GoalItem
		if err := rows.Scan(&it.ID, &it.Title, &it.Stage); err != nil {
			return v, err
		}
		v.Items = append(v.Items, it)
		if it.Stage == string(pipeline.Done) {
			v.Done++
		}
	}
	v.Total = len(v.Items)
	return v, rows.Err()
}

// changeGoal is one of the user's changes to a goal (goalUser checks who), recorded as kind.
// create: a feature with no goal gets an empty one in drafting first (the user adding the first
// scenario by hand).
func (s *Store) changeGoal(ctx context.Context, actor, feature, kind string, create bool, apply func(pipeline.Goal, time.Time) (pipeline.Goal, error)) (GoalView, error) {
	if err := goalUser(ctx, actor); err != nil {
		return GoalView{}, err
	}
	f, err := pipeline.ParseFeature(feature)
	if err != nil {
		return GoalView{}, err
	}
	if f == "" {
		return GoalView{}, errf(pipeline.CodeMissingField, "name the goal's feature")
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		now := s.clock.Now()
		have, err := loadGoal(tx, f)
		if err != nil {
			return err
		}
		if have == nil && !create {
			return errf(CodeNotFound, "no goal for feature %q", f)
		}
		if have == nil {
			have = &pipeline.Goal{Feature: f, Title: f, Status: pipeline.GoalDrafting, Scenarios: []pipeline.Scenario{}, CreatedAt: now}
		}
		g, err := apply(*have, now)
		if err != nil {
			return err
		}
		if err := saveGoal(tx, g); err != nil {
			return err
		}
		return s.event(tx, Event{Actor: actor, Kind: kind,
			Data: map[string]any{"feature": f, "scenarios": len(g.Scenarios), "status": string(g.Status)}})
	})
	if err != nil {
		return GoalView{}, err
	}
	return s.Goal(ctx, f)
}

// ApproveGoal approves the goal's scenarios, the list named by sha, making the numbers in manual
// manual.
func (s *Store) ApproveGoal(ctx context.Context, actor, feature, sha string, manual []int) (GoalView, error) {
	return s.changeGoal(ctx, actor, feature, KindGoalApproved, false, func(g pipeline.Goal, now time.Time) (pipeline.Goal, error) {
		return pipeline.ApplyGoalApprove(g, sha, manual, actor, now)
	})
}

// EditScenario changes scenario n of the goal's list named by sha.
func (s *Store) EditScenario(ctx context.Context, actor, feature, sha string, n int, e pipeline.ScenarioEdit) (GoalView, error) {
	return s.changeGoal(ctx, actor, feature, KindGoalChanged, false, func(g pipeline.Goal, now time.Time) (pipeline.Goal, error) {
		return pipeline.ApplyGoalEdit(g, sha, n, e, now)
	})
}

// AddScenario adds a scenario at the end of the goal's list (a new goal, drafting, if the feature
// has none).
func (s *Store) AddScenario(ctx context.Context, actor, feature string, sc pipeline.Scenario) (GoalView, error) {
	return s.changeGoal(ctx, actor, feature, KindGoalChanged, true, func(g pipeline.Goal, now time.Time) (pipeline.Goal, error) {
		return pipeline.ApplyGoalAdd(g, sc, now)
	})
}

// RemoveScenario removes scenario n of the goal's list named by sha.
func (s *Store) RemoveScenario(ctx context.Context, actor, feature, sha string, n int) (GoalView, error) {
	return s.changeGoal(ctx, actor, feature, KindGoalChanged, false, func(g pipeline.Goal, now time.Time) (pipeline.Goal, error) {
		return pipeline.ApplyGoalRemove(g, sha, n, now)
	})
}

// DropGoal drops the goal.
func (s *Store) DropGoal(ctx context.Context, actor, feature string) (GoalView, error) {
	return s.changeGoal(ctx, actor, feature, KindGoalDropped, false, pipeline.ApplyGoalDrop)
}
