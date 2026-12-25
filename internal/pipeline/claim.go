package pipeline

import (
	"slices"
	"strings"
	"time"
)

// MaxActiveAgents is the top of the active-agents range (0–10).
const MaxActiveAgents = 10

// Control is the user's throttle and the limits.
type Control struct {
	ActiveAgents  int            `json:"active_agents"`
	Stopped       bool           `json:"stopped"`
	MaxRunMinutes int            `json:"max_run_minutes"`
	Limits        map[string]int `json:"limits"`
	HoldRules     []HoldRule     `json:"hold_rules"`
	// OrchTurnsPerDay caps the orchestrate turns started in a day (0: none).
	OrchTurnsPerDay int `json:"orchestrator_turns_per_day"`
	// RunwayWarnHours is the runway (agent-hours) below which loopd warns the user when away (0:
	// off; pipeline/runway.go).
	RunwayWarnHours int `json:"runway_warn_hours"`
	// Budgets are the usage budgets per provider (usage.go).
	Budgets map[string]Budget `json:"budgets"`
	// RegressionNightly schedules the overnight regression every night (overnight.go), at
	// RegressionAt ("HH:MM" on the loop's clock; "": DefaultRegressionAt) or once the queue is quiet, whichever is later.
	RegressionNightly bool   `json:"regression_nightly"`
	RegressionAt      string `json:"regression_at"`
	// NightShift is the night shift's mode (nightshift.go): off, on or auto ("": off).
	NightShift string `json:"night_shift"`
	// NightClassesOff are the night classes the user turned off.
	NightClassesOff []string `json:"night_classes_off"`
	// PaceNormalSet is when the user lifted claude's pacing (loop pace normal; zero: not lifted).
	// The lift lasts until PaceNormalUntil (zero: no time) or the next limit hit, whichever comes
	// first (PaceLifted).
	PaceNormalSet   time.Time `json:"pace_normal_set"`
	PaceNormalUntil time.Time `json:"pace_normal_until"`
}

// PaceLifted reports whether the user's lift of the pace holds at st.Now: set, before its time,
// and no limit hit since it was set (a hit pauses as usual and ends the lift; the user lifts it
// again after a free reset).
func (c Control) PaceLifted(st UsageState) bool {
	return !c.PaceNormalSet.IsZero() && (c.PaceNormalUntil.IsZero() || st.Now.Before(c.PaceNormalUntil)) &&
		!st.LastHit.After(c.PaceNormalSet)
}

// LimitKeys are the resources and stages that can carry a limit. Build has none: it is bounded
// only by the active-agents number.
// The resources' limits are each runner's own; "<resource>_total" caps one across all runners
// (TotalSuffix).
var LimitKeys = []string{"gpu", "voice", "emulator", "macos", "gpu_total", "voice_total", "emulator_total", "macos_total", "triage", "review", "land", LimitQwen}

// DefaultControl is the control row of a new install.
func DefaultControl() Control {
	return Control{
		ActiveAgents:  4,
		MaxRunMinutes: 45,
		Limits:        map[string]int{"gpu": 2, "gpu_total": 2, "voice": 1, "triage": 1, "review": 2, "land": 3, LimitQwen: 1},
		HoldRules:     DefaultHoldRules(),
		Budgets:       DefaultBudgets(),

		OrchTurnsPerDay: DefaultOrchTurnsPerDay,
		RunwayWarnHours: DefaultRunwayWarnHours,
		RegressionAt:    DefaultRegressionAt,
		NightShift:      NightOff,
	}
}

// RegressionTime is the set time of a scheduled overnight run ("": DefaultRegressionAt).
func (c Control) RegressionTime() string {
	if c.RegressionAt == "" {
		return DefaultRegressionAt
	}
	return c.RegressionAt
}

// MaxRun is the per-run time cap.
func (c Control) MaxRun() time.Duration { return time.Duration(c.MaxRunMinutes) * time.Minute }

