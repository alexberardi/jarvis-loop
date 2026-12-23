package store

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

const goalBlueprint = "# Blueprint v3\n\n## Pieces\n\n### 1. Table\n- repo: " + planRepo + "\n\nThe table.\n"

func scenario(title, surface string) pipeline.Scenario {
	return pipeline.Scenario{Title: title, Actors: "Sam", Steps: "Sam opens it", Expect: "it is there", Surface: surface}
}

func TestGoalFromPlanTurnLocksOnApproval(t *testing.T) {
	s, _ := openPlans(t)
	ctx := context.Background()
	var evs []Event
	s.Subscribe(func(e Event) { evs = append(evs, e) })
	p := newPlan(t, s, "Pantry List", "")
	toBlueprint(t, s, p)

	c := claimTurn(t, s, "agent-1")
	if turn := result(t, s, c, pipeline.TurnResult{Reply: "draft", Scenarios: []pipeline.Scenario{scenario("add", "web"), scenario("see", "mobile")}}); turn.Status != pipeline.TurnDone {
		t.Fatalf("turn %+v", turn)
	}
	g, err := s.Goal(ctx, "Pantry List")
	if err != nil || g.Feature != "pantry-list" || g.Status != pipeline.GoalAwaiting || len(g.Scenarios) != 2 || g.PlanID != p.ID || g.Title != "Pantry List" {
		t.Fatalf("goal %+v %v", g, err)
	}
	if n := len(slices.DeleteFunc(slices.Clone(evs), func(e Event) bool { return e.Kind != KindGoalAwaiting })); n != 1 {
		t.Fatalf("%d goal_awaiting events", n)
	}

	// A second draft before approval replaces the list, with no second announcement.
	if _, err := s.PlanMessage(ctx, user, p.ID, "add one"); err != nil {
		t.Fatal(err)
	}
	c = claimTurn(t, s, "agent-1")
	result(t, s, c, pipeline.TurnResult{Reply: "draft 2", Scenarios: []pipeline.Scenario{scenario("add", "web"), scenario("see", "mobile"), scenario("say", "voice")}})
	if g, _ = s.Goal(ctx, "pantry-list"); len(g.Scenarios) != 3 || g.Status != pipeline.GoalAwaiting {
		t.Fatalf("redraft %+v", g)
	}
	if hasEvent(evs[len(evs)-3:], KindGoalAwaiting) {
		t.Fatal("redraft announced again")
	}

	if g, err = s.ApproveGoal(ctx, user, "pantry-list", g.ScenariosSHA[:pipeline.ShortSHA], []int{3}); err != nil || g.Status != pipeline.GoalApproved || g.Scenarios[2].Surface != pipeline.SurfaceManual || g.ApprovedBy != user {
		t.Fatalf("approve %+v %v", g, err)
	}

	// After approval an agent's scenarios are ignored with a note; the turn's blueprint still counts.
	if _, err := s.PlanMessage(ctx, user, p.ID, "again"); err != nil {
		t.Fatal(err)
	}
	c = claimTurn(t, s, "agent-1")
	turn := result(t, s, c, pipeline.TurnResult{Reply: "draft 3", Blueprint: goalBlueprint, Scenarios: []pipeline.Scenario{scenario("only one", "web")}})
	if turn.Status != pipeline.TurnDone || !strings.Contains(turn.Reply, "draft 3\n\n(The scenarios in this turn were not applied: goal pantry-list is approved: only the user changes its scenarios.)") {
		t.Fatalf("turn after approval %+v", turn)
	}
	if g, _ = s.Goal(ctx, "pantry-list"); len(g.Scenarios) != 3 || g.Status != pipeline.GoalApproved {
		t.Fatalf("approved goal changed: %+v", g)
	}
	if d, _ := s.GetPlanDoc(ctx, p.ID, pipeline.DocBlueprint, 0); d.Markdown != goalBlueprint {
		t.Fatalf("the blueprint of the turn was lost: %+v", d)
	}
	last := evs[len(evs)-1]
	if last.Kind != "plan_turn_done" || last.Data["scenarios_ignored"] != "goal pantry-list is approved: only the user changes its scenarios" {
		t.Fatalf("event %+v", last)
	}
}

// A failed draft leaves the plan as it was, but for the session.
func TestGoalDraftWithNoFeatureFailsCleanly(t *testing.T) {
	s, _ := openPlans(t)
	p := newPlan(t, s, "!!!", "")
	c := claimTurn(t, s, "agent-1")
	turn := result(t, s, c, pipeline.TurnResult{Reply: "x", Brief: "a brief", Repos: []string{"alexberardi/jarvis-server"}, SessionID: "sess-p", Scenarios: []pipeline.Scenario{scenario("a", "web")}})
	if turn.Status != pipeline.TurnFailed || !strings.Contains(turn.Error, "no feature name") {
		t.Fatalf("turn %+v", turn)
	}
	d, _ := s.GetPlan(context.Background(), p.ID)
	if d.Plan.ProductSession != "sess-p" || !slices.Equal(d.Plan.Repos, p.Repos) || len(d.Docs) != 0 {
		t.Fatalf("plan after the failed turn %+v docs %+v", d.Plan, d.Docs)
	}
}

