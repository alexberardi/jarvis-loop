package pipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Goals (docs/phases/10-goals.md section 2, docs/decisions/2026-12-23-goals-and-scenarios.md): a
// feature plus the acceptance scenarios that say when it is done. The planning agents draft the
// scenarios; the user approves them, and after that only the user changes them. A scenario
// becomes manual only through the user's approval (ApplyGoalApprove's manual list).

// GoalStatus is where a goal is.
type GoalStatus string

// The goal statuses.
const (
	GoalDrafting = GoalStatus("drafting")
	GoalAwaiting = GoalStatus("awaiting_approval")
	GoalApproved = GoalStatus("approved")
	GoalDone     = GoalStatus("done")
	GoalDropped  = GoalStatus("dropped")
)

// Locked reports whether agents may no longer write the goal's scenarios: once approved (and
// after), only the user changes them.
func (s GoalStatus) Locked() bool { return s == GoalApproved || s == GoalDone || s == GoalDropped }

// The surfaces a scenario is proven on. SurfaceManual is the user's choice at approval only.
const (
	SurfaceWeb    = "web"
	SurfaceMobile = "mobile"
	SurfaceNode   = "node"
	SurfaceVoice  = "voice"
	SurfaceManual = "manual"
)

// Surfaces lists every surface.
var Surfaces = []string{SurfaceWeb, SurfaceMobile, SurfaceNode, SurfaceVoice, SurfaceManual}

// Scenario limits.
const (
	MaxScenarios     = 20
	MaxScenarioTitle = 200
	MaxScenarioText  = 2000
)

// CodeGoalLocked refuses an agent's write to an approved goal's scenarios, and any change to a
// goal that is done or dropped.
const CodeGoalLocked = "goal_locked"

// Scenario is one acceptance scenario: a short story with who is in it, what they do and what
// must be seen, and the surface it is proven on. N is its place in the list, from 1.
type Scenario struct {
	N       int    `json:"n"`
	Title   string `json:"title"`
	Actors  string `json:"actors"`
	Steps   string `json:"steps"`
	Expect  string `json:"expect"`
	Surface string `json:"surface"`
}

