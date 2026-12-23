package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

const planRepo = "alexberardi/jarvis-loop"

const blueprint3 = `# Blueprint

## Pieces

### 1. Tables
- repo: alexberardi/jarvis-loop
- builder: qwen
- depends on: none

The migration.

### 2. Store
- builder: claude
- depends on: 1

The store.

### 3. API
- depends on: 1

The routes.
`

const blueprintCycle = "## Pieces\n### 1. A\n- depends on: 2\n### 2. B\n- depends on: 1\n"

func openPlans(t *testing.T) (*Store, func(time.Duration)) {
	t.Helper()
	s, clk := open(t)
	s.SetRepos([]string{planRepo, "alexberardi/jarvis-server"})
	return s, func(d time.Duration) { clk.Advance(d) }
}

var planKinds = []string{pipeline.WorkItem, pipeline.WorkPlan}

func claimTurn(t *testing.T, s *Store, agent string) *Claim {
	t.Helper()
	c, err := s.Claim(context.Background(), runner, pipeline.ClaimRequest{Runner: runner, Agent: agent, Kinds: planKinds})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func newPlan(t *testing.T, s *Store, title, pri string) pipeline.Plan {
	t.Helper()
	p, err := s.CreatePlan(context.Background(), user, NewPlan{Title: title, Priority: pri, Text: title + ", please", Repos: []string{planRepo}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func result(t *testing.T, s *Store, c *Claim, r pipeline.TurnResult) pipeline.PlanTurn {
	t.Helper()
	_, turn, err := s.PlanTurnResult(context.Background(), runner, c.Plan.ID, c.Turn.ID, r)
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

func latestSHA(t *testing.T, s *Store, id int64, kind string, v int) string {
	t.Helper()
	d, err := s.GetPlanDoc(context.Background(), id, kind, v)
	if err != nil {
		t.Fatal(err)
	}
	return d.SHA256
}

func TestPlanConversationAndHandoff(t *testing.T) {
	s, _ := openPlans(t)
	ctx := context.Background()
	p := newPlan(t, s, "Pantry list", "P2")
	if p.Stage != pipeline.PlanBrief || p.Priority != "P2" || !slices.Equal(p.Repos, []string{planRepo}) {
		t.Fatalf("plan %+v", p)
	}
	// A message before the first turn is claimed joins it.
	if _, err := s.PlanMessage(ctx, user, p.ID, "for the kitchen"); err != nil {
		t.Fatal(err)
	}
	// A runner that does not take plans never gets a turn.
	if c := claim(t, s, "old-runner"); c != nil {
		t.Fatalf("an item-only runner got %+v", c)
	}
	c := claimTurn(t, s, "agent-1")
	if c == nil || c.Kind != pipeline.WorkPlan || c.Turn.Persona != pipeline.PersonaProduct || c.Turn.Status != pipeline.TurnRunning ||
		!slices.Equal(c.Turn.Messages, []string{"Pantry list, please", "for the kitchen"}) || c.Lease.ID == "" {
		t.Fatalf("claim %+v %+v", c, c.Turn)
	}
	// While it runs, a message queues the next turn, which waits for this one.
	if _, err := s.PlanMessage(ctx, user, p.ID, "and the fridge"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PlanMessage(ctx, user, p.ID, "and the freezer"); err != nil {
		t.Fatal(err)
	}
	if c2 := claimTurn(t, s, "agent-2"); c2 != nil {
		t.Fatalf("a second turn of the same plan ran: %+v", c2.Turn)
	}
	turn := result(t, s, c, pipeline.TurnResult{Reply: "Here's a brief.", Brief: "brief v1", Ready: true, SessionID: "sess-p"})
	if turn.Status != pipeline.TurnDone || !turn.Ready || turn.Reply != "Here's a brief." {
		t.Fatalf("turn %+v", turn)
	}
	c = claimTurn(t, s, "agent-1")
	if c == nil || !slices.Equal(c.Turn.Messages, []string{"and the fridge", "and the freezer"}) || c.Plan.ProductSession != "sess-p" {
		t.Fatalf("second turn %+v", c)
	}
	result(t, s, c, pipeline.TurnResult{Reply: "Updated.", Brief: "brief v2", Ready: true})

	// The button for v1 is stale: refused, naming v2, and recorded.
	v1 := latestSHA(t, s, p.ID, pipeline.DocBrief, 1)
	_, err := s.ApprovePlan(ctx, user, p.ID, pipeline.DocBrief, v1, "ok")
	if code(err) != pipeline.CodeSHAMismatch || !strings.Contains(err.Error(), "the brief changed; approve v2 instead") {
		t.Fatalf("stale approve: %v", err)
	}
	d, err := s.GetPlan(ctx, p.ID)
	if err != nil || d.Plan.Stage != pipeline.PlanBrief || !hasEvent(d.Events, "refused") {
		t.Fatalf("after the stale approve: %+v %v", d.Plan, err)
	}
	a, err := s.ApprovePlan(ctx, user, p.ID, pipeline.DocBrief, latestSHA(t, s, p.ID, pipeline.DocBrief, 0), "ok")
	if err != nil || a.Plan.Stage != pipeline.PlanBlueprint || a.Plan.BriefApproved != 2 || len(a.Items) != 0 || a.SpecItem == 0 {
		t.Fatalf("approve: %+v %v", a, err)
	}
	// It files the spec docs item in the plan's repo: the brief as the spec, its decisions dated
	// the user's local day.
	spec, err := s.GetItem(ctx, a.SpecItem)
	if err != nil || spec.Item.PlanID != p.ID || spec.Item.PlanPiece != 0 || spec.Item.Repo != planRepo || spec.Item.Source != pipeline.SourcePlan ||
		!strings.Contains(spec.Item.Ask, "docs/decisions/2026-10-14-pantry-list.md") {
		t.Fatalf("spec item %+v %v", spec.Item, err)
	}
	d, _ = s.GetPlan(ctx, p.ID)
	if !slices.ContainsFunc(d.Events, func(e Event) bool {
		return e.Kind == "plan_approved" && eventID(e.Data["spec_item"]) == a.SpecItem
	}) {
		t.Fatalf("no plan_approved event names the spec item: %+v", d.Events)
	}

	// Approving the brief queues engineering's first turn.
	c = claimTurn(t, s, "agent-1")
	if c == nil || c.Turn.Persona != pipeline.PersonaEngineering || len(c.Turn.Messages) != 0 {
		t.Fatalf("engineering turn %+v", c)
	}
	result(t, s, c, pipeline.TurnResult{Reply: "Blueprint ready.", Blueprint: blueprint3, Ready: true, SessionID: "sess-e"})

	add(t, s, "unrelated", "P3")
	a, err = s.ApprovePlan(ctx, user, p.ID, pipeline.DocBlueprint, latestSHA(t, s, p.ID, pipeline.DocBlueprint, 0), "go")
	if err != nil || a.Plan.Stage != pipeline.PlanSplit || a.Plan.BlueprintApproved != 1 || len(a.Items) != 3 {
		t.Fatalf("approve blueprint: %+v %v", a, err)
	}
	ids := []int64{a.Items[0].ID, a.Items[1].ID, a.Items[2].ID}
	for i, it := range a.Items {
		d, err := s.GetItem(ctx, it.ID)
		if err != nil {
			t.Fatal(err)
		}
		got := d.Item
		if b := []string{"qwen", "claude", "claude"}[i]; got.Builder != b {
			t.Fatalf("item %d builder %q, want %q", i+1, got.Builder, b)
		}
		if got.Source != pipeline.SourcePlan || got.PlanID != p.ID || got.PlanPiece != i+1 || got.Priority != "P2" || got.Repo != planRepo ||
			!strings.HasSuffix(got.Ask, "The "+[]string{"migration.", "store.", "routes."}[i]) {
			t.Fatalf("item %d: %+v", i+1, got)
		}
		want := []int64{}
		if i > 0 {
			want = []int64{ids[0]}
		}
		if !slices.Equal(got.DependsOn, want) {
			t.Fatalf("piece %d depends on %v, want %v", i+1, got.DependsOn, want)
		}
	}
	cards, err := s.BoardItems(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cards {
		if c.ID == ids[0] && c.Builder != "qwen" || c.ID == 2 && c.Builder != "" {
			t.Fatalf("card #%d builder %q", c.ID, c.Builder)
		}
	}
	d, _ = s.GetPlan(ctx, p.ID)
	if len(pieces(d.Items)) != 3 || !hasEvent(d.Events, "split") {
		t.Fatalf("plan detail %+v", d)
	}
	// Only piece 1 (and the unrelated item) is claimable; a split plan has no turns to run.
	if _, err := s.SetControl(ctx, user, ControlPatch{Limits: map[string]int{"triage": 4}}); err != nil {
		t.Fatal(err)
	}
	var got []int64
	for {
		c := claimTurn(t, s, "agent-x")
		if c == nil {
			break
		}
		if c.Item.ID == 0 {
			t.Fatalf("claimed a turn after the split: %+v", c.Turn)
		}
		got = append(got, c.Item.ID)
	}
	if !slices.Equal(got, []int64{1, ids[0], 2}) {
		t.Fatalf("claimed %v, want the spec item #1 and piece 1 (#%d, both P2) then the unrelated #2", got, ids[0])
	}
	if _, err := s.PlanMessage(ctx, user, p.ID, "one more thing"); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("message to a split plan: %v", err)
	}
}

func hasEvent(evs []Event, kind string) bool {
	return slices.ContainsFunc(evs, func(e Event) bool { return e.Kind == kind })
}

func toBlueprint(t *testing.T, s *Store, p pipeline.Plan) {
	t.Helper()
	ctx := context.Background()
	c := claimTurn(t, s, "agent-1")
	result(t, s, c, pipeline.TurnResult{Reply: "brief", Brief: "the brief", Ready: true})
	if _, err := s.ApprovePlan(ctx, user, p.ID, pipeline.DocBrief, latestSHA(t, s, p.ID, pipeline.DocBrief, 0), ""); err != nil {
		t.Fatal(err)
	}
}

func TestPlanBlueprintCycleFilesNothing(t *testing.T) {
	s, _ := openPlans(t)
	ctx := context.Background()
	p := newPlan(t, s, "Loops", "")
	toBlueprint(t, s, p)
	c := claimTurn(t, s, "agent-1")
	turn := result(t, s, c, pipeline.TurnResult{Reply: "Here it is.", Blueprint: blueprintCycle, Ready: true, SessionID: "sess-e"})
	if turn.Status != pipeline.TurnFailed || !strings.Contains(turn.Error, "cycle: 1 → 2 → 1") {
		t.Fatalf("turn %+v", turn)
	}
	d, err := s.GetPlan(ctx, p.ID)
	if err != nil || d.Plan.Stage != pipeline.PlanBlueprint || d.Plan.EngineeringSession != "sess-e" || len(pieces(d.Items)) != 0 ||
		slices.ContainsFunc(d.Docs, func(x pipeline.PlanDoc) bool { return x.Kind == pipeline.DocBlueprint }) {
		t.Fatalf("after the failed turn: %+v docs %+v items %v", d.Plan, d.Docs, d.Items)
	}
	if _, err := s.ApprovePlan(ctx, user, p.ID, pipeline.DocBlueprint, pipeline.DocSHA256(blueprintCycle), ""); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("approve with no blueprint: %v", err)
	}
	if rows, _ := s.ListItems(ctx, "", ""); len(rows) != 1 || !strings.HasPrefix(rows[0].Title, "Spec and decisions: ") {
		t.Fatalf("items filed besides the spec item: %+v", rows)
	}
}

func TestPlanHandoffRefusalLeavesThePlan(t *testing.T) {
	s, _ := openPlans(t)
	ctx := context.Background()
	p := newPlan(t, s, "Two repos", "")
	toBlueprint(t, s, p)
	c := claimTurn(t, s, "agent-1")
	bp := strings.Replace(blueprint3, "### 2. Store\n", "### 2. Store\n- repo: alexberardi/jarvis-server\n", 1)
	result(t, s, c, pipeline.TurnResult{Reply: "ok", Blueprint: bp, Ready: true})
	// The configured repos change before the approval: the hand-off is refused as a whole.
	s.SetRepos([]string{planRepo})
	_, err := s.ApprovePlan(ctx, user, p.ID, pipeline.DocBlueprint, pipeline.DocSHA256(bp), "")
	if code(err) != pipeline.CodeInvalidField || !strings.Contains(err.Error(), "piece 2") {
		t.Fatalf("approve: %v", err)
	}
	d, _ := s.GetPlan(ctx, p.ID)
	if d.Plan.Stage != pipeline.PlanBlueprint || len(pieces(d.Items)) != 0 {
		t.Fatalf("plan %+v items %v", d.Plan, d.Items)
	}
	if rows, _ := s.ListItems(ctx, "", ""); len(rows) != 1 || !strings.HasPrefix(rows[0].Title, "Spec and decisions: ") {
		t.Fatalf("items filed besides the spec item: %+v", rows)
	}
}

// A piece's "depends on: #N" waits for an existing item: the filed item depends on it next to the
// plan's own pieces. A missing or closed item refuses the approve and files nothing.
func TestPlanHandoffWaitsOnExistingItems(t *testing.T) {
	s, _ := openPlans(t)
	ctx := context.Background()
	open := add(t, s, "open one", "")
	closed := add(t, s, "closed one", "")
	if _, err := s.Drop(ctx, user, closed.ID, "no"); err != nil {
		t.Fatal(err)
	}
	withDep := func(dep string) string {
		return strings.Replace(blueprint3, "### 2. Store\n- builder: claude\n- depends on: 1\n",
			"### 2. Store\n- builder: claude\n- depends on: "+dep+"\n", 1)
	}
	for _, tc := range []struct{ dep, msg string }{
		{fmt.Sprintf("1, #%d", closed.ID), fmt.Sprintf("piece 2 waits on #%d, which is closed", closed.ID)},
		{"1, #99", "piece 2 waits on #99, which does not exist"},
	} {
		p := newPlan(t, s, "Bad wait "+tc.dep, "")
		toBlueprint(t, s, p)
		bp := withDep(tc.dep)
		result(t, s, claimTurn(t, s, "agent-1"), pipeline.TurnResult{Reply: "ok", Blueprint: bp, Ready: true})
		_, err := s.ApprovePlan(ctx, user, p.ID, pipeline.DocBlueprint, pipeline.DocSHA256(bp), "")
		if code(err) != pipeline.CodeInvalidField || !strings.Contains(err.Error(), tc.msg) {
			t.Fatalf("approve with %q: %v", tc.dep, err)
		}
		d, _ := s.GetPlan(ctx, p.ID)
		if d.Plan.Stage != pipeline.PlanBlueprint || len(pieces(d.Items)) != 0 {
			t.Fatalf("plan %+v items %v", d.Plan, d.Items)
		}
		if _, err := s.DropPlan(ctx, user, p.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	if rows, _ := s.ListItems(ctx, "", ""); len(rows) != 4 { // the two above and each plan's spec item
		t.Fatalf("items filed: %+v", rows)
	}

	p := newPlan(t, s, "Waits", "")
	toBlueprint(t, s, p)
	bp := withDep(fmt.Sprintf("1, #%d", open.ID))
	result(t, s, claimTurn(t, s, "agent-1"), pipeline.TurnResult{Reply: "ok", Blueprint: bp, Ready: true})
	a, err := s.ApprovePlan(ctx, user, p.ID, pipeline.DocBlueprint, pipeline.DocSHA256(bp), "")
	if err != nil || len(a.Items) != 3 {
		t.Fatalf("approve: %+v %v", a, err)
	}
	d, err := s.GetItem(ctx, a.Items[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{a.Items[0].ID, open.ID}; !slices.Equal(d.Item.DependsOn, want) {
		t.Fatalf("piece 2 depends on %v, want %v", d.Item.DependsOn, want)
	}
}

func TestPlanHandoffFailsAQueuedTurn(t *testing.T) {
	s, _ := openPlans(t)
	ctx := context.Background()
	p := newPlan(t, s, "Late word", "")
	toBlueprint(t, s, p)
	c := claimTurn(t, s, "agent-1")
	result(t, s, c, pipeline.TurnResult{Reply: "Here it is.", Blueprint: blueprint3, Ready: true})
	// A message after the blueprint is ready queues a turn; the user approves anyway.
	q, err := s.PlanMessage(ctx, user, p.ID, "one more thing about piece 2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApprovePlan(ctx, user, p.ID, pipeline.DocBlueprint, pipeline.DocSHA256(blueprint3), ""); err != nil {
		t.Fatal(err)
	}
	d, _ := s.GetPlan(ctx, p.ID)
	if d.Plan.Stage != pipeline.PlanSplit || len(pieces(d.Items)) != 3 {
		t.Fatalf("plan %+v items %v", d.Plan, d.Items)
	}
	i := slices.IndexFunc(d.Turns, func(x pipeline.PlanTurn) bool { return x.ID == q.ID })
	if i < 0 || d.Turns[i].Status != pipeline.TurnFailed || d.Turns[i].Error != "the plan was split before this turn ran" {
		t.Fatalf("turns %+v", d.Turns)
	}
	if !slices.ContainsFunc(d.Events, func(e Event) bool {
		return e.Kind == "plan_turn_failed" && e.Data["error"] == "the plan was split before this turn ran"
	}) {
		t.Fatalf("no plan_turn_failed event: %+v", d.Events)
	}
}

func TestPlanTurnExpiredAfterSplitFails(t *testing.T) {
	s, advance := openPlans(t)
	ctx := context.Background()
	p := newPlan(t, s, "Running late", "")
	toBlueprint(t, s, p)
	c := claimTurn(t, s, "agent-1")
	result(t, s, c, pipeline.TurnResult{Reply: "Here it is.", Blueprint: blueprint3, Ready: true})
	if _, err := s.PlanMessage(ctx, user, p.ID, "hm"); err != nil {
		t.Fatal(err)
	}
	c = claimTurn(t, s, "agent-1")
	if _, err := s.ApprovePlan(ctx, user, p.ID, pipeline.DocBlueprint, pipeline.DocSHA256(blueprint3), ""); err != nil {
		t.Fatal(err)
	}
	// The running turn's lease expires after the split: it is not queued again.
	advance(2 * LeaseTTL)
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	d, _ := s.GetPlan(ctx, p.ID)
	for _, tn := range d.Turns {
		if tn.Status == pipeline.TurnQueued || tn.Status == pipeline.TurnRunning {
			t.Fatalf("turn %+v left open on a split plan (claimed %d)", tn, c.Turn.ID)
		}
	}
}

// Only plans in a conversation (brief, blueprint) have claimable turns: a queued turn left on a
// split or dropped plan is never handed out.
func TestClaimSkipsTurnsOfClosedPlans(t *testing.T) {
	s, _ := openPlans(t)
	ctx := context.Background()
	split := newPlan(t, s, "Split", "P1")
	toBlueprint(t, s, split)
	c := claimTurn(t, s, "agent-1")
	result(t, s, c, pipeline.TurnResult{Reply: "Here it is.", Blueprint: blueprint3, Ready: true})
	if _, err := s.ApprovePlan(ctx, user, split.ID, pipeline.DocBlueprint, pipeline.DocSHA256(blueprint3), ""); err != nil {
		t.Fatal(err)
	}
	dropped := newPlan(t, s, "Dropped", "P1")
	if _, err := s.DropPlan(ctx, user, dropped.ID, ""); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixNano()
	for _, id := range []int64{split.ID, dropped.ID} {
		if _, err := s.w.Exec(`INSERT INTO plan_turns (plan_id, messages, back_to_brief, status, created_at, updated_at) VALUES (?,'["stray"]','','queued',?,?)`,
			id, now, now); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Claim(ctx, runner, pipeline.ClaimRequest{Runner: runner, Agent: "agent-1", Kinds: planKinds})
	if err != nil {
		t.Fatal(err)
	}
	if got != nil && got.Kind == pipeline.WorkPlan {
		t.Fatalf("claimed a turn of plan %d at %s", got.Plan.ID, got.Plan.Stage)
	}
}

func TestPlanBackToBrief(t *testing.T) {
	s, _ := openPlans(t)
	ctx := context.Background()
	p := newPlan(t, s, "Big one", "")
	toBlueprint(t, s, p)
	c := claimTurn(t, s, "agent-1")
	result(t, s, c, pipeline.TurnResult{Reply: "This is far bigger.", BackToBrief: "needs a new service"})
	d, _ := s.GetPlan(ctx, p.ID)
	if d.Plan.Stage != pipeline.PlanBrief {
		t.Fatalf("stage %s", d.Plan.Stage)
	}
	c = claimTurn(t, s, "agent-1")
	if c == nil || c.Turn.Persona != pipeline.PersonaProduct || c.Turn.BackToBrief != "needs a new service" {
		t.Fatalf("product turn %+v", c)
	}

	// The user approves the revised brief: the spec item still in triage is kept (its build reads
	// the latest approved brief), not filed again.
	reapprove := func(brief string) PlanApproved {
		t.Helper()
		result(t, s, c, pipeline.TurnResult{Reply: "revised", Brief: brief, Ready: true})
		a, err := s.ApprovePlan(ctx, user, p.ID, pipeline.DocBrief, latestSHA(t, s, p.ID, pipeline.DocBrief, 0), "")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	specs := func() []pipeline.Item {
		t.Helper()
		rows, err := s.ListItems(ctx, "", "")
		if err != nil {
			t.Fatal(err)
		}
		var out []pipeline.Item
		for _, r := range rows {
			if it, _ := s.GetItem(ctx, r.ID); it.Item.PlanID == p.ID && it.Item.PlanPiece == 0 {
				out = append(out, it.Item)
			}
		}
		return out
	}
	a := reapprove("the brief, v2")
	got := specs()
	if len(got) != 1 || a.SpecItem != got[0].ID || got[0].Stage != pipeline.Triage ||
		!strings.Contains(got[0].Ask, "latest approved version") || strings.Contains(got[0].Ask, "brief v") {
		t.Fatalf("after the re-approval: spec %d, items %+v", a.SpecItem, got)
	}
	d, _ = s.GetPlan(ctx, p.ID)
	if ev := d.Events[len(d.Events)-2]; ev.Kind != "plan_approved" || ev.Data["spec_item_kept"] != true {
		t.Fatalf("approval event %+v", ev)
	}

	// Once that item is built (merged here by hand), a third approval files an update of it.
	if _, err := s.w.Exec(`UPDATE items SET stage = 'done' WHERE id = ?`, got[0].ID); err != nil {
		t.Fatal(err)
	}
	c = claimTurn(t, s, "agent-1")
	result(t, s, c, pipeline.TurnResult{Reply: "Still bigger.", BackToBrief: "needs two services"})
	c = claimTurn(t, s, "agent-1")
	a = reapprove("the brief, v3")
	got = specs()
	if len(got) != 2 || a.SpecItem != got[1].ID || !strings.HasPrefix(got[1].Title, "Update spec and decisions: ") ||
		got[1].Stage != pipeline.Triage || len(got[1].DependsOn) != 0 {
		t.Fatalf("after the third approval: spec %d, items %+v", a.SpecItem, got)
	}
}

// Dropping a plan before its split drops its unmerged spec docs item: it would land a spec for a
// feature the user dropped.
func TestPlanDropDropsItsSpecItem(t *testing.T) {
	s, _ := openPlans(t)
	ctx := context.Background()
	p := newPlan(t, s, "Gone", "")
	toBlueprint(t, s, p)
	d, _ := s.GetPlan(ctx, p.ID)
	if len(d.Items) != 1 || d.Items[0].Piece != 0 {
		t.Fatalf("items %+v", d.Items)
	}
	spec := d.Items[0].ID
	if _, err := s.DropPlan(ctx, user, p.ID, "never mind"); err != nil {
		t.Fatal(err)
	}
	it, err := s.GetItem(ctx, spec)
	if err != nil || it.Item.Stage != pipeline.Closed {
		t.Fatalf("spec item %+v %v", it.Item, err)
	}
	d, _ = s.GetPlan(ctx, p.ID)
	ev := d.Events[len(d.Events)-1]
	if ev.Kind != "plan_dropped" || eventID(ev.Data["spec_item_dropped"]) != spec {
		t.Fatalf("drop event %+v", ev)
	}
}

func TestPlanTurnLeases(t *testing.T) {
	s, advance := openPlans(t)
	ctx := context.Background()
	p := newPlan(t, s, "Leases", "")
	c := claimTurn(t, s, "agent-1")
	if stop, err := s.Heartbeat(ctx, runner, c.Lease.ID, "thinking"); err != nil || stop {
		t.Fatalf("heartbeat: %v %v", stop, err)
	}
	if _, err := s.Heartbeat(ctx, "other", c.Lease.ID, ""); code(err) != CodeNotYourLease {
		t.Fatalf("other runner's heartbeat: %v", err)
	}
	// No heartbeat: the turn goes back to the queue, and the late result is refused.
	advance(LeaseTTL + time.Second)
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	d, _ := s.GetPlan(ctx, p.ID)
	if d.Turns[0].Status != pipeline.TurnQueued || !hasEvent(d.Events, "plan_turn_expired") {
		t.Fatalf("after expiry: %+v", d.Turns)
	}
	if _, _, err := s.PlanTurnResult(ctx, runner, p.ID, c.Turn.ID, pipeline.TurnResult{Reply: "late"}); code(err) != CodeNoLease {
		t.Fatalf("late result: %v", err)
	}
	if stop, err := s.Heartbeat(ctx, runner, c.Lease.ID, ""); err != nil || !stop {
		t.Fatalf("heartbeat on an ended turn lease: %v %v", stop, err)
	}
	// A new message while it waits joins the requeued turn.
	if _, err := s.PlanMessage(ctx, user, p.ID, "still there?"); err != nil {
		t.Fatal(err)
	}
	c = claimTurn(t, s, "agent-2")
	if c == nil || c.Turn.ID != d.Turns[0].ID || len(c.Turn.Messages) != 2 {
		t.Fatalf("requeued turn %+v", c)
	}
	if _, _, err := s.PlanTurnResult(ctx, "other", p.ID, c.Turn.ID, pipeline.TurnResult{Reply: "x"}); code(err) != CodeNotYourLease {
		t.Fatalf("other runner's result: %v", err)
	}
	// Over the max run time: the turn fails (the user replies to try again).
	ctl, _ := s.Control(ctx)
	for i := 0; i < ctl.MaxRunMinutes/4+1; i++ {
		advance(4 * time.Minute)
		if _, err := s.Heartbeat(ctx, runner, c.Lease.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	d, _ = s.GetPlan(ctx, p.ID)
	if d.Turns[0].Status != pipeline.TurnFailed || !strings.Contains(d.Turns[0].Error, "max run time") {
		t.Fatalf("after overtime: %+v", d.Turns[0])
	}
	// Stop: the heartbeat stops the run and the turn waits again.
	if _, err := s.PlanMessage(ctx, user, p.ID, "again"); err != nil {
		t.Fatal(err)
	}
	c = claimTurn(t, s, "agent-1")
	stopped := true
	if _, err := s.SetControl(ctx, user, ControlPatch{Stopped: &stopped}); err != nil {
		t.Fatal(err)
	}
	if stop, err := s.Heartbeat(ctx, runner, c.Lease.ID, ""); err != nil || !stop {
		t.Fatalf("heartbeat while stopped: %v %v", stop, err)
	}
	d, _ = s.GetPlan(ctx, p.ID)
	if last := d.Turns[len(d.Turns)-1]; last.Status != pipeline.TurnQueued {
		t.Fatalf("after stop: %+v", last)
	}
}

func TestPlanTurnsShareTheLimit(t *testing.T) {
	s, _ := openPlans(t)
	ctx := context.Background()
	one := 1
	if _, err := s.SetControl(ctx, user, ControlPatch{ActiveAgents: &one}); err != nil {
		t.Fatal(err)
	}
	add(t, s, "an item", "P2")
	newPlan(t, s, "a plan", "P2")
	c := claimTurn(t, s, "agent-1")
	if c == nil || c.Turn == nil {
		t.Fatalf("the waiting user should win at the same priority: %+v", c)
	}
	if c2 := claimTurn(t, s, "agent-2"); c2 != nil {
		t.Fatalf("over the limit: %+v", c2)
	}
}

func TestDropPlan(t *testing.T) {
	s, _ := openPlans(t)
	ctx := context.Background()
	p := newPlan(t, s, "Never mind", "")
	c := claimTurn(t, s, "agent-1")
	if _, err := s.PlanMessage(ctx, user, p.ID, "queued too"); err != nil {
		t.Fatal(err)
	}
	got, err := s.DropPlan(ctx, user, p.ID, "not now")
	if err != nil || got.Stage != pipeline.PlanDropped {
		t.Fatalf("drop: %+v %v", got, err)
	}
	d, _ := s.GetPlan(ctx, p.ID)
	for _, tn := range d.Turns {
		if tn.Status != pipeline.TurnFailed {
			t.Fatalf("turn %+v", tn)
		}
	}
	if stop, err := s.Heartbeat(ctx, runner, c.Lease.ID, ""); err != nil || !stop {
		t.Fatalf("heartbeat after the drop: %v %v", stop, err)
	}
	if _, err := s.PlanMessage(ctx, user, p.ID, "x"); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("message: %v", err)
	}
	if _, err := s.DropPlan(ctx, user, p.ID, ""); code(err) != pipeline.CodeWrongStage {
		t.Fatalf("second drop: %v", err)
	}
	if c := claimTurn(t, s, "agent-1"); c != nil {
		t.Fatalf("claimed %+v", c)
	}
	rows, _ := s.ListPlans(ctx, true)
	if len(rows) != 0 {
		t.Fatalf("open plans %+v", rows)
	}
}

func TestPlanDoneWhenItsItemsAre(t *testing.T) {
	s, _ := openPlans(t)
	ctx := context.Background()
	p := newPlan(t, s, "Finish", "")
	toBlueprint(t, s, p)
	c := claimTurn(t, s, "agent-1")
	result(t, s, c, pipeline.TurnResult{Reply: "ok", Blueprint: blueprint3, Ready: true})
	a, err := s.ApprovePlan(ctx, user, p.ID, pipeline.DocBlueprint, pipeline.DocSHA256(blueprint3), "")
	if err != nil {
		t.Fatal(err)
	}
	// Two pieces and the spec docs item done (by hand here), the third piece dropped: the plan is done.
	if _, err := s.w.Exec(`UPDATE items SET stage = 'done' WHERE id IN (?, ?) OR (plan_id = ? AND plan_piece = 0)`, a.Items[0].ID, a.Items[1].ID, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Drop(ctx, user, a.Items[2].ID, ""); err != nil {
		t.Fatal(err)
	}
	d, _ := s.GetPlan(ctx, p.ID)
	if d.Plan.Stage != pipeline.PlanDone || !hasEvent(d.Events, "plan_done") {
		t.Fatalf("plan %+v", d.Plan)
	}
	rows, _ := s.ListPlans(ctx, false)
	if len(rows) != 1 || rows[0].Stage != pipeline.PlanDone || rows[0].Turn != "" {
		t.Fatalf("plans %+v", rows)
	}
}

// Gemini's critique of a blueprint is stored with it, versioned like any document, served by
// GetPlanDoc, and never approved.
func TestPlanCritiqueDoc(t *testing.T) {
	s, _ := openPlans(t)
	ctx := context.Background()
	p := newPlan(t, s, "Pantry list", "P2")
	toBlueprint(t, s, p)
	c := claimTurn(t, s, "agent-1")
	result(t, s, c, pipeline.TurnResult{Reply: "Blueprint ready.", Blueprint: blueprint3, Critique: "# Gemini's critique\n\n1 point", Ready: true})
	d, err := s.GetPlanDoc(ctx, p.ID, pipeline.DocCritique, 0)
	if err != nil || d.Version != 1 || !strings.Contains(d.Markdown, "1 point") {
		t.Fatalf("critique %+v %v", d, err)
	}
	pd, _ := s.GetPlan(ctx, p.ID)
	var kinds []string
	for _, e := range pd.Events {
		if e.Kind == "plan_doc" {
			kinds = append(kinds, e.Data["kind"].(string))
		}
	}
	if !slices.Contains(kinds, pipeline.DocCritique) || !slices.Contains(kinds, pipeline.DocBlueprint) {
		t.Fatalf("plan_doc events for %v", kinds)
	}
	if _, err := s.ApprovePlan(ctx, user, p.ID, pipeline.DocCritique, d.SHA256, "ok"); code(err) != pipeline.CodeInvalidField {
		t.Fatalf("approving a critique: %v", err)
	}
	if _, err := s.GetPlanDoc(ctx, p.ID, "notes", 0); code(err) != pipeline.CodeInvalidField {
		t.Fatalf("an unknown kind: %v", err)
	}
}

// An orchestrate turn triggered by a plan's item sees the plan's newest brief and blueprint.
func TestSnapPlan(t *testing.T) {
	s, _ := openPlans(t)
	p := newPlan(t, s, "Loops", "")
	toBlueprint(t, s, p)
	c := claimTurn(t, s, "agent-1")
	result(t, s, c, pipeline.TurnResult{Reply: "Blueprint ready.", Blueprint: blueprint3, Ready: true, SessionID: "sess-e"})
	got, err := s.snapPlan(p.ID)
	if err != nil || got.ID != p.ID || got.Title != "Loops" || got.Brief != "the brief" || !strings.Contains(got.Blueprint, "### 1. Tables") {
		t.Fatalf("snapPlan %+v %v", got, err)
	}
}

// eventID reads an id from an event's data (JSON numbers decode as float64).
func eventID(v any) int64 {
	f, _ := v.(float64)
	return int64(f)
}

// pieces are a plan's items filed from its blueprint, without the spec docs item (piece 0).
func pieces(items []PlanItem) []PlanItem {
	return slices.DeleteFunc(slices.Clone(items), func(it PlanItem) bool { return it.Piece == 0 })
}
