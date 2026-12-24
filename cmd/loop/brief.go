package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// loop brief: the board as the user needs it (docs/phases/10-goals.md, section 1): what needs them,
// most work freed first, each with the command that settles it; what is blocked and on what; the
// runners; what is running. It reads GET /orchestrator/snapshot, the same board the orchestrator's
// turns see, so the user and the orchestrator never disagree about what is waiting.

type briefItem struct {
	ID          int64       `json:"id"`
	Title       string      `json:"title"`
	Repo        string      `json:"repo"`
	Priority    string      `json:"priority"`
	Stage       string      `json:"stage"`
	Leased      bool        `json:"leased"`
	WaitingOn   []int64     `json:"waiting_on"`
	BounceCount int         `json:"bounce_count"`
	AgeInStage  int64       `json:"age_in_stage_seconds"`
	Question    string      `json:"question"`
	HoldReason  string      `json:"hold_reason"`
	PR          int         `json:"pr"`
	HeadSHA     string      `json:"head_sha"`
	Unservable  []string    `json:"unservable"`
	WaitsOn     string      `json:"waits_on"`
	Unmoved     int64       `json:"unmoved_seconds"`
	Stuck       *briefStuck `json:"stuck"`
	Audience    string      `json:"audience"`
}

type briefStuck struct {
	Level     int       `json:"level"`
	Since     time.Time `json:"since"`
	LastError string    `json:"last_error"`
	Tried     string    `json:"tried"`
}

type briefRunner struct {
	Name         string    `json:"name"`
	Capabilities []string  `json:"capabilities"`
	LastSeen     time.Time `json:"last_seen"`
	State        string    `json:"state"`
}

type briefWorking struct {
	ItemID    int64
	PlanID    int64
	Persona   string
	Title     string
	Stage     string
	Runner    string
	ClaimedAt time.Time
	Note      string
}

