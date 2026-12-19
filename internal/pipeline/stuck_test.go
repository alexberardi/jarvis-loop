package pipeline

import (
	"testing"
	"time"
)

func TestStuckLevel(t *testing.T) {
	since := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		stage Stage
		after time.Duration
		want  int
	}{
		{Build, 89 * time.Minute, 0},
		{Build, 90 * time.Minute, 1},
		{Build, 179 * time.Minute, 1},
		{Build, 180 * time.Minute, 2},
		{Review, 30 * time.Minute, 1},
		{Land, 44 * time.Minute, 0},
		{Triage, time.Hour, 2},
		{NeedsYou, 48 * time.Hour, 0}, // the user's stages are not stuck, they wait
		{QA, 48 * time.Hour, 0},
	}
	for _, c := range cases {
		if got := StuckLevel(c.stage, since, since.Add(c.after)); got != c.want {
			t.Errorf("%s after %s = %d, want %d", c.stage, c.after, got, c.want)
		}
	}
	if StuckLevel(Build, time.Time{}, since) != 0 {
		t.Error("an unknown entry time counted as stuck")
	}
}