// Validate checks the ranges.
func (c Control) Validate() error {
	if c.ActiveAgents < 0 || c.ActiveAgents > MaxActiveAgents {
		return errf(CodeInvalidField, "active_agents must be 0 to %d", MaxActiveAgents)
	}
	if c.MaxRunMinutes < 1 || c.MaxRunMinutes > 24*60 {
		return errf(CodeInvalidField, "max_run_minutes must be 1 to 1440")
	}
	if c.OrchTurnsPerDay < 0 || c.OrchTurnsPerDay > MaxOrchTurnsPerDay {
		return errf(CodeInvalidField, "orchestrator_turns_per_day must be 0 to %d", MaxOrchTurnsPerDay)
	}
	if c.RunwayWarnHours < 0 || c.RunwayWarnHours > MaxRunwayWarnHours {
		return errf(CodeInvalidField, "runway_warn_hours must be 0 to %d", MaxRunwayWarnHours)
	}
	if _, err := ParseClock(c.RegressionTime()); err != nil {
		return err
	}
	if err := CheckNightSetting(c.NightShift, c.NightClassesOff); err != nil {
		return err
	}
	if !c.PaceNormalUntil.IsZero() && (c.PaceNormalSet.IsZero() || !c.PaceNormalUntil.After(c.PaceNormalSet)) {
		return errf(CodeInvalidField, "pace normal: the until time must be in the future")
	}
	for k, v := range c.Limits {
		if !slices.Contains(LimitKeys, k) {
			return errf(CodeInvalidField, "no limit %q (have %s)", k, strings.Join(LimitKeys, ", "))
		}
		if v < 0 {
			return errf(CodeInvalidField, "limit %s must be 0 or more", k)
		}
	}
	for k, b := range c.Budgets {
		if !slices.Contains(BudgetProviders, k) {
			return errf(CodeInvalidField, "no budget for %q (have %s)", k, strings.Join(BudgetProviders, ", "))
		}
		if err := b.Validate(); err != nil {
			return err
		}
	}
	// A name may repeat within a repo for several globs (jarvis-loop's "land" rule covers three
	// files), but the same (repo, name, glob) twice is a mistake.
	seen := map[[3]string]bool{}
	for _, r := range c.HoldRules {
		if err := r.Validate(); err != nil {
			return err
		}
		k := [3]string{r.Repo, r.Name, r.Glob}
		if seen[k] {
			return errf(CodeInvalidField, "duplicate hold rule name %q (repo %q, glob %q)", r.Name, r.Repo, r.Glob)
		}
		seen[k] = true
	}
	return nil
}

// LiveLease is what the claim rules need to know about a lease that is still running.
type LiveLease struct {
	ItemID int64
	// Runner is the runner it runs on: a resource's limit is each runner's own (TotalSuffix).
	Runner    string
	Stage     Stage
	Resources []string
	// Claude: the run is claude's (everything but land and qwen builds), for the paced number.
	Claude bool
	// Holds: the lease holds every claim but land's (a running overnight regression, HoldsClaims).
	Holds bool
	// Qwen: a qwen build, which the qwen limit counts.
	Qwen bool
}

// ClaimRequest is a runner asking for work.
type ClaimRequest struct {
	Runner       string
	Agent        string
	Capabilities []string
	// OnlyResources, when set, limits the claim to items that need at least one of them: a Mac
	// runner with [macos] takes the macos items and leaves the rest to the dev box.
	OnlyResources []string
	// PollSeconds is how often the runner asks (0: it did not say); loopd keeps it with the
	// runner for the held slots (SlotHolds).
	PollSeconds int
	// RunnerStages are the work stages the runner takes in all its lanes (none: it did not say);
	// loopd keeps them with the runner so a slot is held only for work it would claim.
	RunnerStages []Stage
	// Stages, when set, limits the claim to these stages (a runner that only builds).
	Stages []Stage
	// Kinds is the work the runner takes: WorkItem, WorkPlan (plan turns), WorkOrchestrate.
	// Empty: items only, so a runner that predates plans never gets a turn.
	Kinds []string
	// RunnerKinds are the kinds the runner takes in all its lanes, from its config (none: it did
	// not say); loopd keeps them with the runner, so a land-lane claim does not reset them.
	RunnerKinds []string
	// Slots is how many runs the runner works at once (0: unknown, a runner that predates it):
	// loopd records it for the flow panel's idle capacity; the claim rules do not use it.
	Slots int
	// Builders are the other builders the runner can run (BuilderQwen when it has a qwen block):
	// a build with no builder set may go to one (autoRoutable).
	Builders []string `json:"builders,omitempty"`
	// Repos are the names of the repos the runner has a checkout of (its config keys, slugs, and
	// lowercased aliases and slug names, as its config resolves an item's repo): it gets only items
	// on one of them, or with no repo yet (#467). None: it did not say (it predates them), so any.
	Repos []string `json:"repos,omitempty"`
}

