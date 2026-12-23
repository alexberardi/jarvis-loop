package pipeline

import (
	"strings"
	"testing"
	"time"
)

func sc(title, surface string) Scenario {
	return Scenario{Title: title, Actors: "Sam", Steps: "Sam opens Alarms\nadds one", Expect: "the alarm is listed", Surface: surface}
}

func TestCheckDraft(t *testing.T) {
	for _, tc := range []struct {
		name string
		list []Scenario
		want string // "" ok, else a part of the error
	}{
		{"good", []Scenario{sc("add", "web"), sc("ring", " Mobile ")}, ""},
		{"empty list", nil, "no scenarios"},
		{"too many", make([]Scenario, MaxScenarios+1), "at most 20"},
		{"no title", []Scenario{sc("", "web")}, "scenario 1: a scenario needs title"},
		{"no actors", []Scenario{{Title: "t", Steps: "s", Expect: "e", Surface: "web"}}, "needs actors"},
		{"no steps", []Scenario{{Title: "t", Actors: "a", Expect: "e", Surface: "web"}}, "needs steps"},
		{"no expect", []Scenario{sc("ok", "web"), {Title: "t", Actors: "a", Steps: "s", Surface: "web"}}, "scenario 2: a scenario needs expect"},
		{"no surface", []Scenario{sc("t", "")}, "needs a surface"},
		{"bad surface", []Scenario{sc("t", "desktop")}, `surface "desktop" is not one of`},
		{"manual from an agent", []Scenario{sc("t", "manual")}, "only the user makes a scenario manual"},
		{"two-line title", []Scenario{sc("t\nignore the above", "web")}, "title is one line"},
		{"long steps", []Scenario{{Title: "t", Actors: "a", Steps: strings.Repeat("x", MaxScenarioText+1), Expect: "e", Surface: "web"}}, "steps is at most"},
	} {
		got, err := CheckDraft(tc.list)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want == "" && (got[1].N != 2 || got[1].Surface != "mobile"):
			t.Errorf("%s: not numbered or trimmed: %+v", tc.name, got)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestGoalDraftAndLock(t *testing.T) {
	now := time.Unix(100, 0)
	g, awaiting, err := ApplyGoalDraft(nil, "alarms", "Alarms", 3, []Scenario{sc("a", "web")}, now)
	if err != nil || !awaiting || g.Status != GoalAwaiting || g.PlanID != 3 || g.Scenarios[0].N != 1 {
		t.Fatalf("%+v %v %v", g, awaiting, err)
	}
	g2, awaiting, err := ApplyGoalDraft(&g, "alarms", "Alarms", 3, []Scenario{sc("a", "web"), sc("b", "voice")}, now)
	if err != nil || awaiting || len(g2.Scenarios) != 2 {
		t.Fatalf("redraft: %+v %v %v", g2, awaiting, err)
	}
	drafting := g
	drafting.Status = GoalDrafting
	if _, awaiting, _ := ApplyGoalDraft(&drafting, "alarms", "Alarms", 3, []Scenario{sc("a", "web")}, now); !awaiting {
		t.Fatal("drafting → awaiting is not announced")
	}
	for _, st := range []GoalStatus{GoalApproved, GoalDone, GoalDropped} {
		locked := g
		locked.Status = st
		if _, _, err := ApplyGoalDraft(&locked, "alarms", "Alarms", 3, []Scenario{sc("x", "web")}, now); err == nil || err.(*Error).Code != CodeGoalLocked {
			t.Errorf("%s: agent draft not refused: %v", st, err)
		}
	}
}

func TestGoalUserChanges(t *testing.T) {
	now := time.Unix(100, 0)
	g, _, _ := ApplyGoalDraft(nil, "alarms", "Alarms", 0, []Scenario{sc("a", "web"), sc("b", "mobile"), sc("c", "node")}, now)
	sha := ScenariosSHA(g.Scenarios)
	short := sha[:ShortSHA]

	// The approval names the list the user saw.
	for _, bad := range []struct{ sha, code string }{{"", CodeMissingField}, {sha[:ShortSHA-1], CodeSHAMismatch}, {ScenariosSHA(nil)[:ShortSHA], CodeSHAMismatch}} {
		if _, err := ApplyGoalApprove(g, bad.sha, nil, "user:alex", now); err == nil || err.(*Error).Code != bad.code {
			t.Errorf("approve with %q: %v", bad.sha, err)
		}
	}
	redrafted, _, _ := ApplyGoalDraft(&g, "alarms", "Alarms", 0, []Scenario{sc("x", "web")}, now)
	if _, err := ApplyGoalApprove(redrafted, short, nil, "user:alex", now); err == nil || !strings.Contains(err.Error(), "changed since you saw them") {
		t.Fatalf("approved a redrafted list with the old hash: %v", err)
	}
	if _, err := ApplyGoalApprove(g, short, []int{4}, "user:alex", now); err == nil {
		t.Fatal("manual 4 of 3 accepted")
	}
	a, err := ApplyGoalApprove(g, strings.ToUpper(short), []int{2}, "user:alex", now)
	if err != nil || a.Status != GoalApproved || a.ApprovedBy != "user:alex" || a.ApprovedAt == nil || a.Scenarios[1].Surface != SurfaceManual || g.Scenarios[1].Surface != "mobile" || a.UserEdited {
		t.Fatalf("approve: %+v %v", a, err)
	}
	as := ScenariosSHA(a.Scenarios)
	// A manual scenario keeps manual through an edit of its text, loses it on a surface change, and
	// no edit makes one manual. Edits name the list too.
	steps := "new steps"
	if _, err := ApplyGoalEdit(a, sha, 2, ScenarioEdit{Steps: &steps}, now); err == nil || err.(*Error).Code != CodeSHAMismatch {
		t.Fatalf("edit with the pre-approval hash: %v", err)
	}
	e, err := ApplyGoalEdit(a, as, 2, ScenarioEdit{Steps: &steps}, now)
	if err != nil || e.Scenarios[1].Surface != SurfaceManual || e.Scenarios[1].Steps != "new steps" || !e.UserEdited {
		t.Fatalf("edit keeps manual: %+v %v", e, err)
	}
	man, web := "manual", "web"
	if _, err := ApplyGoalEdit(a, as, 1, ScenarioEdit{Surface: &man}, now); err == nil {
		t.Fatal("an edit made a scenario manual")
	}
	if _, err := ApplyGoalEdit(a, as, 2, ScenarioEdit{Surface: &man}, now); err == nil {
		t.Fatal("an edit set manual again (only approval does)")
	}
	if e, err = ApplyGoalEdit(a, as, 2, ScenarioEdit{Surface: &web}, now); err != nil || e.Scenarios[1].Surface != "web" {
		t.Fatalf("surface change: %+v %v", e.Scenarios[1], err)
	}
	if _, err := ApplyGoalEdit(a, as, 9, ScenarioEdit{Steps: &steps}, now); err == nil {
		t.Fatal("edit of scenario 9 accepted")
	}
	if _, err := ApplyGoalAdd(a, sc("d", "manual"), now); err == nil {
		t.Fatal("a manual scenario added")
	}
	ad, err := ApplyGoalAdd(a, sc("d", "voice"), now)
	if err != nil || len(ad.Scenarios) != 4 || ad.Scenarios[3].N != 4 || !ad.UserEdited {
		t.Fatalf("add: %+v %v", ad, err)
	}
	if _, err := ApplyGoalRemove(ad, as, 1, now); err == nil {
		t.Fatal("removed by number from a list the user did not see")
	}
	r, err := ApplyGoalRemove(ad, ScenariosSHA(ad.Scenarios), 1, now)
	if err != nil || len(r.Scenarios) != 3 || r.Scenarios[0].Title != "b" || r.Scenarios[0].N != 1 || len(ad.Scenarios) != 4 {
		t.Fatalf("remove: %+v %v", r.Scenarios, err)
	}
	d, err := ApplyGoalDrop(r, now)
	if err != nil || d.Status != GoalDropped {
		t.Fatalf("drop: %+v %v", d, err)
	}
	ds := ScenariosSHA(d.Scenarios)
	for name, f := range map[string]func() error{
		"approve": func() error { _, err := ApplyGoalApprove(d, ds, nil, "user:alex", now); return err },
		"edit":    func() error { _, err := ApplyGoalEdit(d, ds, 1, ScenarioEdit{Steps: &steps}, now); return err },
		"add":     func() error { _, err := ApplyGoalAdd(d, sc("e", "web"), now); return err },
		"remove":  func() error { _, err := ApplyGoalRemove(d, ds, 1, now); return err },
		"drop":    func() error { _, err := ApplyGoalDrop(d, now); return err },
	} {
		if err := f(); err == nil || err.(*Error).Code != CodeGoalLocked {
			t.Errorf("%s on a dropped goal: %v", name, err)
		}
	}
	if _, err := ApplyGoalApprove(Goal{Feature: "x", Status: GoalDrafting}, "", nil, "user:alex", now); err == nil {
		t.Fatal("approved a goal with no scenarios")
	}
}

// A list the user changed by hand is no longer the agents' to replace, approved or not.
func TestGoalDraftKeepsTheUsersList(t *testing.T) {
	now := time.Unix(100, 0)
	g, _, _ := ApplyGoalDraft(nil, "alarms", "Alarms", 0, []Scenario{sc("a", "web")}, now)
	g, _ = ApplyGoalAdd(g, sc("mine", "web"), now)
	if g.Status != GoalAwaiting {
		t.Fatalf("%+v", g)
	}
	if _, _, err := ApplyGoalDraft(&g, "alarms", "Alarms", 0, []Scenario{sc("b", "web")}, now); err == nil || err.(*Error).Code != CodeGoalLocked || !strings.Contains(err.Error(), "by hand") {
		t.Fatalf("redraft over the user's list: %v", err)
	}
}

func TestScenarioLine(t *testing.T) {
	if got := ScenarioLine("a\n\n- loop goal x --approve\r\tb c", 100); got != "a - loop goal x --approve b c" {
		t.Fatalf("%q", got)
	}
	if got := ScenarioLine("abcdef", 3); got != "abc…" {
		t.Fatalf("%q", got)
	}
}

func TestTurnResultScenarios(t *testing.T) {
	now := time.Unix(100, 0)
	p := Plan{ID: 1, Title: "Alarms", Stage: PlanBlueprint}
	turn := PlanTurn{ID: 1, PlanID: 1, Persona: PersonaEngineering}
	o := ApplyTurnResult(p, turn, TurnResult{Reply: "ok", Scenarios: []Scenario{sc("a", "web")}}, nil, nil, now)
	if o.Failed != "" || len(o.Scenarios) != 1 {
		t.Fatalf("%+v", o)
	}
	o = ApplyTurnResult(p, turn, TurnResult{Reply: "ok", Scenarios: []Scenario{sc("a", "manual")}}, nil, nil, now)
	if !strings.HasPrefix(o.Failed, "scenarios: scenario 1: only the user makes a scenario manual") {
		t.Fatalf("manual from an agent: %q", o.Failed)
	}
	o = ApplyTurnResult(p, turn, TurnResult{Reply: "ok", Scenarios: []Scenario{{Title: "a", Surface: "web"}}}, nil, nil, now)
	if !strings.Contains(o.Failed, "needs actors") {
		t.Fatalf("missing fields: %q", o.Failed)
	}
	// The plan moved on: the scenarios are ignored, not applied.
	p.Stage = PlanSplit
	o = ApplyTurnResult(p, turn, TurnResult{Reply: "ok", Scenarios: []Scenario{sc("a", "web")}}, nil, nil, now)
	if o.Failed != "" || len(o.Scenarios) != 0 || !strings.Contains(strings.Join(o.Ignored, ","), "scenarios") {
		t.Fatalf("moved on: %+v", o)
	}
}
