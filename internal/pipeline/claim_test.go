package pipeline

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func waiting(id int64, stage Stage, pri string, age time.Duration, res ...string) Item {
	return Item{ID: id, Title: "t", Stage: stage, Priority: pri, Resources: res, CreatedAt: t0.Add(-age)}
}

func onRepo(it Item, repo string) Item {
	it.Repo = repo
	return it
}

func TestChoose(t *testing.T) {
	allCaps := ClaimRequest{Runner: "devbox", Agent: "agent-1", Capabilities: []string{"gpu", "voice", "emulator"}}
	ctl := DefaultControl()
	stopped := DefaultControl()
	stopped.Stopped = true
	paused := DefaultControl()
	paused.ActiveAgents = 0
	two := DefaultControl()
	two.ActiveAgents = 2
	gpu1 := DefaultControl()
	gpu1.Limits = map[string]int{"gpu": 1}

	cases := []struct {
		name  string
		ctl   Control
		items []Item
		live  []LiveLease
		req   ClaimRequest
		want  int64 // 0 = nothing
	}{
		{"empty queue", ctl, nil, nil, allCaps, 0},
		{"stage filter skips other stages", ctl, []Item{waiting(1, Triage, "P1", time.Hour), waiting(2, Build, "P5", 0)}, nil,
			ClaimRequest{Runner: "r", Agent: "a", Stages: []Stage{Build}}, 2},
		{"stage filter with nothing in it", ctl, []Item{waiting(1, Triage, "P1", 0), waiting(2, Review, "P1", 0)}, nil,
			ClaimRequest{Runner: "r", Agent: "a", Stages: []Stage{Build}}, 0},
		{"one triage item", ctl, []Item{waiting(1, Triage, "P3", time.Hour)}, nil, allCaps, 1},

		// 1. control
		{"stopped", stopped, []Item{waiting(1, Triage, "P3", 0)}, nil, allCaps, 0},
		{"active agents 0", paused, []Item{waiting(1, Triage, "P3", 0)}, nil, allCaps, 0},
		{"live leases at active agents", two, []Item{waiting(1, Build, "P3", 0)},
			[]LiveLease{{ItemID: 8, Stage: Build}, {ItemID: 9, Stage: Build}}, allCaps, 0},
		{"live leases below active agents", two, []Item{waiting(1, Build, "P3", 0)},
			[]LiveLease{{ItemID: 8, Stage: Build}}, allCaps, 1},

		// 2. eligibility
		{"not a work stage", ctl, []Item{waiting(1, NeedsYou, "P1", 0), waiting(2, Held, "P1", 0), waiting(3, Done, "P1", 0), waiting(4, Closed, "P1", 0), waiting(5, QA, "P1", 0)}, nil, allCaps, 0},
		{"resources not a subset of caps", ctl, []Item{waiting(1, Build, "P1", 0, "macos")}, nil, allCaps, 0},
		{"resources subset of caps", ctl, []Item{waiting(1, Build, "P1", 0, "gpu", "voice")}, nil, allCaps, 1},
		{"no caps still gets triage", ctl, []Item{waiting(1, Build, "P1", 0, "gpu"), waiting(2, Triage, "P5", 0)}, nil, ClaimRequest{Runner: "r", Agent: "a"}, 2},
		{"no caps gets a build with no resources", ctl, []Item{waiting(1, Build, "P3", 0)}, nil, ClaimRequest{Runner: "r", Agent: "a"}, 1},
		// The runner's repos (#467): an item on a repo the runner has no checkout of waits for one
		// that has it; a runner that sent no repos (it predates them) takes any; a repo-less item
		// (triage routing) goes to any runner.
		{"repos: not the runner's repo", ctl, []Item{onRepo(waiting(1, Build, "P1", 0, "macos"), "o/mobile")}, nil,
			ClaimRequest{Runner: "mbp", Agent: "mbp-1", Capabilities: []string{"macos"}, Repos: []string{"o/server"}}, 0},
		{"repos: the runner's repo", ctl, []Item{onRepo(waiting(1, Build, "P1", 0, "macos"), "o/mobile")}, nil,
			ClaimRequest{Runner: "mbp", Agent: "mbp-1", Capabilities: []string{"macos"}, Repos: []string{"mobile", "o/mobile", "o/server", "server"}}, 1},
		{"repos: an alias or slug name in another case", ctl, []Item{onRepo(waiting(1, Build, "P1", 0), " Mobile")}, nil,
			ClaimRequest{Runner: "mbp", Agent: "mbp-1", Repos: []string{"mobile", "o/mobile"}}, 1},
		{"repos: a runner that sent none takes any", ctl, []Item{onRepo(waiting(1, Build, "P1", 0, "macos"), "o/mobile")}, nil,
			ClaimRequest{Runner: "mbp", Agent: "mbp-1", Capabilities: []string{"macos"}}, 1},
		{"repos: a repo-less triage item goes to any runner", ctl, []Item{waiting(1, Triage, "P1", 0)}, nil,
			ClaimRequest{Runner: "mbp", Agent: "mbp-1", Repos: []string{"o/server"}}, 1},
		{"repos: land checks the repo too", ctl, []Item{onRepo(waiting(1, Land, "P1", 0), "o/mobile"), onRepo(waiting(2, Build, "P5", 0), "o/server")}, nil,
			ClaimRequest{Runner: "mbp", Agent: "mbp-1", Repos: []string{"o/server"}}, 2},
		// A Mac runner (capabilities and only_resources [macos]) takes the items that need macos
		// and leaves everything else to the dev box, whatever its priority.
		{"only: skips an item without the resource", ctl, []Item{waiting(1, Build, "P1", 0), waiting(2, Build, "P5", 0, "macos")}, nil,
			ClaimRequest{Runner: "mbp", Agent: "mbp-1", Capabilities: []string{"macos"}, OnlyResources: []string{"macos"}}, 2},
		{"only: nothing that needs it", ctl, []Item{waiting(1, Build, "P1", 0), waiting(2, Triage, "P1", 0), waiting(3, Review, "P1", 0, "gpu")}, nil,
			ClaimRequest{Runner: "mbp", Agent: "mbp-1", Capabilities: []string{"macos"}, OnlyResources: []string{"macos"}}, 0},
		{"only: one of several", ctl, []Item{waiting(1, Review, "P3", 0, "gpu", "macos")}, nil,
			ClaimRequest{Runner: "r", Agent: "a", Capabilities: []string{"macos", "gpu"}, OnlyResources: []string{"macos"}}, 1},
		// Land (CI, merge, hold) needs none of the item's resources (#209): any runner that takes land
		// lands it, past the resource limits; a Mac runner (only_resources) takes no land.
		{"land: the dev box lands a macos item", ctl, []Item{waiting(1, Land, "P1", 0, "macos")}, nil, allCaps, 1},
		{"land: past the resource limits", ctl, []Item{waiting(1, Land, "P1", 0, "voice")},
			[]LiveLease{{ItemID: 8, Stage: Build, Resources: []string{"voice"}}}, allCaps, 1},
		{"land: still its stage limit", ctl, []Item{waiting(1, Land, "P1", 0, "macos")}, []LiveLease{{ItemID: 7, Stage: Land}, {ItemID: 8, Stage: Land}, {ItemID: 9, Stage: Land}}, allCaps, 0},
		{"land: build of a macos item still needs macos", ctl, []Item{waiting(1, Build, "P1", 0, "macos"), waiting(2, Review, "P1", 0, "macos")}, nil, allCaps, 0},
		{"land: only_resources takes no land", ctl, []Item{waiting(1, Land, "P1", 0, "macos")}, nil,
			ClaimRequest{Runner: "mbp", Agent: "mbp-1", Capabilities: []string{"macos"}, OnlyResources: []string{"macos"}}, 0},
		{"already claimed is skipped", ctl, []Item{waiting(1, Build, "P1", 0), waiting(2, Build, "P2", 0)}, []LiveLease{{ItemID: 1, Stage: Build}}, allCaps, 2},

		// 3. per-resource limits
		{"gpu at limit", ctl, []Item{waiting(1, Build, "P1", 0, "gpu"), waiting(2, Build, "P5", 0)},
			[]LiveLease{{ItemID: 8, Stage: Build, Resources: []string{"gpu"}}, {ItemID: 9, Stage: Review, Resources: []string{"gpu", "voice"}}}, allCaps, 2},
		{"gpu below limit", ctl, []Item{waiting(1, Build, "P1", 0, "gpu")},
			[]LiveLease{{ItemID: 8, Stage: Build, Resources: []string{"gpu"}}}, allCaps, 1},
		{"voice at limit", ctl, []Item{waiting(1, Build, "P1", 0, "gpu", "voice")},
			[]LiveLease{{ItemID: 8, Stage: Build, Resources: []string{"voice"}}}, allCaps, 0},
		// The emulator is locked per harness command, not per run (#145): no limit by default.
		{"emulator has no limit", ctl, []Item{waiting(1, Build, "P1", 0, "emulator")},
			[]LiveLease{{ItemID: 8, Stage: Build, Resources: []string{"emulator"}}}, allCaps, 1},
		{"limits from control", gpu1, []Item{waiting(1, Build, "P1", 0, "gpu")},
			[]LiveLease{{ItemID: 8, Stage: Build, Resources: []string{"gpu"}}}, allCaps, 0},
		{"unlimited resource", ctl, []Item{waiting(1, Build, "P1", 0, "macos")},
			[]LiveLease{{ItemID: 8, Stage: Build, Resources: []string{"macos"}}}, ClaimRequest{Runner: "mac", Agent: "a", Capabilities: []string{"macos"}}, 1},

		// 4. per-stage limits
		{"triage at limit", ctl, []Item{waiting(1, Triage, "P1", 0), waiting(2, Build, "P5", 0)},
			[]LiveLease{{ItemID: 8, Stage: Triage}}, allCaps, 2},
		{"review at limit", ctl, []Item{waiting(1, Review, "P1", 0)},
			[]LiveLease{{ItemID: 8, Stage: Review}, {ItemID: 9, Stage: Review}}, allCaps, 0},
		{"review below limit", ctl, []Item{waiting(1, Review, "P1", 0)},
			[]LiveLease{{ItemID: 8, Stage: Review}}, allCaps, 1},
		{"land below limit", ctl, []Item{waiting(1, Land, "P1", 0)},
			[]LiveLease{{ItemID: 8, Stage: Land}, {ItemID: 9, Stage: Land}}, allCaps, 1},
		{"land at limit", ctl, []Item{waiting(1, Land, "P1", 0)},
			[]LiveLease{{ItemID: 7, Stage: Land}, {ItemID: 8, Stage: Land}, {ItemID: 9, Stage: Land}}, allCaps, 0},
		{"build limited only by active agents", ctl, []Item{waiting(1, Build, "P1", 0)},
			[]LiveLease{{ItemID: 7, Stage: Build}, {ItemID: 8, Stage: Build}, {ItemID: 9, Stage: Build}}, allCaps, 1},

		// 5. review independence
		{"builder cannot review", ctl, []Item{{ID: 1, Stage: Review, Priority: "P1", BuilderAgent: "agent-1", CreatedAt: t0}, waiting(2, Build, "P5", 0)}, nil, allCaps, 2},
		{"another agent can review", ctl, []Item{{ID: 1, Stage: Review, Priority: "P1", BuilderAgent: "agent-2", CreatedAt: t0}}, nil, allCaps, 1},
		{"the agent that asked for the security review cannot be it", ctl, []Item{{ID: 1, Stage: Review, Priority: "P1", Risk: RiskHold, BuilderAgent: "agent-2", SecurityAgent: "agent-1", CreatedAt: t0}, waiting(2, Build, "P5", 0)}, nil, allCaps, 2},
		{"builder may build again", ctl, []Item{{ID: 1, Stage: Build, Priority: "P1", BuilderAgent: "agent-1", CreatedAt: t0}}, nil, allCaps, 1},

		// 6. order
		{"priority first", ctl, []Item{waiting(1, Land, "P3", time.Hour), waiting(2, Triage, "P2", 0)}, nil, allCaps, 2},
		{"P1 before P5", ctl, []Item{waiting(1, Build, "P5", 48*time.Hour), waiting(2, Build, "P1", 0)}, nil, allCaps, 2},
		{"then stage: land before review", ctl, []Item{waiting(1, Review, "P3", time.Hour), waiting(2, Land, "P3", 0)}, nil, allCaps, 2},
		{"then stage: review before build", ctl, []Item{waiting(1, Build, "P3", time.Hour), waiting(2, Review, "P3", 0)}, nil, allCaps, 2},
		{"then stage: build before triage", ctl, []Item{waiting(1, Triage, "P3", time.Hour), waiting(2, Build, "P3", 0)}, nil, allCaps, 2},
		{"then oldest", ctl, []Item{waiting(1, Build, "P3", time.Minute), waiting(2, Build, "P3", time.Hour)}, nil, allCaps, 2},
		{"then id", ctl, []Item{waiting(3, Build, "P3", time.Hour), waiting(2, Build, "P3", time.Hour)}, nil, allCaps, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Choose(tc.ctl, tc.items, nil, tc.live, tc.req, nil)
			if tc.want == 0 {
				if ok {
					t.Fatalf("want nothing, got item %d", got.ID)
				}
				return
			}
			if !ok || got.ID != tc.want {
				t.Fatalf("want item %d, got %d (ok=%v)", tc.want, got.ID, ok)
			}
		})
	}
}

