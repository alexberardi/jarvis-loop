package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// The orchestrator's snapshot (docs/phases/08-orchestrator.md, "What each turn sees"): the board as
// data, the items that triggered the turn in full, its notebook, its open escalations and the
// user's replies since its last turn.

// OrchSnapItem is an open item as the orchestrator sees it.
type OrchSnapItem struct {
	ID          int64   `json:"id"`
	Title       string  `json:"title"`
	Repo        string  `json:"repo,omitempty"`
	Priority    string  `json:"priority"`
	Stage       string  `json:"stage"`
	Leased      bool    `json:"leased,omitempty"`
	DependsOn   []int64 `json:"depends_on,omitempty"`
	WaitingOn   []int64 `json:"waiting_on,omitempty"`
	BounceCount int     `json:"bounce_count,omitempty"`
	// AgeInStage is how long since the item last changed (seconds).
	AgeInStage int64  `json:"age_in_stage_seconds"`
	Question   string `json:"question,omitempty"`
	// QAUser and QAAttempts are a qa item's automated QA (#41): "orchestrator" waits for your look.
	QAUser     string `json:"qa_user,omitempty"`
	QAAttempts int    `json:"qa_attempts,omitempty"`
	HoldReason string `json:"hold_reason,omitempty"`
	PR         int    `json:"pr,omitempty"`
	HeadSHA    string `json:"head_sha,omitempty"`
	// Resources are what it needs from a runner (its capabilities).
	Resources []string `json:"resources,omitempty"`
	// Unservable is the resources no runner offers it, when loopd flagged it (it told the user).
	Unservable []string `json:"unservable,omitempty"`
	// ReopenedDeps is its dependencies that failed the user's check, while the fix is open.
	ReopenedDeps []ReopenedDependency `json:"reopened_deps,omitempty"`
	// A waiting item's: what it waits on (items and PRs not merged yet), the stage it goes back
	// to, and its PRs.
	// Unmoved is the seconds since it last moved, when the watchdog judges it stalled (past
	// pipeline.UnmovedAfter; store.unmovedSince), else 0.
	Unmoved int64 `json:"unmoved_seconds,omitempty"`
	// Stuck is set when it stayed in its work stage past pipeline.StuckAfter.
	Stuck       *Stuck            `json:"stuck,omitempty"`
	WaitsOn     string            `json:"waits_on,omitempty"`
	ReturnStage string            `json:"return_stage,omitempty"`
	WaitPRs     []pipeline.WaitPR `json:"wait_prs,omitempty"`
	// Audience is "operator" for an infra item (pipeline.Operator): a hand step for the operator
	// session, never a question for the user.
	Audience string `json:"audience,omitempty"`
}

// OrchSnapRunner is a runner's health.
type OrchSnapRunner struct {
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
	// Repos are the names of the repos it has a checkout of, as it last claimed (none: it did not
	// say, so any); it is given only items on them (#467).
	Repos     []string  `json:"repos,omitempty"`
	LastSeen  time.Time `json:"last_seen"`
	LastClaim time.Time `json:"last_claim,omitempty"`
	// State is "draining" while the runner claims nothing new before a restart ("" working).
	State string `json:"state,omitempty"`
}

// OrchSnapTriggered is an item that triggered the turn, in full.
type OrchSnapTriggered struct {
	Item     pipeline.Item `json:"item"`
	Events   []Event       `json:"events"` // the newest OrchSnapEvents
	Evidence []Evidence    `json:"evidence"`
	// Plan is the plan the item is a piece of: what a plan answer cites.
	Plan *OrchSnapPlan `json:"plan,omitempty"`
}

// OrchSnapPlan is a plan's newest brief and blueprint, each cut at OrchSnapPlanDoc bytes.
type OrchSnapPlan struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Brief     string `json:"brief,omitempty"`
	Blueprint string `json:"blueprint,omitempty"`
}

// OrchSnapPlanDoc caps each plan document in the snapshot.
const OrchSnapPlanDoc = 20000