// Goal is a feature's goal.
type Goal struct {
	Feature    string     `json:"feature"`
	Title      string     `json:"title"`
	Status     GoalStatus `json:"status"`
	PlanID     int64      `json:"plan_id,omitempty"`
	Scenarios  []Scenario `json:"scenarios"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	ApprovedAt *time.Time `json:"approved_at,omitempty"`
	ApprovedBy string     `json:"approved_by,omitempty"`
	// UserEdited: the user changed the list by hand (edit, add, remove); agents' drafts no longer
	// replace it, so a redraft never wipes the user's own scenarios.
	UserEdited bool `json:"user_edited,omitempty"`
}

// ShortSHA is how many hex characters of ScenariosSHA the CLI shows and the user's approval and
// edits must give at least.
const ShortSHA = 12

// ScenariosSHA is the sha256 of the scenario list as stored: the user approves (and edits by
// number) the list they saw, named by this, as a plan's documents are approved by theirs.
func ScenariosSHA(list []Scenario) string {
	if list == nil {
		list = []Scenario{}
	}
	b, _ := json.Marshal(list)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// checkListSHA refuses a change by number to a list other than the one the user saw: sha is at
// least ShortSHA characters of the list's ScenariosSHA.
func checkListSHA(g Goal, sha string) error {
	sha = strings.ToLower(strings.TrimSpace(sha))
	if sha == "" {
		return errf(CodeMissingField, "name the list you saw: its hash, as loop goal %s prints it", g.Feature)
	}
	if len(sha) < ShortSHA || !strings.HasPrefix(ScenariosSHA(g.Scenarios), sha) {
		return errf(CodeSHAMismatch, "goal %s's scenarios changed since you saw them (hash %s, now %s): run loop goal %s again", g.Feature, sha, ScenariosSHA(g.Scenarios)[:ShortSHA], g.Feature)
	}
	return nil
}

// CheckScenario trims sc's fields and checks them: title (one line), actors, steps and expect
// are required, the surface known. manualOK: the surface may be manual (a scenario the user
// already made manual keeps it); otherwise manual is refused.
func CheckScenario(sc Scenario, manualOK bool) (Scenario, error) {
	sc.Title, sc.Actors, sc.Steps, sc.Expect = strings.TrimSpace(sc.Title), strings.TrimSpace(sc.Actors), strings.TrimSpace(sc.Steps), strings.TrimSpace(sc.Expect)
	sc.Surface = strings.ToLower(strings.TrimSpace(sc.Surface))
	for _, f := range []struct {
		name, v string
		max     int
	}{{"title", sc.Title, MaxScenarioTitle}, {"actors", sc.Actors, MaxScenarioTitle}, {"steps", sc.Steps, MaxScenarioText}, {"expect", sc.Expect, MaxScenarioText}} {
		if f.v == "" {
			return sc, errf(CodeMissingField, "a scenario needs %s", f.name)
		}
		if n := utf8.RuneCountInString(f.v); n > f.max {
			return sc, errf(CodeInvalidField, "a scenario's %s is at most %d characters (%d)", f.name, f.max, n)
		}
	}
	if strings.ContainsAny(sc.Title, "\r\n") {
		return sc, errf(CodeInvalidField, "a scenario's title is one line")
	}
	switch {
	case sc.Surface == "":
		return sc, errf(CodeMissingField, "a scenario needs a surface (%s)", strings.Join(Surfaces[:4], ", "))
	case sc.Surface == SurfaceManual && !manualOK:
		return sc, errf(CodeInvalidField, "only the user makes a scenario manual, when approving the goal (loop goal <feature> --approve --manual N)")
	case !slices.Contains(Surfaces, sc.Surface):
		return sc, errf(CodeInvalidField, "surface %q is not one of %s", sc.Surface, strings.Join(Surfaces[:4], ", "))
	}
	return sc, nil
}

// CheckDraft checks an agent's scenario list: 1 to MaxScenarios scenarios, each complete, none
// manual. It returns them trimmed and numbered.
func CheckDraft(list []Scenario) ([]Scenario, error) {
	if len(list) == 0 {
		return nil, errf(CodeMissingField, "no scenarios")
	}
	if len(list) > MaxScenarios {
		return nil, errf(CodeInvalidField, "%d scenarios (at most %d)", len(list), MaxScenarios)
	}
	out := make([]Scenario, len(list))
	for i, sc := range list {
		c, err := CheckScenario(sc, false)
		if err != nil {
			return nil, errf(err.(*Error).Code, "scenario %d: %s", i+1, err.(*Error).Message)
		}
		out[i] = c
	}
	return numbered(out), nil
}

func numbered(list []Scenario) []Scenario {
	for i := range list {
		list[i].N = i + 1
	}
	return list
}

// ApplyGoalDraft is a plan turn's scenarios for the plan's feature: a new goal awaiting the
// user's approval, or the new list of one not approved yet (awaiting it again). g is the goal as
// stored (nil: none). An approved, done or dropped goal is refused: only the user changes it.
// awaiting reports whether the goal reached awaiting_approval now (the user is told).
func ApplyGoalDraft(g *Goal, feature, title string, planID int64, list []Scenario, now time.Time) (out Goal, awaiting bool, err error) {
	list, err = CheckDraft(list)
	if err != nil {
		return Goal{}, false, err
	}
	if g == nil {
		return Goal{Feature: feature, Title: title, Status: GoalAwaiting, PlanID: planID, Scenarios: list, CreatedAt: now, UpdatedAt: now}, true, nil
	}
	if g.Status.Locked() {
		return Goal{}, false, errf(CodeGoalLocked, "goal %s is %s: only the user changes its scenarios", g.Feature, g.Status)
	}
	if g.UserEdited {
		return Goal{}, false, errf(CodeGoalLocked, "the user changed goal %s's scenarios by hand: only the user changes them now", g.Feature)
	}
	out = *g
	awaiting = out.Status != GoalAwaiting
	out.Status, out.Scenarios, out.UpdatedAt = GoalAwaiting, list, now
	if out.PlanID == 0 {
		out.PlanID = planID
	}
	return out, awaiting, nil
}

// The user's changes to a goal (store/goalauth.go checks it is the user). Each returns the goal
// with its scenarios renumbered; none of them is open to an agent.

func userEditable(g Goal) error {
	if g.Status == GoalDone || g.Status == GoalDropped {
		return errf(CodeGoalLocked, "goal %s is %s", g.Feature, g.Status)
	}
	return nil
}

func scenarioAt(g Goal, n int) error {
	if n < 1 || n > len(g.Scenarios) {
		return errf(CodeInvalidField, "goal %s has no scenario %d (it has %d)", g.Feature, n, len(g.Scenarios))
	}
	return nil
}

// ApplyGoalApprove approves the goal's scenarios, the list named by sha (what the user saw),
// making the ones in manual (their numbers) manual: the only way a scenario becomes manual. An
// approved goal may be approved again (to change which are manual).
func ApplyGoalApprove(g Goal, sha string, manual []int, by string, now time.Time) (Goal, error) {
	if err := userEditable(g); err != nil {
		return g, err
	}
	if len(g.Scenarios) == 0 {
		return g, errf(CodeMissingField, "goal %s has no scenarios to approve", g.Feature)
	}
	if err := checkListSHA(g, sha); err != nil {
		return g, err
	}
	for _, n := range manual {
		if err := scenarioAt(g, n); err != nil {
			return g, err
		}
	}
	g.Scenarios = slices.Clone(g.Scenarios)
	for _, n := range manual {
		g.Scenarios[n-1].Surface = SurfaceManual
	}
	g.Status, g.ApprovedBy, g.UpdatedAt = GoalApproved, by, now
	g.ApprovedAt = &now
	return g, nil
}

// ScenarioEdit is the user's change to one scenario: the fields given replace the old ones.
type ScenarioEdit struct {
	Title   *string `json:"title,omitempty"`
	Actors  *string `json:"actors,omitempty"`
	Steps   *string `json:"steps,omitempty"`
	Expect  *string `json:"expect,omitempty"`
	Surface *string `json:"surface,omitempty"`
}

// ApplyGoalEdit changes scenario n of the list named by sha. A manual scenario stays manual
// unless the surface changes; none becomes manual here.
func ApplyGoalEdit(g Goal, sha string, n int, e ScenarioEdit, now time.Time) (Goal, error) {
	if err := userEditable(g); err != nil {
		return g, err
	}
	if err := checkListSHA(g, sha); err != nil {
		return g, err
	}
	if err := scenarioAt(g, n); err != nil {
		return g, err
	}
	sc := g.Scenarios[n-1]
	wasManual := sc.Surface == SurfaceManual
	for _, f := range []struct {
		to   *string
		from *string
	}{{&sc.Title, e.Title}, {&sc.Actors, e.Actors}, {&sc.Steps, e.Steps}, {&sc.Expect, e.Expect}, {&sc.Surface, e.Surface}} {
		if f.from != nil {
			*f.to = *f.from
		}
	}
	sc, err := CheckScenario(sc, wasManual && e.Surface == nil)
	if err != nil {
		return g, err
	}
	g.Scenarios = slices.Clone(g.Scenarios)
	g.Scenarios[n-1], g.UpdatedAt, g.UserEdited = sc, now, true
	return g, nil
}

// ApplyGoalAdd adds a scenario at the end (never manual).
func ApplyGoalAdd(g Goal, sc Scenario, now time.Time) (Goal, error) {
	if err := userEditable(g); err != nil {
		return g, err
	}
	if len(g.Scenarios) >= MaxScenarios {
		return g, errf(CodeInvalidField, "goal %s has %d scenarios already (at most %d)", g.Feature, len(g.Scenarios), MaxScenarios)
	}
	sc, err := CheckScenario(sc, false)
	if err != nil {
		return g, err
	}
	g.Scenarios = numbered(append(slices.Clone(g.Scenarios), sc))
	g.UpdatedAt, g.UserEdited = now, true
	return g, nil
}

// ApplyGoalRemove removes scenario n of the list named by sha; the ones after it move up.
func ApplyGoalRemove(g Goal, sha string, n int, now time.Time) (Goal, error) {
	if err := userEditable(g); err != nil {
		return g, err
	}
	if err := checkListSHA(g, sha); err != nil {
		return g, err
	}
	if err := scenarioAt(g, n); err != nil {
		return g, err
	}
	g.Scenarios = numbered(slices.Delete(slices.Clone(g.Scenarios), n-1, n))
	g.UpdatedAt, g.UserEdited = now, true
	return g, nil
}

// ApplyGoalDrop drops the goal: nothing changes it after.
func ApplyGoalDrop(g Goal, now time.Time) (Goal, error) {
	if g.Status == GoalDropped {
		return g, errf(CodeGoalLocked, "goal %s is dropped already", g.Feature)
	}
	g.Status, g.UpdatedAt = GoalDropped, now
	return g, nil
}

// ScenarioLine is a scenario on one line, as data: every line break and control character is a
// space, so a scenario an agent drafted never passes for a line of the tool's own output.
func ScenarioLine(s string, max int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r < 0x20 || r == 0x7f || r == 0x2028 || r == 0x2029 || r == 0x85
	}), " ")
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "…"
	}
	return s
}

// String is the scenario as one line: "3. [web] title".
func (s Scenario) String() string {
	return fmt.Sprintf("%d. [%s] %s", s.N, s.Surface, ScenarioLine(s.Title, MaxScenarioTitle))
}