func TestJudgeLease(t *testing.T) {
	maxRun := 45 * time.Minute
	cases := []struct {
		name             string
		claimed, expires time.Time
		now              time.Time
		want             LeaseVerdict
	}{
		{"fresh", t0, t0.Add(5 * time.Minute), t0.Add(time.Minute), LeaseLive},
		{"just before expiry", t0, t0.Add(5 * time.Minute), t0.Add(5*time.Minute - time.Nanosecond), LeaseLive},
		{"at expiry", t0, t0.Add(5 * time.Minute), t0.Add(5 * time.Minute), LeaseExpired},
		{"heartbeats kept it alive", t0, t0.Add(44 * time.Minute), t0.Add(40 * time.Minute), LeaseLive},
		{"past max run", t0, t0.Add(50 * time.Minute), t0.Add(45 * time.Minute), LeaseOvertime},
		{"heartbeated past max run, then expired", t0, t0.Add(47 * time.Minute), t0.Add(50 * time.Minute), LeaseOvertime},
		{"alive at max run", t0, t0.Add(45 * time.Minute), t0.Add(46 * time.Minute), LeaseOvertime},
		// The runner went away before the cap (a host crash, #592): it is expired however late
		// the sweep sees it, so the item goes back to its queue, not to the user.
		{"expired before max run, swept after it", t0, t0.Add(30 * time.Minute), t0.Add(46 * time.Minute), LeaseExpired},
		{"outage of hours", t0, t0.Add(6 * time.Minute), t0.Add(7*time.Hour + 20*time.Minute), LeaseExpired},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := JudgeLease(c.claimed, c.expires, c.now, maxRun); got != c.want {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

// The last free agent slot is held for an only_resources runner (a Mac's) while it is around and
// has an item it can take now, unless the claim takes that item itself (#192).
func TestSlotHold(t *testing.T) {
	two := DefaultControl()
	two.ActiveAgents = 2
	three := DefaultControl()
	three.ActiveAgents = 3
	mac1 := DefaultControl()
	mac1.ActiveAgents = 3
	mac1.Limits = map[string]int{"macos": 1}
	devbox := ClaimRequest{Runner: "devbox", Agent: "devbox-1", Capabilities: []string{"gpu", "voice", "emulator"}}
	macReq := ClaimRequest{Runner: "mbp", Agent: "mbp-1", Capabilities: []string{"macos"}, OnlyResources: []string{"macos"}}
	mbp := RunnerSeen{Name: "mbp", Capabilities: []string{"macos"}, OnlyResources: []string{"macos"}, PollSeconds: 30, LastSeen: t0.Add(-10 * time.Second)}
	iosBox := RunnerSeen{Name: "mini", Capabilities: []string{"ios"}, OnlyResources: []string{"ios"}, LastSeen: t0.Add(-10 * time.Second)}
	quiet := mbp
	quiet.LastSeen = t0.Add(-61 * time.Second) // more than 2 × 30 s ago
	fast := mbp
	fast.PollSeconds, fast.LastSeen = 5, t0.Add(-11*time.Second)
	macBR := mbp // the runbook's Mac: build and review, landing stays on the dev box
	macBR.Stages = []Stage{Build, Review}
	devboxSeen := RunnerSeen{Name: "devbox", Capabilities: []string{"gpu"}, LastSeen: t0}
	oneLive := []LiveLease{{ItemID: 9, Stage: Build}}
	macItem := waiting(2, Build, "P4", 0, "macos")
	plain := waiting(1, Build, "P1", time.Hour)
	deps := map[int64]Stage{7: Build}
	blocked := macItem
	blocked.DependsOn = []int64{7}

	cases := []struct {
		name    string
		ctl     Control
		items   []Item
		live    []LiveLease
		runners []RunnerSeen
		req     ClaimRequest
		holds   []string // the held resources
		want    int64    // the item the claim takes, 0: nothing
	}{
		{"the dev box is refused the last slot", two, []Item{plain, macItem}, oneLive, []RunnerSeen{mbp, devboxSeen}, devbox, []string{"macos"}, 0},
		{"a dev box with macos takes the held item", two, []Item{plain, macItem}, oneLive, []RunnerSeen{mbp},
			ClaimRequest{Runner: "devbox", Agent: "devbox-1", Capabilities: []string{"gpu", "macos"}}, []string{"macos"}, 2},
		{"the Mac takes it", two, []Item{plain, macItem}, oneLive, []RunnerSeen{mbp, devboxSeen}, macReq, []string{"macos"}, 2},
		{"(a) the Mac runner has gone quiet", two, []Item{plain, macItem}, oneLive, []RunnerSeen{quiet}, devbox, nil, 1},
		{"(a) the window is the runner's own poll interval", two, []Item{plain, macItem}, oneLive, []RunnerSeen{fast}, devbox, nil, 1},
		{"(a) a runner without only_resources holds nothing", two, []Item{plain, macItem}, oneLive,
			[]RunnerSeen{{Name: "both", Capabilities: []string{"macos", "gpu"}, LastSeen: t0}}, devbox, nil, 1},
		{"(b) the macos item is in land and the Mac takes build and review", two, []Item{plain, waiting(2, Land, "P4", 0, "macos")}, oneLive, []RunnerSeen{macBR, devboxSeen}, devbox, nil, 1},
		{"(b) the macos item is in land and the Mac takes every stage", two, []Item{plain, waiting(2, Land, "P4", 0, "macos")}, oneLive, []RunnerSeen{mbp, devboxSeen}, devbox, nil, 1},
		{"(c) the dev box lands a macos item past the held slot", two, []Item{macItem, waiting(3, Land, "P1", 0, "macos")}, oneLive, []RunnerSeen{mbp, devboxSeen}, devbox, []string{"macos"}, 3},
		{"(b) the macos item is in triage and the Mac takes build and review", two, []Item{plain, waiting(2, Triage, "P4", 0, "macos")}, oneLive, []RunnerSeen{macBR, devboxSeen}, devbox, nil, 1},
		{"(b) the macos item is in one of the Mac's stages", two, []Item{plain, macItem}, oneLive, []RunnerSeen{macBR, devboxSeen}, devbox, []string{"macos"}, 0},
		{"(b) no macos item", two, []Item{plain}, oneLive, []RunnerSeen{mbp}, devbox, nil, 1},
		{"(b) the macos item waits on a dependency", two, []Item{plain, blocked}, oneLive, []RunnerSeen{mbp}, devbox, nil, 1},
		{"(b) the macos item is leased", two, []Item{plain, macItem}, []LiveLease{{ItemID: 2, Stage: Build, Resources: []string{"macos"}}}, []RunnerSeen{mbp}, devbox, nil, 1},
		{"(b) at the macos limit", mac1, []Item{plain, waiting(3, Build, "P4", 0, "macos")},
			[]LiveLease{{ItemID: 2, Stage: Build, Resources: []string{"macos"}}, {ItemID: 9, Stage: Build}}, []RunnerSeen{mbp}, devbox, nil, 1},
		{"(c) a claimant whose best item needs macos", two, []Item{waiting(1, Build, "P5", 0), macItem}, oneLive, []RunnerSeen{mbp},
			ClaimRequest{Runner: "big", Agent: "big-1", Capabilities: []string{"macos"}}, []string{"macos"}, 2},
		{"not the last slot", three, []Item{plain, macItem}, oneLive, []RunnerSeen{mbp}, devbox, []string{"macos"}, 1},
		{"no free slot holds nothing", two, []Item{plain, macItem}, []LiveLease{{ItemID: 8, Stage: Build}, {ItemID: 9, Stage: Build}}, []RunnerSeen{mbp}, devbox, nil, 0},
		{"two resources hold a slot each", three, []Item{plain, macItem, waiting(3, Build, "P4", 0, "ios")}, oneLive,
			[]RunnerSeen{mbp, iosBox}, devbox, []string{"ios", "macos"}, 0},
		{"two resources, the ios runner takes its own", three, []Item{plain, macItem, waiting(3, Build, "P4", 0, "ios")}, oneLive,
			[]RunnerSeen{mbp, iosBox}, ClaimRequest{Runner: "mini", Agent: "mini-1", Capabilities: []string{"ios"}, OnlyResources: []string{"ios"}}, []string{"ios", "macos"}, 3},
		{"two resources, one free slot holds one", two, []Item{plain, macItem, waiting(3, Build, "P4", 0, "ios")}, oneLive,
			[]RunnerSeen{mbp, iosBox}, devbox, []string{"ios"}, 0},
		{"one runner for two resources holds a slot each", three, []Item{plain, macItem, waiting(3, Build, "P4", 0, "ios")}, oneLive,
			[]RunnerSeen{{Name: "mac", Capabilities: []string{"ios", "macos"}, OnlyResources: []string{"ios", "macos"}, LastSeen: t0}}, devbox, []string{"ios", "macos"}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			holds := SlotHolds(tc.ctl, Pace{}, tc.items, deps, tc.live, tc.runners, nil, t0)
			var got []string
			for _, h := range holds {
				got = append(got, h.Resource)
			}
			if !slices.Equal(got, tc.holds) {
				t.Fatalf("holds %+v, want %v", holds, tc.holds)
			}
			w, ok := ChooseWork(tc.ctl, tc.items, deps, tc.live, nil, nil, nil, holds, tc.req, nil)
			var id int64
			if ok {
				id = w.Item.ID
			}
			if id != tc.want {
				t.Fatalf("claimed #%d (ok %v, held %q), want #%d", id, ok, w.Held, tc.want)
			}
			if tc.want == 0 && len(tc.holds) > 0 && !strings.HasSuffix(w.Held, " held for "+strings.Join(tc.holds, ", ")+" work") {
				t.Fatalf("reason %q", w.Held)
			}
		})
	}
}

// A macos item in a frozen repo can't be claimed, so it holds nothing; the repo's fix still does.
func TestSlotHoldFrozen(t *testing.T) {
	two := DefaultControl()
	two.ActiveAgents = 2
	mbp := RunnerSeen{Name: "mbp", Capabilities: []string{"macos"}, OnlyResources: []string{"macos"}, LastSeen: t0}
	live := []LiveLease{{ItemID: 9, Stage: Build}}
	macItem := waiting(2, Build, "P4", 0, "macos")
	macItem.Repo = "o/mac"
	if h := SlotHolds(two, Pace{}, []Item{macItem}, nil, live, []RunnerSeen{mbp}, Frozen{"o/mac": 5}, t0); len(h) != 0 {
		t.Fatalf("frozen: holds %+v, want none", h)
	}
	if h := SlotHolds(two, Pace{}, []Item{macItem}, nil, live, []RunnerSeen{mbp}, Frozen{"o/mac": 2}, t0); len(h) != 1 || h[0].ItemID != 2 {
		t.Fatalf("the fix: holds %+v, want macos #2", h)
	}
}

// A held slot is held from turns too: a plan or orchestrate turn takes a slot like an item.
func TestSlotHoldTurns(t *testing.T) {
	two := DefaultControl()
	two.ActiveAgents = 2
	holds := []SlotHold{{Resource: "macos", Runner: "mbp", ItemID: 2}}
	req := ClaimRequest{Runner: "devbox", Agent: "a", Kinds: []string{WorkItem, WorkPlan, WorkOrchestrate}}
	turns := []TurnCandidate{{TurnID: 5, PlanID: 5, Priority: "P1", CreatedAt: t0}}
	if w, ok := ChooseWork(two, nil, nil, []LiveLease{{ItemID: 9, Stage: Build}}, turns, &OrchCandidate{}, nil, holds, req, nil); ok {
		t.Fatalf("got %+v, want nothing", w)
	}
}

// Land runs no agent (#210): a land lease takes no agent slot, and a land claim goes through when
// every agent slot is busy or the last one is held for a resource. The land limit still applies.
func TestLandTakesNoAgentSlot(t *testing.T) {
	ctl := DefaultControl() // 4 active agents, land limit 3
	landReq := ClaimRequest{Runner: "devbox", Agent: "devbox-land", Stages: []Stage{Land}}
	agentReq := ClaimRequest{Runner: "devbox", Agent: "devbox-1", Stages: []Stage{Triage, Build, Review}}
	anyReq := ClaimRequest{Runner: "devbox", Agent: "devbox-1"}
	agents := []LiveLease{{ItemID: 11, Stage: Build}, {ItemID: 12, Stage: Build}, {ItemID: 13, Stage: Review}, {ItemID: 14, Stage: Triage}}
	landing := append(slices.Clone(agents[:3]), LiveLease{ItemID: 15, Stage: Land})
	threeLanding := append(slices.Clone(agents), LiveLease{ItemID: 15, Stage: Land}, LiveLease{ItemID: 16, Stage: Land}, LiveLease{ItemID: 17, Stage: Land})
	mbp := RunnerSeen{Name: "mbp", Capabilities: []string{"macos"}, OnlyResources: []string{"macos"}, LastSeen: t0}
	landMac := mbp
	landMac.Stages = []Stage{Land}
	land := waiting(1, Land, "P1", time.Hour)
	build := waiting(2, Build, "P3", 0)
	mac := waiting(3, Build, "P4", 0, "macos")
	macLand := waiting(4, Land, "P1", 0, "macos")

	cases := []struct {
		name    string
		items   []Item
		live    []LiveLease
		runners []RunnerSeen
		req     ClaimRequest
		holds   []string
		want    int64
	}{
		{"every agent slot busy: the land lane lands", []Item{land, build}, agents, nil, landReq, nil, 1},
		{"every agent slot busy: an any-stage claim gets only land", []Item{build, land}, agents, nil, anyReq, nil, 1},
		{"every agent slot busy: the agent lane gets nothing", []Item{land, build}, agents, nil, agentReq, nil, 0},
		{"the last slot held for macos: the land lane lands", []Item{land, build, mac}, agents[:3], []RunnerSeen{mbp}, landReq, []string{"macos"}, 1},
		{"the last slot held for macos: the agent lane is refused", []Item{land, build, mac}, agents[:3], []RunnerSeen{mbp}, agentReq, []string{"macos"}, 0},
		{"a live land lease takes no agent slot", []Item{build}, landing, nil, agentReq, nil, 2},
		{"a live land lease does not make the last slot", []Item{build, mac}, append(slices.Clone(agents[:2]), LiveLease{ItemID: 15, Stage: Land}), []RunnerSeen{mbp}, agentReq, []string{"macos"}, 2},
		{"at the land limit with agent slots full", []Item{waiting(5, Land, "P1", 0), build}, threeLanding, nil, landReq, nil, 0},
		{"at the land limit, the agent lane is still capped", []Item{build}, threeLanding, nil, agentReq, nil, 0},
		{"a macos item in land holds no agent slot", []Item{build, macLand}, agents[:3], []RunnerSeen{mbp}, agentReq, nil, 2},
		{"a land-only Mac holds no agent slot", []Item{build, mac}, agents[:3], []RunnerSeen{landMac}, agentReq, nil, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			holds := SlotHolds(ctl, Pace{}, tc.items, nil, tc.live, tc.runners, nil, t0)
			var got []string
			for _, h := range holds {
				got = append(got, h.Resource)
			}
			if !slices.Equal(got, tc.holds) {
				t.Fatalf("holds %+v, want %v", holds, tc.holds)
			}
			w, ok := ChooseWork(ctl, tc.items, nil, tc.live, nil, nil, nil, holds, tc.req, nil)
			var id int64
			if ok {
				id = w.Item.ID
			}
			if id != tc.want {
				t.Fatalf("claimed #%d (ok %v, held %q), want #%d", id, ok, w.Held, tc.want)
			}
			if it, ok := Choose(ctl, tc.items, nil, tc.live, tc.req, nil); len(tc.holds) == 0 && (ok && it.ID != tc.want || !ok && tc.want != 0) {
				t.Fatalf("Choose: #%d (ok %v), want #%d", it.ID, ok, tc.want)
			}
		})
	}
	stopped := ctl
	stopped.Stopped = true
	if w, ok := ChooseWork(stopped, []Item{land}, nil, agents, nil, nil, nil, nil, landReq, nil); ok {
		t.Fatalf("stopped: got %+v, want nothing", w)
	}
}

// #213, as diagnosed on 2026-10-18: six builds fill all six agent slots, a Mac runner (build and
// review only) is around, and three approved items wait in land, one of them needing macos. The
// dev box's land lanes claim all three, one after another, up to the land limit of 3; a fourth
// waits for one of them to end.
func TestLandProceedsPastSixBuilds(t *testing.T) {
	ctl := DefaultControl()
	ctl.ActiveAgents = 6
	var live []LiveLease
	for i := range 6 {
		live = append(live, LiveLease{ItemID: int64(10 + i), Stage: Build})
	}
	macBR := RunnerSeen{Name: "mbp", Capabilities: []string{"macos"}, OnlyResources: []string{"macos"}, Stages: []Stage{Build, Review}, LastSeen: t0}
	items := []Item{waiting(1, Land, "P2", 0), waiting(2, Land, "P2", 0, "macos"), waiting(3, Land, "P3", 0), waiting(4, Land, "P3", 0), waiting(5, Build, "P1", 0, "macos")}
	devboxLand := ClaimRequest{Runner: "devbox", Agent: "devbox-land", Capabilities: []string{"gpu"}, Stages: []Stage{Land}}
	for _, want := range []int64{1, 2, 3} {
		holds := SlotHolds(ctl, Pace{}, items, nil, live, []RunnerSeen{macBR}, nil, t0)
		w, ok := ChooseWork(ctl, items, nil, live, nil, nil, nil, holds, devboxLand, nil)
		if !ok || w.Item.ID != want {
			t.Fatalf("land claim: %+v (ok %v), want #%d", w, ok, want)
		}
		live = append(live, LiveLease{ItemID: want, Stage: Land, Resources: w.Item.Needs()})
	}
	if w, ok := ChooseWork(ctl, items, nil, live, nil, nil, nil, nil, devboxLand, nil); ok {
		t.Fatalf("over the land limit: got %+v", w)
	}
	if holds := SlotHolds(ctl, Pace{}, items, nil, live, []RunnerSeen{macBR}, nil, t0); len(holds) != 0 {
		t.Fatalf("with every agent slot busy nothing is held: %+v", holds)
	}
}

func TestActivityLockWait(t *testing.T) {
	var none *Activity
	for _, c := range []struct {
		a    *Activity
		want time.Duration
	}{
		{none, 0},
		{&Activity{}, 0},
		{&Activity{LockWaitS: 600}, 10 * time.Minute},
		{&Activity{LockWaitS: 10 * 3600}, MaxLockWaitAllowance}, // a runner cannot keep a lease forever
		{&Activity{LockWaitS: 1 << 62}, MaxLockWaitAllowance},
	} {
		if got := c.a.LockWait(); got != c.want {
			t.Errorf("%+v: got %s, want %s", c.a, got, c.want)
		}
	}
	if err := (Activity{Phase: "verify", LockWaitS: -1}).Validate(); err == nil {
		t.Error("a negative lock wait passed")
	}
}

// An emulator item holds the emulator only while a harness command runs (#145): one runner with
// free slots claims a second emulator item while it runs the first; the capability is still
// needed, and emulator_total, when set, still caps them.
func TestEmulatorItemsShareARunner(t *testing.T) {
	ctl := DefaultControl()
	capped := DefaultControl()
	capped.Limits = map[string]int{"emulator_total": 1}
	items := []Item{waiting(1, Build, "P2", time.Hour, "emulator"), waiting(2, Build, "P2", 0, "emulator")}
	devbox := ClaimRequest{Runner: "devbox", Agent: "a", Capabilities: []string{"emulator"}}
	onDevbox := []LiveLease{{ItemID: 1, Runner: "devbox", Stage: Build, Resources: []string{"emulator"}}}
	for _, c := range []struct {
		name string
		ctl  Control
		req  ClaimRequest
		want int64
	}{
		{"the busy runner takes the second one", ctl, devbox, 2},
		{"the capability is still needed", ctl, ClaimRequest{Runner: "web", Agent: "b"}, 0},
		{"a total still caps them", capped, devbox, 0},
	} {
		got, ok := Choose(c.ctl, items, nil, onDevbox, c.req, nil)
		if !ok && c.want != 0 || ok && got.ID != c.want {
			t.Errorf("%s: got %d (ok %v), want %d", c.name, got.ID, ok, c.want)
		}
	}
	if got := WaitReason(ctl, Pace{Agents: 4}, items[1], nil, onDevbox, nil, nil, nil, nil, map[string]int{"emulator": 1}); got != WaitReady {
		t.Errorf("WaitReason %q, want ready", got)
	}
}

// A resource's limit is each runner's own (TotalSuffix): with emulator:1 (a limit the user sets;
// none by default since #145), the dev box and the mini each run an emulator item at once; a
// runner at its own limit waits; "emulator_total" caps the resource across runners; the flow
// panel reads a resource as full when every runner offering it is.
func TestResourceLimitsPerRunner(t *testing.T) {
	ctl := DefaultControl()
	ctl.Limits = map[string]int{"emulator": 1}
	capped := DefaultControl()
	capped.Limits = map[string]int{"emulator": 1, "emulator_total": 1}
	items := []Item{waiting(1, Build, "P2", time.Hour, "emulator"), waiting(2, Build, "P2", 0, "emulator")}
	devbox := ClaimRequest{Runner: "devbox", Agent: "a", Capabilities: []string{"emulator"}}
	mini := ClaimRequest{Runner: "mini", Agent: "b", Capabilities: []string{"emulator"}}
	onDevbox := []LiveLease{{ItemID: 1, Runner: "devbox", Stage: Build, Resources: []string{"emulator"}}}
	for _, c := range []struct {
		name string
		ctl  Control
		live []LiveLease
		req  ClaimRequest
		want int64
	}{
		{"the first runner gets one", ctl, nil, devbox, 1},
		{"the other runner gets one at once", ctl, onDevbox, mini, 2},
		{"the busy runner waits for its own emulator", ctl, onDevbox, devbox, 0},
		{"a total caps it across runners", capped, onDevbox, mini, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := Choose(c.ctl, items, nil, c.live, c.req, nil)
			if !ok && c.want != 0 || ok && got.ID != c.want {
				t.Errorf("got %d (ok %v), want %d", got.ID, ok, c.want)
			}
		})
	}
	it := items[1]
	for _, c := range []struct {
		name    string
		ctl     Control
		offered map[string]int
		want    string
	}{
		{"another runner offers one", ctl, map[string]int{"emulator": 2}, WaitReady},
		{"the only runner is busy", ctl, map[string]int{"emulator": 1}, LimitReason("emulator", 1)},
		{"the total is reached", capped, map[string]int{"emulator": 2}, LimitReason("emulator_total", 1)},
	} {
		if got := WaitReason(c.ctl, Pace{Agents: 4}, it, nil, onDevbox, nil, nil, nil, nil, c.offered); got != c.want {
			t.Errorf("%s: WaitReason %q, want %q", c.name, got, c.want)
		}
	}
}