// The kinds of work a claim may return.
const (
	WorkItem = "item"
	WorkPlan = "plan"
)

// PlanTurnStage is the stage a running plan turn counts as among the live leases.
const PlanTurnStage Stage = "plan"

func (r ClaimRequest) wants(kind string) bool {
	if len(r.Kinds) == 0 {
		return kind == WorkItem
	}
	return slices.Contains(r.Kinds, kind)
}

// TurnCandidate is a queued plan turn a runner could take: its plan has no turn running.
type TurnCandidate struct {
	TurnID    int64
	PlanID    int64
	Priority  string // the plan's
	CreatedAt time.Time
}

// Work is what a claim gets: an item, a plan turn or an orchestrate turn.
type Work struct {
	Item *Item
	Turn *TurnCandidate
	Orch *OrchCandidate
	Reg  *RegCandidate
	// RouteQwen: build the item with qwen this run (autoRoutable, ChooseWorkPaced).
	RouteQwen bool
	// Held, with nothing to claim, is why: the slots left are held (SlotHolds).
	Held string
}

// ChooseWork picks an item (Choose), a queued plan turn, the queued orchestrate turn (orch, nil
// when there is none to start) or the queued regression run (reg, nil when there is none). Turns share the active-agents limit with items (live includes the
// running turns; land leases take no agent slot, and a land item is claimed when the agent slots are
// full or held); a plan turn's priority is its plan's, and it beats an item of the same priority:
// the user is in the conversation. The orchestrate turn beats everything (it gets the next free
// slot), one at a time; the regression run comes next (the user asked for it now), one at a time
// and only for a runner with the resources its suite needs. The fix of a frozen repo (frozen) beats even that: it may take a slot
// over the active-agents number. holds are the slots held (SlotHolds): when they are all the free
// slots left, the claim gets only an item needing a held resource.
func ChooseWork(c Control, items []Item, deps map[int64]Stage, live []LiveLease, turns []TurnCandidate, orch *OrchCandidate, reg *RegCandidate, holds []SlotHold, req ClaimRequest, frozen Frozen) (Work, bool) {
	return ChooseWorkPaced(c, Pace{Level: PaceNormal, Agents: c.ActiveAgents}, items, deps, live, turns, orch, reg, holds, req, frozen)
}

// ChooseWorkPaced is ChooseWork under a claude pace (PaceFor). Slow: claude's runs at once are at
// most pace.Agents (live counts the Claude leases), and claude takes only P1 and size S items,
// triage (short, and an item has no size before it) and P1 plan turns, or, when no item passes
// that, the first item in the usual order while fewer than max(1, pace.Agents/3) claude runs are
// live (pacing slows, never starves: #316); paused: claude takes nothing. Either way land, qwen builds and regression runs (no agent) go on.
// At any pace a build with no builder set that qwen may take (autoRoutable) goes to qwen this run
// when the runner has it and the qwen limit has room (Work.RouteQwen); with no room it builds with
// claude if claude's pace lets it, and waits otherwise. The active-agents number caps everything as before; a frozen repo's fix and
// the work of a held slot are paced like any item. While an overnight regression runs
// (HoldsClaims), only land is claimed.
func ChooseWorkPaced(c Control, pace Pace, items []Item, deps map[int64]Stage, live []LiveLease, turns []TurnCandidate, orch *OrchCandidate, reg *RegCandidate, holds []SlotHold, req ClaimRequest, frozen Frozen) (Work, bool) {
	if HoldsClaims(live) {
		// The overnight run has the emulator, the sandbox ports and the CPU: only land goes on.
		return chooseLand(c, items, deps, live, req, frozen)
	}
	p := newPacing(c, pace, live, req.Builders)
	if req.wants(WorkItem) {
		if it, ok := chooseFix(c, items, deps, live, req, frozen, p.eligible); ok {
			return Work{Item: &it, RouteQwen: p.route(it)}, true
		}
	}
	if loopBlocks(c) != "" {
		return Work{}, false
	}
	if AgentLeases(live) >= c.ActiveAgents {
		return chooseLand(c, items, deps, live, req, frozen)
	}
	w, ok := chooseWork(c, p, items, deps, live, turns, orch, reg, req, frozen)
	if len(holds) == 0 || c.ActiveAgents-AgentLeases(live) > len(holds) || (ok && (serves(w, holds) || w.Item != nil && w.Item.Stage == Land)) {
		return w, ok
	}
	// The slots left are held: only held work, if this runner can take some.
	if req.wants(WorkItem) {
		held := req
		held.OnlyResources = nil
		for _, h := range holds {
			if len(req.OnlyResources) == 0 || slices.Contains(req.OnlyResources, h.Resource) {
				held.OnlyResources = append(held.OnlyResources, h.Resource)
			}
		}
		if len(held.OnlyResources) > 0 {
			if it, ok := choosePaced(c, items, deps, live, held, frozen, p.eligible); ok {
				return Work{Item: &it, RouteQwen: p.route(it)}, true
			}
			if p.starved {
				if it, ok := choosePaced(c, items, deps, live, held, frozen, p.fallback); ok {
					return Work{Item: &it, RouteQwen: p.route(it)}, true
				}
			}
		}
	}
	// Land takes no slot, held or not.
	if w, ok := chooseLand(c, items, deps, live, req, frozen); ok {
		return w, true
	}
	return Work{Held: HeldReason(holds)}, false
}