func TestGoalChangesAreTheUsersAlone(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	g, err := s.AddScenario(ctx, user, "Alarms", scenario("ring", "web"))
	if err != nil || g.Status != pipeline.GoalDrafting || g.Feature != "alarms" || len(g.Scenarios) != 1 {
		t.Fatalf("add: %+v %v", g, err)
	}
	via := WithVia(ctx, "orchestrator:main")
	steps := "x"
	for _, who := range []struct {
		name  string
		ctx   context.Context
		actor string
	}{
		{"runner", ctx, "runner:devbox"},
		{"orchestrator", ctx, "orchestrator:main"},
		{"slack", ctx, "slack:U1"},
		{"loopd", ctx, "loopd"},
		{"orchestrator acting for the user", via, user},
	} {
		for name, f := range map[string]func() error{
			"approve": func() error { _, err := s.ApproveGoal(who.ctx, who.actor, "alarms", g.ScenariosSHA, nil); return err },
			"edit": func() error {
				_, err := s.EditScenario(who.ctx, who.actor, "alarms", g.ScenariosSHA, 1, pipeline.ScenarioEdit{Steps: &steps})
				return err
			},
			"add":    func() error { _, err := s.AddScenario(who.ctx, who.actor, "alarms", scenario("x", "web")); return err },
			"remove": func() error { _, err := s.RemoveScenario(who.ctx, who.actor, "alarms", g.ScenariosSHA, 1); return err },
			"drop":   func() error { _, err := s.DropGoal(who.ctx, who.actor, "alarms"); return err },
		} {
			if err := f(); code(err) != CodeNotUser {
				t.Errorf("%s %s: %v", who.name, name, err)
			}
		}
	}
	if g, _ = s.Goal(ctx, "alarms"); len(g.Scenarios) != 1 || g.Status != pipeline.GoalDrafting {
		t.Fatalf("goal changed by someone else: %+v", g)
	}

	// The user's own changes, before and after approval; then the counts of the feature's items.
	if _, err := s.ApproveGoal(ctx, user, "alarms", "000000000000", nil); code(err) != pipeline.CodeSHAMismatch {
		t.Fatalf("approve with another list's hash: %v", err)
	}
	if g, err = s.ApproveGoal(ctx, user, "alarms", g.ScenariosSHA, nil); err != nil || g.Status != pipeline.GoalApproved {
		t.Fatalf("approve %+v %v", g, err)
	}
	if g, err = s.EditScenario(ctx, user, "alarms", g.ScenariosSHA, 1, pipeline.ScenarioEdit{Steps: &steps}); err != nil || g.Scenarios[0].Steps != "x" || g.Status != pipeline.GoalApproved {
		t.Fatalf("edit %+v %v", g, err)
	}
	if g, err = s.AddScenario(ctx, user, "alarms", scenario("snooze", "mobile")); err != nil || len(g.Scenarios) != 2 {
		t.Fatalf("add %+v %v", g, err)
	}
	if g, err = s.RemoveScenario(ctx, user, "alarms", g.ScenariosSHA, 1); err != nil || len(g.Scenarios) != 1 || g.Scenarios[0].Title != "snooze" {
		t.Fatalf("remove %+v %v", g, err)
	}
	for _, f := range []string{"alarms", "other"} {
		if _, err := s.AddItem(ctx, user, NewItem{Title: "piece of " + f, Feature: f}); err != nil {
			t.Fatal(err)
		}
	}
	if g, _ = s.Goal(ctx, "alarms"); g.Total != 1 || g.Done != 0 || g.Items[0].Title != "piece of alarms" {
		t.Fatalf("items %+v", g)
	}
	snap, err := s.OrchSnapshot(ctx)
	if err != nil || len(snap.Goals) != 1 || snap.Goals[0] != (OrchSnapGoal{Feature: "alarms", Title: "alarms", Status: "approved", Scenarios: 1, ItemsTotal: 1}) {
		t.Fatalf("snapshot goals %+v %v", snap.Goals, err)
	}
	if _, err := s.EditScenario(ctx, user, "nope", g.ScenariosSHA, 1, pipeline.ScenarioEdit{Steps: &steps}); code(err) != CodeNotFound {
		t.Fatalf("edit of no goal: %v", err)
	}
	if g, err = s.DropGoal(ctx, user, "alarms"); err != nil || g.Status != pipeline.GoalDropped {
		t.Fatalf("drop %+v %v", g, err)
	}
	if list, _ := s.Goals(ctx, true); len(list) != 0 {
		t.Fatalf("open goals %+v", list)
	}
	if list, _ := s.Goals(ctx, false); len(list) != 1 {
		t.Fatalf("all goals %+v", list)
	}
}
