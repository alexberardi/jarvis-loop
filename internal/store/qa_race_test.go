package store

import (
	"context"
	"database/sql"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// #54: when a qa item leaves qa by another path than its QA run (a proof, the user's Verified or
// Reopen), the QA run's lease ends at once (superseded) and its heartbeat tells it to stop.
func TestQALeaseEndsWhenItemLeavesQA(t *testing.T) {
	passed := map[string]any{"results": []any{map[string]any{"check": 0, "state": "passed", "evidence": "exit 0"}}}
	failed := map[string]any{"results": []any{map[string]any{"check": 0, "state": "failed", "evidence": "exit 1"}}}
	for _, tc := range []struct {
		name  string
		leave func(s *Store, id int64) error
		twice bool // leave once before the QA claim, a recheck later
	}{
		{"proof verified", func(s *Store, id int64) error {
			_, err := s.ProofChecked(context.Background(), runner, id, passed)
			return err
		}, false},
		// A command reopens on its second failure in a row: the first is before the claim.
		{"proof reopened", func(s *Store, id int64) error {
			_, err := s.ProofChecked(context.Background(), runner, id, failed)
			return err
		}, true},
		{"user verified", func(s *Store, id int64) error {
			_, err := s.Verified(context.Background(), user, id, "Verified button")
			return err
		}, false},
		{"user reopened", func(s *Store, id int64) error {
			_, _, err := s.Reopen(context.Background(), user, id, "still broken")
			return err
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, clk := open(t)
			ctx := context.Background()
			it := proofQA(t, s, `[{"kind":"command","run":"scripts/check"}]`)
			if tc.twice {
				if err := tc.leave(s, it.ID); err != nil {
					t.Fatal(err)
				}
				clk.Advance(pipeline.ProofRecheck)
			}
			c := qaClaim(t, s)
			if c == nil || c.Item.ID != it.ID {
				t.Fatalf("qa claim: %+v", c)
			}
			if err := tc.leave(s, it.ID); err != nil {
				t.Fatal(err)
			}
			var n int
			var reason string
			_ = s.tx(ctx, func(tx *sql.Tx) error {
				_ = tx.QueryRow(`SELECT end_reason FROM leases WHERE id = ?`, c.Lease.ID).Scan(&reason)
				return tx.QueryRow(`SELECT COUNT(*) FROM leases WHERE item_id = ? AND ended_at IS NULL`, it.ID).Scan(&n)
			})
			if n != 0 || reason != "superseded" {
				t.Fatalf("live leases %d, end reason %q", n, reason)
			}
			if stop, err := s.Heartbeat(ctx, runner, c.Lease.ID, ""); err != nil || !stop {
				t.Fatalf("heartbeat: stop %v err %v", stop, err)
			}
			d, err := s.GetItem(ctx, it.ID)
			if err != nil {
				t.Fatal(err)
			}
			var last *Event
			for i := range d.Events {
				if d.Events[i].From == string(pipeline.QA) {
					last = &d.Events[i]
				}
			}
			if last == nil {
				t.Fatal("no event out of qa")
			}
			if last.Data["lease"] != c.Lease.ID {
				t.Fatalf("event %s data %v: no lease", last.Kind, last.Data)
			}
		})
	}
}