// pacing is a claim's pace (ChooseWorkPaced): whether claude may take another run, which items it
// may take, and which builds go to qwen this run.
type pacing struct {
	pace            Pace
	claudeOK        bool
	eligible, route func(Item) bool
	// fallback is eligible when nothing is (starved): a slow pace takes any claude item, at most
	// max(1, pace.Agents/3) claude runs at once, so pacing slows claims but never starves them (#316).
	fallback func(Item) bool
	starved  bool
}

// newPacing is the pace of a claim from a runner with builders, live being the leases running.
func newPacing(c Control, pace Pace, live []LiveLease, builders []string) pacing {
	_, inUse := usage(live)
	claudeLive := 0
	for _, l := range live {
		if l.Claude {
			claudeLive++
		}
	}
	p := pacing{pace: pace, claudeOK: pace.Level == PaceNormal || pace.Level == PaceSlow && claudeLive < pace.Agents}
	p.route = func(it Item) bool {
		return autoRoutable(it) && slices.Contains(builders, BuilderQwen) && qwenFree(c, inUse)
	}
	p.eligible = func(it Item) bool {
		if !UsesClaude(it) || p.route(it) {
			return true
		}
		return p.claudeOK && (pace.Level == PaceNormal || it.Priority == "P1" || it.Size == "S" || it.Stage == Triage)
	}
	p.starved = pace.Level == PaceSlow && p.claudeOK && claudeLive < max(1, pace.Agents/3)
	p.fallback = func(it Item) bool {
		return p.eligible(it) || p.starved
	}
	return p
}

// AgentLeases is how many of live take an agent slot: all but land's, which runs no agent
// (docs/decisions/2026-10-18-land-takes-no-agent-slot.md).
func AgentLeases(live []LiveLease) int {
	n := 0
	for _, l := range live {
		if l.Stage != Land {
			n++
		}
	}
	return n
}

// chooseLand is the item for land alone, when no agent slot is free for anything else.
func chooseLand(c Control, items []Item, deps map[int64]Stage, live []LiveLease, req ClaimRequest, frozen Frozen) (Work, bool) {
	if !req.wants(WorkItem) {
		return Work{}, false
	}
	it, ok := choose(c, items, deps, live, req, func(it Item) bool { return it.Stage == Land && !frozen.Blocks(it) }, true)
	if !ok {
		return Work{}, false
	}
	return Work{Item: &it}, true
}

func chooseWork(c Control, p pacing, items []Item, deps map[int64]Stage, live []LiveLease, turns []TurnCandidate, orch *OrchCandidate, reg *RegCandidate, req ClaimRequest, frozen Frozen) (Work, bool) {
	if orch != nil && p.claudeOK && req.wants(WorkOrchestrate) && !slices.ContainsFunc(live, func(l LiveLease) bool { return l.Stage == OrchestrateStage }) {
		return Work{Orch: orch}, true
	}
	if regressionFits(c, reg, live, req) {
		return Work{Reg: reg}, true
	}
	var it Item
	okItem := false
	if req.wants(WorkItem) {
		it, okItem = choosePaced(c, items, deps, live, req, frozen, p.eligible)
		if !okItem && p.starved {
			it, okItem = choosePaced(c, items, deps, live, req, frozen, p.fallback)
		}
	}
	var best *TurnCandidate
	if req.wants(WorkPlan) && p.claudeOK {
		for i := range turns {
			t := &turns[i]
			if p.pace.Level != PaceNormal && t.Priority != "P1" {
				continue
			}
			if best == nil || turnBefore(*t, *best) {
				best = t
			}
		}
	}
	switch {
	case best != nil && (!okItem || PriorityRank(best.Priority) <= PriorityRank(it.Priority)):
		return Work{Turn: best}, true
	case okItem:
		return Work{Item: &it, RouteQwen: p.route(it)}, true
	}
	return Work{}, false
}

