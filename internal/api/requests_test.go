package api

import (
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/store"
)

func TestRequestRoutes(t *testing.T) {
	e := newEnv(t)
	var r store.Request
	e.do(userTok, "POST", "/requests", map[string]any{"text": "a dark mode"}, 201, &r)
	if r.By != "user:alex" || r.Status != store.RequestHeard {
		t.Fatalf("%+v", r)
	}
	e.refused(userTok, "POST", "/requests", map[string]any{"text": ""}, 400, "missing_field")
	// Only the user files and settles; the orchestrator reads; a runner does neither.
	for _, tok := range []string{runnerTok, orchTok} {
		e.refused(tok, "POST", "/requests", map[string]any{"text": "x"}, 403, CodeForbidden)
		e.refused(tok, "POST", "/requests/1/feature", map[string]any{"feature": "x"}, 403, CodeForbidden)
		e.refused(tok, "POST", "/requests/1/close", map[string]any{"note": "x"}, 403, CodeForbidden)
	}
	e.refused(runnerTok, "GET", "/requests", nil, 403, CodeForbidden)
	var list []store.Request
	e.do(orchTok, "GET", "/requests", nil, 200, &list)
	if len(list) != 1 {
		t.Fatalf("%+v", list)
	}

	e.do(userTok, "POST", "/requests/1/feature", map[string]any{"feature": "Dark Mode"}, 200, &r)
	if r.Feature != "dark-mode" || r.Status != store.RequestPlanned {
		t.Fatalf("%+v", r)
	}
	e.refused(userTok, "POST", "/requests/1/feature", map[string]any{"feature": "!!"}, 400, "invalid_field")
	e.refused(userTok, "POST", "/requests/9/close", map[string]any{}, 404, store.CodeNotFound)
	e.do(userTok, "POST", "/requests/1/close", map[string]any{"note": "not now"}, 200, &r)
	if r.Status != store.RequestClosed || r.CloseNote != "not now" {
		t.Fatalf("%+v", r)
	}
	e.refused(userTok, "POST", "/requests/1/close", map[string]any{}, 409, store.CodeRequestClosed)
	e.do(userTok, "GET", "/requests", nil, 200, &list)
	if len(list) != 0 {
		t.Fatalf("open: %+v", list)
	}
	e.do(userTok, "GET", "/requests?all=1", nil, 200, &list)
	if len(list) != 1 {
		t.Fatalf("all: %+v", list)
	}
}