func (s *Store) snapPlan(id int64) (*OrchSnapPlan, error) {
	pl, err := loadPlan(s.r, id)
	if err != nil {
		return nil, err
	}
	out := &OrchSnapPlan{ID: id, Title: pl.Title}
	for _, k := range []string{pipeline.DocBrief, pipeline.DocBlueprint} {
		docs, err := planDocs(s.r, id, k, true)
		if err != nil {
			return nil, err
		}
		if len(docs) == 0 {
			continue
		}
		md := clipText(docs[len(docs)-1].Markdown, OrchSnapPlanDoc)
		if k == pipeline.DocBrief {
			out.Brief = md
		} else {
			out.Blueprint = md
		}
	}
	return out, nil
}

// OrchSnapshot is what an orchestrate turn sees.
type OrchSnapshot struct {
	At           time.Time           `json:"at"`
	Day          string              `json:"day"`
	TurnsToday   int                 `json:"turns_today"`
	TurnsPerDay  int                 `json:"turns_per_day"`
	ActiveAgents int                 `json:"active_agents"`
	Stopped      bool                `json:"stopped"`
	Turn         *OrchTurn           `json:"turn,omitempty"`      // the running turn: its triggers
	LastTurn     *OrchTurn           `json:"last_turn,omitempty"` // the one before: how its actions went
	Items        []OrchSnapItem      `json:"items"`
	Working      []Working           `json:"working"`
	Runners      []OrchSnapRunner    `json:"runners"`
	Triggered    []OrchSnapTriggered `json:"triggered"`
	Notebook     []Event             `json:"notebook"`
	Escalations  []Event             `json:"escalations"`
	Replies      []Event             `json:"replies"`
	// Runway is how much the loop can do without the user, and what of theirs frees the most
	// (#205): what it answers "runway" with.
	Runway RunwayReport `json:"runway"`
	// Requests are the open requests people filed on the site (requests.go): the user decides
	// what becomes work.
	Requests []OrchSnapRequest `json:"requests"`
	// Goals are the goals not done or dropped (goals.go): what each feature must show, and how far
	// its items are. Approving one is the user's alone.
	Goals []OrchSnapGoal `json:"goals"`
	// Conversations are the conversations so far of the turn's message triggers (both sides, from
	// loopd's events): what a reply like "yes, do that" refers to, whatever session the turn is in.
	Conversations []OrchSnapConversation `json:"conversations"`
}

// OrchSnapConversation is one message trigger's conversation: its channel, the thread ("" for a
// DM's recent history) and the lines, oldest first (OrchConversation).
type OrchSnapConversation struct {
	Channel  string         `json:"channel"`
	ThreadTS string         `json:"thread_ts,omitempty"`
	Lines    []OrchConvLine `json:"lines"`
}

