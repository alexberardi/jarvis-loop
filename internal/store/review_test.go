package store

import (
	"context"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)


func TestDoneBetween(t *testing.T) {
	s, clk := open(t)
	ctx := context.Background()
	
	// Use toMerged to get an item in 'done' stage.
	// toMerged advances the clock and returns the item.
	a := toMerged(t, s, runner, nil, nil)
	t1 := clk.Now()
	
	clk.Advance(time.Hour)
	b := toMerged(t, s, runner, nil, nil)
	t2 := clk.Now()
	
	// Add an item that is still open.
	add(t, s, "still open", "")

	// Case 1: DoneBetween(t1.Add(-time.Minute), t2.Add(time.Minute)) -> IDs [a, b], got[0].At == t1
	// Note: toMerged might advance the clock. Let's check.
	// If toMerged advances clock, t1 and t2 will be the 'at' times of the events.
	
	res, err := s.DoneBetween(ctx, t1.Add(-time.Minute), t2.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 {
		t.Fatalf("want 2 items, got %d", len(res))
	}
	if !res[0].At.Equal(t1) {
		t.Errorf("want first item at %v, got %v", t1, res[0].At)
	}

	// Case 2: DoneBetween(t1, t2) -> [a] (inclusive, exclusive)
	res, err = s.DoneBetween(ctx, t1, t2)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 {
		t.Fatalf("want 1 item, got %d", len(res))
	}
	if res[0].ID != a.ID {
		t.Errorf("want item %d, got %d", a.ID, res[0].ID)
	}

	// Case 3: DoneBetween(t2, t2.Add(time.Minute)) -> [b]
	res, err = s.DoneBetween(ctx, t2, t2.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 {
		t.Fatalf("want 1 item, got %d", len(res))
	}
	if res[0].ID != b.ID {
		t.Errorf("want item %d, got %d", b.ID, res[0].ID)
	}

	// Case 4: DoneBetween(t2.Add(time.Minute), t2.Add(time.Hour)) -> empty, not nil
	res, err = s.DoneBetween(ctx, t2.Add(time.Minute), t2.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || len(res) != 0 {
		t.Fatalf("want empty slice, got %v", res)
	}
}

func TestReviewOf(t *testing.T) {
	tests := []struct {
		name     string
		evidence []Evidence
		events   []Event
		want     DayReview
	}{
		{
			name: "video and summary",
			evidence: []Evidence{
				{N: 1, ContentType: "text/plain"},
				{N: 2, ContentType: VideoType},
			},
			events: []Event{
				{Kind: "advanced", Outcome: string(pipeline.QAPassed), Data: map[string]any{"summary": "works"}},
			},
			want: DayReview{
				Video:   &Evidence{N: 2, ContentType: VideoType},
				NoVideo: "",
				Summary: "works",
			},
		},
		{
			name: "video expired",
			evidence: []Evidence{
				{N: 1, ContentType: VideoType, Expired: true},
			},
			events: []Event{
				{Kind: "advanced", Outcome: string(pipeline.QAPassed), Data: map[string]any{"summary": "works"}},
			},
			want: DayReview{
				Video:   nil,
				NoVideo: NoVideoExpired,
				Summary: "works",
			},
		},
		{
			name: "test output only",
			evidence: []Evidence{
				{N: 1, ContentType: "text/plain"},
			},
			events: []Event{
				{Kind: "advanced", Outcome: string(pipeline.QAPassed), Data: map[string]any{"summary": "works"}},
			},
			want: DayReview{
				Video:   nil,
				NoVideo: NoVideoTestOutput,
				Summary: "works",
			},
		},
		{
			name: "no QA run",
			evidence: []Evidence{
				{N: 1, ContentType: "text/plain"},
			},
			events: []Event{},
			want: DayReview{
				Video:   nil,
				NoVideo: NoVideoNoQA,
				Summary: "",
			},
		},
		{
			name: "reviewed",
			evidence: []Evidence{
				{N: 1, ContentType: VideoType},
			},
			events: []Event{
				{Kind: pipeline.KindReviewed},
			},
			want: DayReview{
				Video:    &Evidence{N: 1, ContentType: VideoType},
				NoVideo:  "",
				Reviewed: true,
			},
		},
		{
			name: "reopened",
			evidence: []Evidence{
				{N: 1, ContentType: VideoType},
			},
			events: []Event{
				{Kind: "reopened", From: string(pipeline.Done), Data: map[string]any{"reopen_item": float64(9)}},
			},
			want: DayReview{
				Video:    &Evidence{N: 1, ContentType: VideoType},
				NoVideo:  "",
				Reopened: 9,
			},
		},
		{
			name: "reopened from qa (not from done)",
			evidence: []Evidence{
				{N: 1, ContentType: VideoType},
			},
			events: []Event{
				{Kind: "reopened", From: "qa", Data: map[string]any{"reopen_item": float64(9)}},
			},
			want: DayReview{
				Video:    &Evidence{N: 1, ContentType: VideoType},
				NoVideo:  "",
				Reopened: 0,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := Detail{
				Evidence: tt.evidence,
				Events:   tt.events,
			}
			got := ReviewOf(d)
			if got.Reviewed != tt.want.Reviewed {
				t.Errorf("Reviewed: got %v, want %v", got.Reviewed, tt.want.Reviewed)
			}
			if got.Reopened != tt.want.Reopened {
				t.Errorf("Reopened: got %v, want %v", got.Reopened, tt.want.Reopened)
			}
			if got.Summary != tt.want.Summary {
				t.Errorf("Summary: got %q, want %q", got.Summary, tt.want.Summary)
			}
			if got.NoVideo != tt.want.NoVideo {
				t.Errorf("NoVideo: got %q, want %q", got.NoVideo, tt.want.NoVideo)
			}
			if tt.want.Video != nil {
				if got.Video == nil {
					t.Fatal("want video, got nil")
				}
				if got.Video.N != tt.want.Video.N || got.Video.ContentType != tt.want.Video.ContentType {
					t.Errorf("Video: got %+v, want %+v", got.Video, tt.want.Video)
				}
			} else if got.Video != nil {
				t.Errorf("want nil video, got %+v", got.Video)
			}
		})
	}
}
