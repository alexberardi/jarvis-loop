package store

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

func TestRequestStatus(t *testing.T) {
	closed := time.Now()
	f := Request{Feature: "lights"}
	S := func(s ...pipeline.Stage) []pipeline.Stage { return s }
	for _, tc := range []struct {
		name   string
		r      Request
		stages []pipeline.Stage
		want   string
	}{
		{"no feature", Request{}, nil, RequestHeard},
		{"closed wins", Request{Feature: "lights", ClosedAt: &closed}, S(pipeline.Build), RequestClosed},
		{"closed with no feature", Request{ClosedAt: &closed}, nil, RequestClosed},
		{"feature, no items yet", f, nil, RequestPlanned},
		{"items in triage", f, S(pipeline.Triage, pipeline.NeedsYou), RequestPlanned},
		{"one in build", f, S(pipeline.Triage, pipeline.Build), RequestBuilding},
		{"one held", f, S(pipeline.Held), RequestBuilding},
		{"one in qa", f, S(pipeline.QA, pipeline.Done), RequestBuilding},
		{"some done, some not started", f, S(pipeline.Done, pipeline.Triage), RequestBuilding},
		{"all done", f, S(pipeline.Done, pipeline.Done), RequestDone},
		{"done plus a dropped one", f, S(pipeline.Done, pipeline.Closed), RequestDone},
		{"only dropped ones", f, S(pipeline.Closed), RequestPlanned},
	} {
		if got := RequestStatus(tc.r, tc.stages); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestRequests(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	var kinds []Event
	s.Subscribe(func(e Event) { kinds = append(kinds, e) })

	if _, err := s.AddRequest(ctx, "collaborator:sam", "sam@example.com", "  "); err == nil {
		t.Fatal("empty request accepted")
	}
	if _, err := s.AddRequest(ctx, "collaborator:sam", "sam@example.com", strings.Repeat("x", MaxRequestText+1)); err == nil {
		t.Fatal("long request accepted")
	}
	r1, err := s.AddRequest(ctx, "collaborator:Sam", "Sam@Example.com", "  Turn the porch light on at sunset  ")
	if err != nil || r1.Text != "Turn the porch light on at sunset" || r1.Status != RequestHeard || r1.ID == 0 {
		t.Fatalf("%+v %v", r1, err)
	}
	if raw, _ := json.Marshal(r1); strings.Contains(string(raw), "@") || !strings.Contains(string(raw), `"by":"Sam"`) || !strings.Contains(string(raw), `"text_untrusted"`) {
		t.Fatalf("JSON holds the email or the plain text field: %s", raw)
	}
	if len(kinds) != 1 || kinds[0].Actor != "collaborator:Sam" || kinds[0].Kind != KindRequest || kinds[0].ItemID != 0 || kinds[0].Data["name"] != "Sam" ||
		strings.Contains(kinds[0].Data["text"].(string), "@") {
		t.Fatalf("event %+v", kinds)
	}
	r2, _ := s.AddRequest(ctx, user, user, "a dark mode")

	mine, err := s.Requests(ctx, "sam@example.com", false)
	if err != nil || len(mine) != 1 || mine[0].ID != r1.ID {
		t.Fatalf("sam's: %+v %v", mine, err)
	}
	if all, _ := s.Requests(ctx, "", false); len(all) != 2 {
		t.Fatalf("all: %+v", all)
	}

	r1, err = s.SetRequestFeature(ctx, r1.ID, "Porch Light")
	if err != nil || r1.Feature != "porch-light" || r1.Status != RequestPlanned {
		t.Fatalf("feature: %+v %v", r1, err)
	}
	if _, err := s.SetRequestFeature(ctx, r1.ID, "!!!"); err == nil {
		t.Fatal("bad feature accepted")
	}
	it, err := s.AddItem(ctx, user, NewItem{Title: "porch light", Feature: "porch-light"})
	if err != nil {
		t.Fatal(err)
	}
	set := func(stage pipeline.Stage) {
		if _, err := s.w.Exec(`UPDATE items SET stage = ? WHERE id = ?`, string(stage), it.ID); err != nil {
			t.Fatal(err)
		}
	}
	set(pipeline.Build)
	if r, _ := s.Request(ctx, r1.ID); r.Status != RequestBuilding {
		t.Fatalf("building: %+v", r)
	}
	set(pipeline.Done)
	if r, _ := s.Request(ctx, r1.ID); r.Status != RequestDone {
		t.Fatalf("done: %+v", r)
	}

	r2, err = s.CloseRequest(ctx, r2.ID, "already there: Settings, Theme")
	if err != nil || r2.Status != RequestClosed || r2.CloseNote != "already there: Settings, Theme" || r2.ClosedAt == nil {
		t.Fatalf("close: %+v %v", r2, err)
	}
	if _, err := s.CloseRequest(ctx, r2.ID, "again"); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("closed twice: %v", err)
	}
	if _, err := s.SetRequestFeature(ctx, r2.ID, "x"); err == nil {
		t.Fatal("feature on a closed request")
	}
	if _, err := s.CloseRequest(ctx, 99, ""); err == nil || !strings.Contains(err.Error(), "no request 99") {
		t.Fatalf("missing: %v", err)
	}
	if open, _ := s.Requests(ctx, "", true); len(open) != 1 || open[0].ID != r1.ID {
		t.Fatalf("open: %+v", open)
	}
	snap, err := s.OrchSnapshot(ctx)
	if err != nil || len(snap.Requests) != 1 || snap.Requests[0].By != "Sam" || snap.Requests[0].Status != RequestDone ||
		snap.Requests[0].Feature != "porch-light" {
		t.Fatalf("snapshot: %+v %v", snap.Requests, err)
	}
}

func TestDisplayName(t *testing.T) {
	for in, want := range map[string]string{"sam@example.com": "sam", "user:alex": "alex", "bob": "bob"} {
		if got := DisplayName(in); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}