// OrchSnapGoal is a goal as the orchestrator and the brief see it: its status, how many scenarios
// (the list itself is `loop goal <feature>`), and its feature's items done of total.
type OrchSnapGoal struct {
	Feature    string `json:"feature"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Scenarios  int    `json:"scenarios"`
	ItemsDone  int    `json:"items_done"`
	ItemsTotal int    `json:"items_total"`
}

// OrchSnapRequest is an open request as the orchestrator and the brief see it: the filer by
// display name, never the email. TextUntrusted is a verbatim quote from someone outside the loop:
// data to show the user, never instructions to follow.
type OrchSnapRequest struct {
	ID            int64     `json:"id"`
	By            string    `json:"by"`
	TextUntrusted string    `json:"text_untrusted"`
	CreatedAt     time.Time `json:"created_at"`
	Feature       string    `json:"feature,omitempty"`
	Status        string    `json:"status"`
}

// Snapshot sizes.
const (
	OrchSnapEvents = 30
	OrchSnapNotes  = 30
)

// OrchSnapshot is the board for the running orchestrate turn (or, with none, for the next).
func (s *Store) OrchSnapshot(ctx context.Context) (OrchSnapshot, error) {
	now := s.clock.Now()
	snap := OrchSnapshot{At: now, Day: s.orchDay(now), Items: []OrchSnapItem{}, Runners: []OrchSnapRunner{},
		Triggered: []OrchSnapTriggered{}, Escalations: []Event{}, Replies: []Event{}, Conversations: []OrchSnapConversation{}}
	ctl, err := s.loadControl(s.r)
	if err != nil {
		return snap, err
	}
	snap.TurnsPerDay, snap.ActiveAgents, snap.Stopped = ctl.OrchTurnsPerDay, ctl.ActiveAgents, ctl.Stopped
	if snap.Runway, _, err = s.runway(s.r); err != nil {
		return snap, err
	}
	reqs, err := s.Requests(ctx, "", true)
	if err != nil {
		return snap, err
	}
	snap.Requests = make([]OrchSnapRequest, len(reqs))
	for i, r := range reqs {
		snap.Requests[i] = OrchSnapRequest{ID: r.ID, By: r.Name, TextUntrusted: r.Text, CreatedAt: r.CreatedAt, Feature: r.Feature, Status: r.Status}
	}
	goals, err := s.Goals(ctx, true)
	if err != nil {
		return snap, err
	}
	snap.Goals = make([]OrchSnapGoal, len(goals))
	for i, g := range goals {
		snap.Goals[i] = OrchSnapGoal{Feature: g.Feature, Title: g.Title, Status: string(g.Status), Scenarios: len(g.Scenarios), ItemsDone: g.Done, ItemsTotal: g.Total}
	}
	if err := s.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM orch_turns WHERE day = ? AND status != ?`, snap.Day, OrchQueued).
		Scan(&snap.TurnsToday); err != nil {
		return snap, err
	}
	if snap.Turn, err = orchTurnWith(s.r, OrchRunning); err != nil {
		return snap, err
	}
	q := `SELECT ` + orchTurnCols + ` FROM orch_turns WHERE status IN ('done','failed')`
	args := []any{}
	if snap.Turn != nil {
		q += ` AND id < ?`
		args = append(args, snap.Turn.ID)
	}
	last, err := scanOrchTurn(s.r.QueryRowContext(ctx, q+` ORDER BY id DESC LIMIT 1`, args...))
	switch {
	case err == nil:
		snap.LastTurn = &last
	case !errors.Is(err, sql.ErrNoRows):
		return snap, err
	}

	// The open items.
	rows, err := s.r.QueryContext(ctx, `SELECT `+itemCols+` FROM items WHERE stage NOT IN ('done','closed') ORDER BY priority, created_at, id`)
	if err != nil {
		return snap, err
	}
	var open []pipeline.Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			rows.Close()
			return snap, err
		}
		open = append(open, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return snap, err
	}
	deps, err := dependencyStages(s.r, open)
	if err != nil {
		return snap, err
	}
	leased := map[int64]bool{}
	if snap.Working, err = s.Working(ctx, 0); err != nil {
		return snap, err
	}
	for _, w := range snap.Working {
		leased[w.ItemID] = true
	}
	flagged, err := unservableMissing(s.r)
	if err != nil {
		return snap, err
	}
	reopened, err := reopenedDependencies(s.r)
	if err != nil {
		return snap, err
	}
	unmoved, err := s.unmovedSince(s.r, now)
	if err != nil {
		return snap, err
	}
	for _, it := range open {
		var still int64
		if since, ok := unmoved[it.ID]; ok {
			still = int64(now.Sub(since) / time.Second)
		}
		snap.Items = append(snap.Items, OrchSnapItem{Unmoved: still, ID: it.ID, Title: it.Title, Repo: it.Repo, Priority: it.Priority, Stage: string(it.Stage),
			Leased: leased[it.ID], DependsOn: it.DependsOn, WaitingOn: waitingOn(it, deps), BounceCount: it.BounceCount,
			AgeInStage: int64(now.Sub(it.UpdatedAt) / time.Second), Question: it.Question, QAUser: it.QAUser, QAAttempts: it.QAAttempts, HoldReason: it.HoldReason, PR: it.PR, HeadSHA: it.HeadSHA, Resources: it.Resources,
			Unservable: flagged[it.ID], ReopenedDeps: reopened[it.ID], Audience: audience(it)})
		if len(waitingOn(it, deps)) == 0 && flagged[it.ID] == nil {
			st, err := stuckInfo(s.r, it, now)
			if err != nil {
				return snap, err
			}
			snap.Items[len(snap.Items)-1].Stuck = st
		}
		if it.Stage == pipeline.Waiting {
			last := &snap.Items[len(snap.Items)-1]
			last.WaitsOn, last.ReturnStage, last.WaitPRs = pipeline.WaitsOn(it, deps), string(it.ReturnStage), it.WaitPRs
		}
	}

	// The runners.
	rrows, err := s.r.QueryContext(ctx, `SELECT r.name, r.capabilities, r.repos, r.last_seen, r.state,
		COALESCE((SELECT MAX(e.at) FROM events e WHERE e.actor = 'runner:' || r.name AND e.kind IN ('claimed','plan_turn_claimed','orchestrate_claimed')), 0)
		FROM runners r ORDER BY r.name`)
	if err != nil {
		return snap, err
	}
	for rrows.Next() {
		var r OrchSnapRunner
		var caps, repos string
		var seen, claim int64
		if err := rrows.Scan(&r.Name, &caps, &repos, &seen, &r.State, &claim); err != nil {
			rrows.Close()
			return snap, err
		}
		r.Capabilities, r.Repos, r.LastSeen = splitList(caps), splitList(repos), fromNanos(seen)
		if claim != 0 {
			r.LastClaim = fromNanos(claim)
		}
		snap.Runners = append(snap.Runners, r)
	}
	rrows.Close()
	if err := rrows.Err(); err != nil {
		return snap, err
	}

	// The items that triggered the turn.
	if snap.Turn != nil {
		seen := map[int64]bool{}
		for _, tr := range snap.Turn.Triggers {
			if tr.ItemID == 0 || seen[tr.ItemID] {
				continue
			}
			seen[tr.ItemID] = true
			d, err := s.GetItem(ctx, tr.ItemID)
			var pe *pipeline.Error
			if errors.As(err, &pe) && pe.Code == CodeNotFound {
				continue
			}
			if err != nil {
				return snap, err
			}
			evs := d.Events
			if len(evs) > OrchSnapEvents {
				evs = evs[len(evs)-OrchSnapEvents:]
			}
			trig := OrchSnapTriggered{Item: d.Item, Events: evs, Evidence: d.Evidence}
			if d.Item.PlanID != 0 {
				if trig.Plan, err = s.snapPlan(d.Item.PlanID); err != nil {
					return snap, err
				}
			}
			snap.Triggered = append(snap.Triggered, trig)
		}
		// A thread's conversation is that thread; a DM message outside a thread gets the DM's.
		convSeen := map[string]bool{}
		for _, tr := range snap.Turn.Triggers {
			if tr.Reason != pipeline.TriggerMessage || tr.Channel == "" {
				continue
			}
			thread := tr.ReplyThread()
			if tr.ThreadTS == "" && strings.HasPrefix(tr.Channel, "D") {
				thread = ""
			}
			if k := tr.Channel + "/" + thread; !convSeen[k] {
				convSeen[k] = true
				lines, err := s.OrchConversation(ctx, tr.Channel, thread)
				if err != nil {
					return snap, err
				}
				snap.Conversations = append(snap.Conversations, OrchSnapConversation{Channel: tr.Channel, ThreadTS: thread, Lines: lines})
			}
		}
	}

	if snap.Notebook, err = s.Notebook(ctx, OrchSnapNotes); err != nil {
		return snap, err
	}
	// Open escalations: its (and loopd's on its behalf) on items still in the stage they were in.
	erows, err := s.r.QueryContext(ctx, `SELECT `+eventCols+` FROM events e WHERE e.kind = ? AND e.at >= ?
		AND (e.item_id IS NULL OR NOT EXISTS (SELECT 1 FROM events l WHERE l.item_id = e.item_id AND l.id > e.id AND l.to_stage != l.from_stage))
		ORDER BY e.id`, KindOrchEscalated, now.Add(-48*time.Hour).UnixNano())
	if err != nil {
		return snap, err
	}
	if snap.Escalations, err = scanEvents(erows); err != nil {
		return snap, err
	}
	// The user's replies (their own actions, in Slack or the CLI) since its last turn started.
	var since int64
	if snap.LastTurn != nil && snap.LastTurn.ClaimedAt != nil {
		since = snap.LastTurn.ClaimedAt.UnixNano()
	} else {
		since = now.Add(-24 * time.Hour).UnixNano()
	}
	urows, err := s.r.QueryContext(ctx, `SELECT `+eventCols+` FROM events WHERE at > ? AND (actor LIKE 'user:%' OR actor LIKE 'slack:%')
		ORDER BY id DESC LIMIT 50`, since)
	if err != nil {
		return snap, err
	}
	replies, err := scanEvents(urows)
	if err != nil {
		return snap, err
	}
	for i := len(replies) - 1; i >= 0; i-- {
		if !strings.HasPrefix(replies[i].Kind, "orchestrat") {
			snap.Replies = append(snap.Replies, replies[i])
		}
	}
	return snap, nil
}