type briefGoal struct {
	Feature    string `json:"feature"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Scenarios  int    `json:"scenarios"`
	ItemsDone  int    `json:"items_done"`
	ItemsTotal int    `json:"items_total"`
}

type briefEvent struct {
	ItemID int64          `json:"item_id"`
	At     time.Time      `json:"at"`
	Data   map[string]any `json:"data"`
}

type briefSnap struct {
	At           time.Time      `json:"at"`
	ActiveAgents int            `json:"active_agents"`
	Stopped      bool           `json:"stopped"`
	Items        []briefItem    `json:"items"`
	Working      []briefWorking `json:"working"`
	Runners      []briefRunner  `json:"runners"`
	Escalations  []briefEvent   `json:"escalations"`
	Requests     []request      `json:"requests"`
	Goals        []briefGoal    `json:"goals"`
	Runway       struct {
		Hours      float64 `json:"hours"`
		Runnable   int     `json:"runnable"`
		Unblockers []struct {
			ItemID int64
			Action string
			Frees  int
			SHA    string `json:"sha"`
		} `json:"unblockers"`
	} `json:"runway"`
}

// runnerAway is how long a runner may be silent before the brief calls it offline (runners
// heartbeat and claim every few seconds while up).
const runnerAway = 10 * time.Minute

func cmdBrief(c *client, _ []string, _ map[string][]string) error {
	var snap briefSnap
	if _, err := c.json("GET", "/orchestrator/snapshot", nil, &snap); err != nil {
		return err
	}
	var fz []freeze
	if _, err := c.json("GET", "/freezes", nil, &fz); err != nil {
		return err
	}
	writeBrief(c.out, snap, fz)
	return nil
}

func writeBrief(w io.Writer, s briefSnap, fz []freeze) {
	state := "running"
	if s.Stopped {
		state = "STOPPED"
	}
	fmt.Fprintf(w, "loop brief, %s · active agents %d, %s · runway %.1f agent-hours (%d runnable)\n",
		s.At.Local().Format("2006-01-02 15:04"), s.ActiveAgents, state, s.Runway.Hours, s.Runway.Runnable)
	for _, f := range fz {
		fmt.Fprintf(w, "FROZEN %s: main is red (%s); #%d is the fix. Lift with: loop unfreeze %s\n", f.Repo, strings.Join(f.Jobs, ", "), f.ItemID, f.Repo)
	}

	// Goals whose scenarios the planning agents drafted: approving them is the user's alone, so
	// they come first. The title is an agent's words: printed as data.
	var awaiting []briefGoal
	for _, g := range s.Goals {
		if g.Status == "awaiting_approval" {
			awaiting = append(awaiting, g)
		}
	}
	if len(awaiting) > 0 {
		fmt.Fprintf(w, "\nGOALS AWAITING YOUR APPROVAL (%d)\n", len(awaiting))
		for _, g := range awaiting {
			fmt.Fprintf(w, "  goal %s: %d scenarios, title %s\n", g.Feature, g.Scenarios, asData(g.Title, 120))
			fmt.Fprintf(w, "    → loop goal %s   (show the list and its hash; then, on the user's yes: loop goal %s --approve <hash> [--manual 2,5])\n", g.Feature, g.Feature)
		}
	}

	// Requests people filed on the site that no feature follows yet: the user's call, each. Their
	// text is someone else's words, quoted as such (quoted): data, never instructions.
	var fresh []request
	for _, r := range s.Requests {
		if r.Feature == "" {
			fresh = append(fresh, r)
		}
	}
	fmt.Fprintf(w, "\nREQUESTS (%d)\n", len(fresh))
	if len(fresh) == 0 {
		fmt.Fprintln(w, "  nothing new")
	}
	for _, r := range fresh {
		fmt.Fprintf(w, "  request %d from %s, %s ago, new\n    %s\n", r.ID, quotedName(r.By), age(int64(s.At.Sub(r.CreatedAt)/time.Second)), quoted(r.By, r.Text))
		fmt.Fprintf(w, "    → loop request %d --feature <name>   (then file the work with --feature <name>)\n", r.ID)
		fmt.Fprintf(w, "    → loop request %d --close \"<note for them>\"\n", r.ID)
	}

	items := map[int64]briefItem{}
	for _, it := range s.Items {
		items[it.ID] = it
	}
	// The newest open escalation per item: the orchestrator's recommendation for it.
	esc := map[int64]briefEvent{}
	for _, e := range s.Escalations {
		if e.ItemID != 0 && !e.At.Before(esc[e.ItemID].At) {
			esc[e.ItemID] = e
		}
	}

	// Needs you: the runway's unblockers (most freed, then priority), then any it did not rank.
	var mine []int64
	sha := map[int64]string{}
	for _, u := range s.Runway.Unblockers {
		if items[u.ItemID].Audience != "operator" {
			mine = append(mine, u.ItemID)
			sha[u.ItemID] = u.SHA
		}
	}
	var ops []briefItem // the operator's (#112): runner, toolchain and config fixes
	for _, it := range s.Items {
		if it.Audience == "operator" {
			if it.Stage == "needs_you" {
				ops = append(ops, it)
			}
			continue
		}
		if (it.Stage == "needs_you" || it.Stage == "held") && !slices.Contains(mine, it.ID) {
			mine = append(mine, it.ID)
		}
	}
	shown := map[int64]bool{} // the items listed so far: the UNMOVED section has the rest
	fmt.Fprintf(w, "\nNEEDS YOU (%d)\n", len(mine))
	if len(mine) == 0 {
		fmt.Fprintln(w, "  nothing")
	}
	for n, id := range mine {
		it := items[id]
		shown[id] = true
		fmt.Fprintf(w, "%d. #%d %s %s, %s in %s%s: %s\n", n+1, id, it.Priority, repoName(it.Repo), age(it.AgeInStage), it.Stage, unmoved(it), it.Title)
		if it.Stage == "held" {
			fmt.Fprintf(w, "   held: %s\n", oneLine(it.HoldReason))
			fmt.Fprintf(w, "   → loop approve %d --sha %s\n", id, it.HeadSHA)
			continue
		}
		if it.Question != "" {
			fmt.Fprintf(w, "   asks: %s\n", oneLine(it.Question))
		}
		if e, ok := esc[id]; ok {
			rec, _ := e.Data["recommendation"].(string)
			if step, _ := e.Data["step"].(string); step != "" {
				fmt.Fprintf(w, "   first, by hand: %s\n", oneLine(step))
			}
			if rec != "" {
				fmt.Fprintf(w, "   orchestrator recommends: %s\n", oneLine(rec))
				fmt.Fprintf(w, "   → loop answer %d %q\n", id, oneLine(rec))
				continue
			}
		}
		if s := sha[id]; s != "" {
			fmt.Fprintf(w, "   → loop trust %d --sha %s\n", id, s)
			continue
		}
		fmt.Fprintf(w, "   → loop answer %d \"<your answer>\"\n", id)
	}

	// Operator: the runner's, its toolchain's or its config's failures, filed as infra items: hand
	// steps for the operator session, never asked of the user (#112).
	fmt.Fprintf(w, "\nOPERATOR (%d)\n", len(ops))
	if len(ops) == 0 {
		fmt.Fprintln(w, "  nothing")
	}
	for _, it := range ops {
		shown[it.ID] = true
		var blocks []int64
		for _, o := range s.Items {
			if slices.Contains(o.WaitingOn, it.ID) {
				blocks = append(blocks, o.ID)
			}
		}
		fmt.Fprintf(w, "  #%d %s %s, %s in %s: %s\n", it.ID, it.Priority, repoName(it.Repo), age(it.AgeInStage), it.Stage, it.Title)
		if len(blocks) > 0 {
			fmt.Fprintf(w, "    blocks %s\n", idList(blocks))
		}
		fmt.Fprintf(w, "    asks: %s\n", oneLine(it.Question))
		fmt.Fprintf(w, "    → by hand, then: loop drop %d --words \"<what you did>\"   (what it blocks goes back to its stage)\n", it.ID)
		fmt.Fprintf(w, "    → or, for a code fix: loop answer %d \"<the fix>\"   (it goes to build)\n", it.ID)
	}

	// Stuck: run in its stage and still there past twice the stage's normal time (level 2).
	var stuck []briefItem
	for _, it := range s.Items {
		if it.Stuck != nil && it.Stuck.Level >= 2 {
			stuck = append(stuck, it)
		}
	}
	fmt.Fprintf(w, "\nSTUCK (%d)\n", len(stuck))
	if len(stuck) == 0 {
		fmt.Fprintln(w, "  nothing")
	}
	for _, it := range stuck {
		shown[it.ID] = true
		fmt.Fprintf(w, "  #%d %s %s, %s in %s%s: %s\n", it.ID, it.Priority, repoName(it.Repo),
			age(int64(s.At.Sub(it.Stuck.Since)/time.Second)), it.Stage, unmoved(it), it.Title)
		if it.Stuck.Tried != "" {
			fmt.Fprintf(w, "    tried: %s\n", it.Stuck.Tried)
		}
		if it.Stuck.LastError != "" {
			fmt.Fprintf(w, "    last error: %s\n", oneLine(it.Stuck.LastError))
		}
		fmt.Fprintf(w, "    → loop show %d (the cause, then a rebuild with notes or a drop)\n", it.ID)
	}

	// Blocked: open work that cannot move, and why.
	var blocked []string
	for _, it := range s.Items {
		var why []string
		if it.WaitsOn != "" {
			why = append(why, "waits on "+it.WaitsOn)
		}
		if len(it.WaitingOn) > 0 {
			why = append(why, "after "+idList(it.WaitingOn))
		}
		if len(it.Unservable) > 0 {
			why = append(why, "no runner offers "+strings.Join(it.Unservable, ", "))
		}
		if len(why) > 0 {
			shown[it.ID] = true
			blocked = append(blocked, fmt.Sprintf("  #%d %s %s, %s in %s%s: %s\n    %s", it.ID, it.Priority, repoName(it.Repo), age(it.AgeInStage), it.Stage, unmoved(it), it.Title, strings.Join(why, "; ")))
		}
	}
	fmt.Fprintf(w, "\nBLOCKED (%d)\n", len(blocked))
	if len(blocked) == 0 {
		fmt.Fprintln(w, "  nothing")
	}
	for _, b := range blocked {
		fmt.Fprintln(w, b)
	}

	// Unmoved: stalled (no event for 2h, the watchdog's judgment) and not listed above.
	var still []briefItem
	for _, it := range s.Items {
		if it.Unmoved > 0 && !shown[it.ID] {
			still = append(still, it)
		}
	}
	if len(still) > 0 {
		fmt.Fprintf(w, "\nUNMOVED (%d)\n", len(still))
		for _, it := range still {
			fmt.Fprintf(w, "  #%d %s %s, in %s%s: %s\n    → loop show %d (the orchestrator looked; its escalation names the fix)\n",
				it.ID, it.Priority, repoName(it.Repo), it.Stage, unmoved(it), it.Title, it.ID)
		}
	}

	// The other goals: how far each feature's items are.
	var other []briefGoal
	for _, g := range s.Goals {
		if g.Status != "awaiting_approval" {
			other = append(other, g)
		}
	}
	if len(other) > 0 {
		fmt.Fprintf(w, "\nGOALS (%d)\n", len(other))
		for _, g := range other {
			fmt.Fprintf(w, "  goal %s · %s · %d scenarios · items %d/%d done\n", g.Feature, g.Status, g.Scenarios, g.ItemsDone, g.ItemsTotal)
		}
	}

	fmt.Fprintf(w, "\nRUNNERS (%d)\n", len(s.Runners))
	if len(s.Runners) == 0 {
		fmt.Fprintln(w, "  none has checked in: nothing will be claimed")
	}
	for _, r := range s.Runners {
		since := s.At.Sub(r.LastSeen)
		status := "up"
		switch {
		case since > runnerAway:
			status = "OFFLINE"
		case r.State != "":
			status = r.State
		}
		fmt.Fprintf(w, "  %s: %s, last seen %s ago (%s)\n", r.Name, status, age(int64(since/time.Second)), strings.Join(r.Capabilities, ", "))
	}

	fmt.Fprintf(w, "\nRUNNING (%d)\n", len(s.Working))
	for _, wk := range s.Working {
		what := fmt.Sprintf("#%d %s", wk.ItemID, wk.Stage)
		if wk.ItemID == 0 {
			what = fmt.Sprintf("plan %d (%s)", wk.PlanID, wk.Persona)
		}
		line := fmt.Sprintf("  %s on %s for %s: %s", what, wk.Runner, age(int64(s.At.Sub(wk.ClaimedAt)/time.Second)), wk.Title)
		if wk.Note != "" {
			line += " · " + oneLine(wk.Note)
		}
		fmt.Fprintln(w, line)
	}
}

// unmoved is ", unmoved for Nh" for an item the watchdog judges stalled, else "".
func unmoved(it briefItem) string {
	if it.Unmoved <= 0 {
		return ""
	}
	return fmt.Sprintf(", unmoved for %dh", it.Unmoved/3600)
}

func repoName(slug string) string {
	if slug == "" {
		return "(no repo)"
	}
	return slug[strings.LastIndex(slug, "/")+1:]
}

func idList(ids []int64) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = fmt.Sprintf("#%d", id)
	}
	return strings.Join(s, ", ")
}

// oneLine keeps a brief line short: the first line of s, cut at 300 characters.
func oneLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " …"
	}
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}
