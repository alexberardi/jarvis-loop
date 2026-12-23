package api

import (
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
	"github.com/alexberardi/jarvis-loop/internal/store"
)

func TestGoalRoutes(t *testing.T) {
	e := newEnv(t)
	sc := map[string]any{"title": "ring", "actors": "Sam", "steps": "Sam sets one", "expect": "it rings", "surface": "web"}
	var g store.GoalView
	e.do(userTok, "POST", "/goals/Alarms/scenarios", sc, 200, &g)
	if g.Feature != "alarms" || g.Status != pipeline.GoalDrafting || len(g.Scenarios) != 1 {
		t.Fatalf("%+v", g)
	}
	// Every change is the user's token's: a runner and the orchestrator are refused at the route.
	for _, tok := range []string{runnerTok, orchTok} {
		e.refused(tok, "POST", "/goals/alarms/approve", map[string]any{}, 403, CodeForbidden)
		e.refused(tok, "POST", "/goals/alarms/scenarios", sc, 403, CodeForbidden)
		e.refused(tok, "PATCH", "/goals/alarms/scenarios/1", map[string]any{"steps": "x"}, 403, CodeForbidden)
		e.refused(tok, "DELETE", "/goals/alarms/scenarios/1", nil, 403, CodeForbidden)
		e.refused(tok, "POST", "/goals/alarms/drop", map[string]any{}, 403, CodeForbidden)
		e.do(tok, "GET", "/goals/alarms", nil, 200, &g)
	}
	e.refused(userTok, "POST", "/goals/alarms/scenarios", map[string]any{"title": "x", "actors": "a", "steps": "s", "expect": "e", "surface": "manual"}, 400, pipeline.CodeInvalidField)
	e.refused(userTok, "PATCH", "/goals/alarms/scenarios/x", map[string]any{}, 400, "bad_request")
	e.refused(userTok, "GET", "/goals/nope", nil, 404, store.CodeNotFound)
	e.do(userTok, "POST", "/goals/alarms/approve", map[string]any{"manual": []int{1}}, 200, &g)
	if g.Status != pipeline.GoalApproved || g.Scenarios[0].Surface != "manual" {
		t.Fatalf("%+v", g)
	}
	e.do(userTok, "PATCH", "/goals/alarms/scenarios/1", map[string]any{"surface": "mobile"}, 200, &g)
	e.do(userTok, "DELETE", "/goals/alarms/scenarios/1", nil, 200, &g)
	e.do(userTok, "POST", "/goals/alarms/drop", map[string]any{}, 200, &g)
	e.refused(userTok, "POST", "/goals/alarms/drop", map[string]any{}, 409, pipeline.CodeGoalLocked)
	var list []store.GoalView
	e.do(orchTok, "GET", "/goals?all=1", nil, 200, &list)
	if len(list) != 1 {
		t.Fatalf("%+v", list)
	}
}
