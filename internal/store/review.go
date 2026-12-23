// The video review of done items (docs/decisions/2026-12-23-video-review.md).
package store

import (
	"context"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// DoneAt is a done item and when it last reached done.
type DoneAt struct {
	ID int64     `json:"id"`
	At time.Time `json:"at"`
}

// DoneBetween returns the items now in done that last reached done at from <= at < to, oldest
// first (the time is the newest event into done from another stage; events are never pruned).
func (s *Store) DoneBetween(ctx context.Context, from, to time.Time) ([]DoneAt, error) {
	rows, err := s.r.QueryContext(ctx, `SELECT e.item_id, MAX(e.at) AS done_at FROM events e JOIN items i ON i.id = e.item_id
    WHERE i.stage = 'done' AND e.to_stage = 'done' AND e.from_stage <> 'done'
    GROUP BY e.item_id HAVING done_at >= ? AND done_at < ? ORDER BY done_at, e.item_id`,
		from.UnixNano(), to.UnixNano())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []DoneAt{}
	for rows.Next() {
		var da DoneAt
		var atNanos int64
		if err := rows.Scan(&da.ID, &atNanos); err != nil {
			return nil, err
		}
		da.At = fromNanos(atNanos)
		out = append(out, da)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// Why a done item has no video to review.
const (
	NoVideoExpired    = "video expired"
	NoVideoTestOutput = "test output only"
	NoVideoNoQA       = "no QA run"
)

// DayReview is what the review page shows of a done item.
type DayReview struct {
	Video    *Evidence // its newest MP4 whose file is kept (nil: none)
	NoVideo  string    // why there is none ("" with a video)
	Summary  string    // the QA run's summary ("" without a verdict)
	Reviewed bool      // the user's "As expected" (an event of kind reviewed)
	Reopened int64     // the item the user's "Not what I expected" filed (0: none)
}

// ReviewOf reads an item's review from its evidence and events.
func ReviewOf(d Detail) DayReview {
	var r DayReview
	expired := false
	qa := false

	// Walk evidence from last to first
	for i := len(d.Evidence) - 1; i >= 0; i-- {
		ev := d.Evidence[i]
		if ev.ContentType != VideoType {
			continue
		}
		if ev.Expired {
			expired = true
			continue
		}
		r.Video = &d.Evidence[i]
		break
	}

	// Walk events in order
	for _, e := range d.Events {
		if e.Kind == pipeline.KindReviewed {
			r.Reviewed = true
		}
		if e.Kind == "reopened" && e.From == string(pipeline.Done) {
			if n, ok := e.Data["reopen_item"].(float64); ok {
				r.Reopened = int64(n)
			} else if n, ok := e.Data["reopen_item"].(int64); ok {
				r.Reopened = n
			}
		}
		if e.Kind == "advanced" {
			outcome := e.Outcome
			if outcome == string(pipeline.QAPassed) || outcome == string(pipeline.QAReopen) || outcome == string(pipeline.QANeedsUser) {
				qa = true
				if s, ok := e.Data["summary"].(string); ok && s != "" {
					r.Summary = s
				}
			}
		}
	}

	if r.Video != nil {
		r.NoVideo = ""
	} else if expired {
		r.NoVideo = NoVideoExpired
	} else if qa {
		r.NoVideo = NoVideoTestOutput
	} else {
		r.NoVideo = NoVideoNoQA
	}

	return r
}