// An overtime run is lock-bound when, without its whole lock wait, it is inside the cap.
func TestLockBound(t *testing.T) {
	const capMin = 45
	for _, c := range []struct {
		name       string
		a          *Activity
		ranMinutes int
		want       bool
	}{
		{"no activity", nil, 80, false},
		{"no lock wait", &Activity{}, 80, false},
		{"40 of 76 minutes waiting", &Activity{LockWaitS: 40 * 60}, 76, true},
		{"10 of 55 minutes waiting: 45 working", &Activity{LockWaitS: 10 * 60}, 55, false},
		{"a huge wait does not overflow", &Activity{LockWaitS: 1 << 62}, 80, true},
	} {
		if got := LockBound(c.a, t0, t0.Add(time.Duration(c.ranMinutes)*time.Minute), capMin*time.Minute); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// gpu is the house's one live model, not each machine's own: the default gpu_total keeps a second
// GPU runner from doubling its load (docs/decisions/2026-12-24-runner-self-care.md).
func TestDefaultGPUTotalCapsAcrossRunners(t *testing.T) {
	ctl := DefaultControl()
	items := []Item{waiting(3, Build, "P2", 0, "gpu")}
	live := []LiveLease{
		{ItemID: 1, Runner: "devbox", Stage: Build, Resources: []string{"gpu"}},
		{ItemID: 2, Runner: "devbox", Stage: Build, Resources: []string{"gpu"}},
	}
	mini := ClaimRequest{Runner: "mini", Agent: "b", Capabilities: []string{"gpu"}}
	if got, ok := Choose(ctl, items, nil, live, mini, nil); ok {
		t.Fatalf("a third gpu lease on another runner: got #%d", got.ID)
	}
	if got, ok := Choose(ctl, items, nil, live[:1], mini, nil); !ok || got.ID != 3 {
		t.Fatalf("the second gpu lease: got #%d (ok %v)", got.ID, ok)
	}
}

func TestMaxRunFor(t *testing.T) {
	cap := 45 * time.Minute
	for _, c := range []struct {
		stage Stage
		res   []string
		want  time.Duration
	}{
		{Build, []string{ResourceEmulator}, 90 * time.Minute},
		{Build, []string{"gpu", ResourceMacOS}, 90 * time.Minute},
		{Build, nil, cap},
		{Build, []string{"gpu"}, cap},
		{Review, []string{ResourceEmulator}, cap},
		{QA, []string{ResourceEmulator}, 90 * time.Minute},
		{QA, []string{ResourceMacOS}, 90 * time.Minute},
		{QA, nil, cap},
	} {
		if got := MaxRunFor(cap, c.stage, c.res); got != c.want {
			t.Errorf("MaxRunFor(%s, %v) = %s, want %s", c.stage, c.res, got, c.want)
		}
	}
}