// UsesClaude reports whether an item's next run is claude's: every stage but land, and a build
// unless the item's builder is qwen.
func UsesClaude(it Item) bool {
	return it.Stage != Land && !(it.Stage == Build && it.Builder == BuilderQwen)
}

func turnBefore(a, b TurnCandidate) bool {
	if pa, pb := PriorityRank(a.Priority), PriorityRank(b.Priority); pa != pb {
		return pa < pb
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.TurnID < b.TurnID
}

var stageOrder = map[Stage]int{Land: 0, Review: 1, Build: 2, Triage: 3, QA: 4}

// Choose picks the item a runner should get, or false when there is nothing for it. items are the
// candidates (callers pass the waiting items; anything claimed or not in a work stage is skipped
// here too); deps are the stages of the items they depend on; live are the leases still running;
// frozen are the repos whose main is red: their items are skipped, except each one's fix, which
// goes first (chooseFix).
func Choose(c Control, items []Item, deps map[int64]Stage, live []LiveLease, req ClaimRequest, frozen Frozen) (Item, bool) {
	return choosePaced(c, items, deps, live, req, frozen, nil)
}

// choosePaced is Choose with one more filter (nil: none), the pace's.
func choosePaced(c Control, items []Item, deps map[int64]Stage, live []LiveLease, req ClaimRequest, frozen Frozen, eligible func(Item) bool) (Item, bool) {
	if it, ok := chooseFix(c, items, deps, live, req, frozen, eligible); ok {
		return it, true
	}
	// 1. Control. Land runs no agent: it takes no agent slot, and gets one when all are busy.
	if loopBlocks(c) != "" {
		return Item{}, false
	}
	full := AgentLeases(live) >= c.ActiveAgents
	return choose(c, items, deps, live, req, func(it Item) bool {
		return !frozen.Blocks(it) && (!full || it.Stage == Land) && (eligible == nil || eligible(it))
	}, true)
}

// chooseFix is the main-red item of a frozen repo, when it waits and this runner may take it: it
// goes before everything, and may take a slot over the active-agents number and its stage's limit
// (the frozen repo's running work holds slots it cannot give back); a stop, 0 active agents, the
// resource limits and review independence still apply.
func chooseFix(c Control, items []Item, deps map[int64]Stage, live []LiveLease, req ClaimRequest, frozen Frozen, eligible func(Item) bool) (Item, bool) {
	if len(frozen) == 0 || c.Stopped || c.ActiveAgents <= 0 {
		return Item{}, false
	}
	return choose(c, items, deps, live, req, func(it Item) bool { return frozen.Fixes(it) && (eligible == nil || eligible(it)) }, false)
}

func choose(c Control, items []Item, deps map[int64]Stage, live []LiveLease, req ClaimRequest, pick func(Item) bool, stageLimits bool) (Item, bool) {
	claimed, _ := usage(live)
	inUse := newLoad(live, req.Runner)

	var best *Item
	for i := range items {
		it := &items[i]
		if !pick(*it) {
			continue
		}
		// 2. Eligible: waiting, in a work stage, what it needs ⊆ capabilities (and, with
		// OnlyResources, needing one of them; land needs none, Needs), on one of its repos.
		if !it.Stage.IsWork() && it.Stage != QA || claimed[it.ID] {
			continue
		}
		if len(req.Stages) > 0 && !slices.Contains(req.Stages, it.Stage) {
			continue
		}
		// A QA run only for a runner that names the qa stage (docs/decisions/2026-12-23-automated-qa.md).
		if it.Stage == QA && (!QAClaimable(*it) || !slices.Contains(req.Stages, QA)) {
			continue
		}
		if !subset(it.Needs(), req.Capabilities) {
			continue
		}
		if !HasRepo(req.Repos, it.Repo) || (it.AvoidRunner != "" && it.AvoidRunner == req.Runner) {
			continue
		}
		if len(req.OnlyResources) > 0 && !slices.ContainsFunc(it.Needs(), func(r string) bool { return slices.Contains(req.OnlyResources, r) }) {
			continue
		}
		// Dependencies: every item it depends on is merged (qa or done). 3. Per-resource limits
		// (on what it needs). 4. Per-stage limits. (itemBlocks, which the flow panel's WaitReason shares.)
		if itemBlocks(c, *it, deps, inUse, stageLimits) != "" {
			continue
		}
		// 5. Review independence.
		if it.Stage == Review && req.Agent != "" && (it.BuilderAgent == req.Agent || it.SecurityAgent == req.Agent) {
			continue
		}
		if best == nil || before(*it, *best) {
			best = it
		}
	}
	if best == nil {
		return Item{}, false
	}
	return *best, true
}

// before is the claim order: priority, then stage (finish work in flight first), then oldest, then id.
func before(a, b Item) bool {
	if pa, pb := PriorityRank(a.Priority), PriorityRank(b.Priority); pa != pb {
		return pa < pb
	}
	if sa, sb := stageOrder[a.Stage], stageOrder[b.Stage]; sa != sb {
		return sa < sb
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.ID < b.ID
}

// Needs is the resources a claim of it takes: its resources in the agent stages, none in land (CI,
// merge and hold run on any runner that lands, #209). The claim's rules, its lease's resources
// (the limits), the slot holds and the unservable flag all go by it.
func (it Item) Needs() []string {
	if it.Stage == Land {
		return nil
	}
	return it.Resources
}

// HasRepo says whether a runner with repos (ClaimRequest.Repos) can run an item on repo: by the
// name as it is, or lowercased (aliases and slug names, as the runner's config matches them). An
// item with no repo (triage routes it) runs anywhere, and a runner that sent no repos predates them.
func HasRepo(repos []string, repo string) bool {
	return repo == "" || len(repos) == 0 || slices.Contains(repos, repo) || slices.Contains(repos, strings.ToLower(strings.TrimSpace(repo)))
}

func subset(need, have []string) bool {
	for _, r := range need {
		if !slices.Contains(have, r) {
			return false
		}
	}
	return true
}

// LeaseVerdict says what to do with a lease at a given time.
type LeaseVerdict int

// The verdicts.
const (
	LeaseLive LeaseVerdict = iota
	// LeaseExpired: no heartbeat within the TTL; the item returns to waiting in its stage.
	LeaseExpired
	// LeaseOvertime: past the max run time; the item goes to needs_you.
	LeaseOvertime
)

func (v LeaseVerdict) String() string {
	return [...]string{"live", "expired", "overtime"}[v]
}

// JudgeLease decides a lease's fate. Overtime wins over expiry when the lease was still alive at
// the cap: a run that went too long is something the user should hear about either way. A lease
// that expired before the cap is expired however late the sweep sees it: its runner went away (a
// host crash, a shutdown) before the run could go long (#592).
func JudgeLease(claimedAt, expiresAt, now time.Time, maxRun time.Duration) LeaseVerdict {
	if cap := claimedAt.Add(maxRun); !now.Before(cap) {
		if expiresAt.Before(cap) {
			return LeaseExpired
		}
		return LeaseOvertime
	}
	if !now.Before(expiresAt) {
		return LeaseExpired
	}
	return LeaseLive
}

// DeviceRunFactor is how much longer a build or QA run that holds a device (the emulator, a Mac's
// simulator) may run than the cap: the APK build, the emulator boot and the Maestro loops eat most
// of a plain cap before the agent can iterate (#150), and QA's walk of every screen does too (#177).
const DeviceRunFactor = 2

// MaxRunFor is the time cap of a run of stage on an item with resources: maxRun (loopd's
// max_run_minutes), times DeviceRunFactor for a build or QA run that needs the emulator or a Mac. The runner
// and loopd's sweep both go by it, so the runner stops (and saves its work) before loopd calls it
// overtime.
func MaxRunFor(maxRun time.Duration, stage Stage, resources []string) time.Duration {
	if (stage == Build || stage == QA) && (slices.Contains(resources, ResourceEmulator) || slices.Contains(resources, ResourceMacOS)) {
		return DeviceRunFactor * maxRun
	}
	return maxRun
}
