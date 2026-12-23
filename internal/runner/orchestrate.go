package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/guard"
	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// Orchestrate turns (docs/phases/08-orchestrator.md, piece 3;
// docs/decisions/2026-10-17-orchestrate-turns.md): one short agent per turn, in the orchestrator's
// own directory <work_root>/orchestrator/ (so `claude -p --resume` finds the day's session there),
// with loopd's snapshot under .loop/context/ and out/, the only place it writes, emptied before
// every turn. It holds no credential and checks nothing out: the runner executes the actions in
// its out/result.json through loopd with the orchestrator's token, which loopd checks against the
// orchestrator's authority.

// StageOrchestrate is the config stage for orchestrate turns: a runner that names it (and has an
// orchestrator_token) claims them too.
const StageOrchestrate = "orchestrate"

// The actions an orchestrate result may ask for (loopd's /orchestrator routes).
const (
	ActAnswer   = "answer"
	ActRetry    = "retry"
	ActPriority = "priority"
	ActAdd      = "add"
	ActLink     = "link"
	// ActParkWait parks an item on items and PRs (the waiting stage) instead of escalating it.
	ActParkWait = "wait"
	ActEscalate = "escalate"
	ActAgents   = "agents"
	ActNote     = "note"
	ActProof    = "proof"
	// ActReply answers a message to the orchestrator in its thread (or DM); ActAskApproval has an
	// item's approval (or trusted-file OK) message posted again with its button, when the user
	// asks it to approve: it never may.
	ActReply       = "reply"
	ActAskApproval = "ask_approval"
	// ActForUser calls one of the user's routes for the approver, naming their message of this
	// turn (loopd's X-Loop-On-Behalf: it checks the route and the message): what the orchestrator
	// does when the approver asks for, or says yes to, something beyond its own authority.
	ActForUser = "for_user"
	// The self-unstick fixes (#25, pipeline/unstick.go): narrow an unservable item's resources to
	// what a live runner offers, keep an item whose dependency (or PR) was closed, and rebuild an
	// item whose verify or CI failed for a red main or a runner setup fault.
	ActResources = "resources"
	ActKeep      = "keep"
	ActRebuild   = "rebuild"
	// ActRetryQA puts a qa item whose QA failed on the setup back in the QA queue once the item
	// that fixes that setup (after) is done (#53).
	ActRetryQA = "retry_qa"
)

// orchFields are each action's fields besides action and reason (every one needs a reason), and
// which of them are required.
var orchFields = map[string]struct{ allowed, required []string }{
	ActAnswer:      {[]string{"item_id", "kind", "text"}, []string{"item_id", "kind", "text"}},
	ActRetry:       {[]string{"item_id", "not_on", "park_minutes"}, []string{"item_id"}},
	ActPriority:    {[]string{"item_id", "priority"}, []string{"item_id", "priority"}},
	ActAdd:         {[]string{"title", "ask", "repo", "priority", "depends_on", "signature"}, []string{"title", "signature"}},
	ActLink:        {[]string{"item_id", "after"}, []string{"item_id", "after"}},
	ActParkWait:    {[]string{"item_id", "on", "prs"}, []string{"item_id"}},
	ActEscalate:    {[]string{"item_id", "text", "recommendation", "class", "deferred", "step", "step_action"}, []string{"text"}},
	ActAgents:      {[]string{"active_agents"}, []string{"active_agents"}},
	ActNote:        {[]string{"text"}, []string{"text"}},
	ActReply:       {[]string{"channel", "thread_ts", "text"}, []string{"channel", "text"}},
	ActAskApproval: {[]string{"item_id"}, []string{"item_id"}},
	ActProof:       {[]string{"item_id", "checks"}, []string{"item_id", "checks"}},
	ActForUser:     {[]string{"message", "method", "path", "body"}, []string{"message", "method", "path"}},
	ActResources:   {[]string{"item_id", "resources"}, []string{"item_id", "resources"}},
	ActKeep:        {[]string{"item_id", "after"}, []string{"item_id"}},
	ActRebuild:     {[]string{"item_id", "cause"}, []string{"item_id", "cause"}},
	ActRetryQA:     {[]string{"item_id", "after"}, []string{"item_id", "after"}},
}

// MaxOrchActions is the most actions one turn may ask for.
const MaxOrchActions = 20

// OrchAction is one action of an orchestrate result.
type OrchAction struct {
	Action         string  `json:"action"`
	Reason         string  `json:"reason"`
	ItemID         int64   `json:"item_id,omitempty"`
	Kind           string  `json:"kind,omitempty"`
	Text           string  `json:"text,omitempty"`
	Priority       string  `json:"priority,omitempty"`
	After          int64   `json:"after,omitempty"`
	Recommendation string  `json:"recommendation,omitempty"`
	Title          string  `json:"title,omitempty"`
	Ask            string  `json:"ask,omitempty"`
	Repo           string  `json:"repo,omitempty"`
	DependsOn      []int64 `json:"depends_on,omitempty"`
	// On and PRs are a wait's items and PRs (owner/name#444).
	On        []int64  `json:"on,omitempty"`
	PRs       []string `json:"prs,omitempty"`
	Signature string   `json:"signature,omitempty"`
	Step      string   `json:"step,omitempty"`
	// StepAction is an escalation's step the loop does itself on Accept: {"kind": "resources",
	// "item_id", "resources"}, {"kind": "link", "item_id", "after": [ids]} or {"kind": "add",
	// "title", "ask", "repo", "priority"}.
	StepAction   map[string]any `json:"step_action,omitempty"`
	ActiveAgents *int           `json:"active_agents,omitempty"`
	Channel      string         `json:"channel,omitempty"`
	ThreadTS     string         `json:"thread_ts,omitempty"`
	// Class is an escalation's night class, Deferred a scope choice's deferred part
	// (docs/decisions/2026-10-20-night-shift.md).
	Class    string `json:"class,omitempty"`
	Deferred string `json:"deferred,omitempty"`
	// Checks is a proof action's checks, as a build states them (pipeline.ParseProof).
	Checks json.RawMessage `json:"checks,omitempty"`
	// NotOn and ParkMinutes are a retry's options: the runner its next claim skips, and how long
	// it waits before that claim (a resource is down).
	NotOn       string `json:"not_on,omitempty"`
	ParkMinutes int    `json:"park_minutes,omitempty"`
	// Message ("<channel>/<ts>"), Method, Path and Body are a for_user call's.
	Message string          `json:"message,omitempty"`
	Method  string          `json:"method,omitempty"`
	Path    string          `json:"path,omitempty"`
	Body    json.RawMessage `json:"body,omitempty"`
	// Resources is a resources action's narrowed set; Cause a rebuild's (pipeline.RebuildCauses).
	Resources []string `json:"resources,omitempty"`
	Cause     string   `json:"cause,omitempty"`
}

// OrchActionResult is how an action went, as loopd records it on the turn.
type OrchActionResult struct {
	Action  string `json:"action"`
	ItemID  int64  `json:"item_id,omitempty"`
	OK      bool   `json:"ok"`
	Status  int    `json:"status,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// ValidateOrchResult checks an orchestrate turn's out/result.json, strictly: {"actions": [...]}
// and nothing else; each action one of the known ones with only its own fields, its required ones
// set, and a reason. loopd checks each action's limits again when the runner sends it.
func ValidateOrchResult(raw []byte) ([]OrchAction, error) {
	var top struct {
		Actions []json.RawMessage `json:"actions"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&top); err != nil {
		return nil, fmt.Errorf("out/result.json: %v", err)
	}
	if top.Actions == nil {
		return nil, fmt.Errorf("out/result.json has no actions list (an empty list is fine)")
	}
	if len(top.Actions) > MaxOrchActions {
		return nil, fmt.Errorf("%d actions, at most %d a turn", len(top.Actions), MaxOrchActions)
	}
	var out []OrchAction
	for i, rawA := range top.Actions {
		n := i + 1
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(rawA, &fields); err != nil {
			return nil, fmt.Errorf("action %d: %v", n, err)
		}
		var name string
		if err := json.Unmarshal(fields["action"], &name); err != nil || name == "" {
			return nil, fmt.Errorf("action %d: no action", n)
		}
		spec, ok := orchFields[name]
		if !ok {
			names := make([]string, 0, len(orchFields))
			for k := range orchFields {
				names = append(names, k)
			}
			sort.Strings(names)
			return nil, fmt.Errorf("action %d: unknown action %q (have %s)", n, name, strings.Join(names, ", "))
		}
		for k := range fields {
			if k != "action" && k != "reason" && !slices.Contains(spec.allowed, k) {
				return nil, fmt.Errorf("action %d (%s): unknown field %q (it takes %s and reason)", n, name, k, strings.Join(spec.allowed, ", "))
			}
		}
		for _, k := range append([]string{"reason"}, spec.required...) {
			if v, ok := fields[k]; !ok || string(v) == `""` || string(v) == "null" {
				return nil, fmt.Errorf("action %d (%s): %s is required", n, name, k)
			}
		}
		var a OrchAction
		d := json.NewDecoder(bytes.NewReader(rawA))
		d.DisallowUnknownFields()
		if err := d.Decode(&a); err != nil {
			return nil, fmt.Errorf("action %d (%s): %v", n, name, err)
		}
		a.Reason = strings.TrimSpace(a.Reason)
		if a.Reason == "" {
			return nil, fmt.Errorf("action %d (%s): reason is required", n, name)
		}
		// The path is joined to loopd's address: it must be a path, never a host.
		if name == ActForUser && (!strings.HasPrefix(a.Path, "/") || !slices.Contains([]string{"POST", "PATCH", "PUT"}, a.Method)) {
			return nil, fmt.Errorf("action %d (%s): method must be POST, PATCH or PUT and path a loopd path (/items/12/drop)", n, name)
		}
		out = append(out, a)
	}
	return out, nil
}

// route is the loopd route and body an action goes to.
func (a OrchAction) route() (path string, body map[string]any) {
	body = map[string]any{"reason": a.Reason}
	item := fmt.Sprintf("/orchestrator/items/%d/", a.ItemID)
	switch a.Action {
	case ActAnswer:
		body["kind"], body["text"] = a.Kind, a.Text
		return item + "answer", body
	case ActRetry:
		if a.NotOn != "" {
			body["not_on"] = a.NotOn
		}
		if a.ParkMinutes > 0 {
			body["park_minutes"] = a.ParkMinutes
		}
		return item + "retry", body
	case ActPriority:
		body["priority"] = a.Priority
		return item + "priority", body
	case ActLink:
		body["after"] = a.After
		return item + "link", body
	case ActParkWait:
		body["on"], body["prs"] = a.On, a.PRs
		return item + "wait", body
	case ActAdd:
		body["title"], body["ask"], body["repo"], body["priority"], body["signature"] = a.Title, a.Ask, a.Repo, a.Priority, a.Signature
		if len(a.DependsOn) > 0 {
			body["depends_on"] = a.DependsOn
		}
		return "/orchestrator/items", body
	case ActEscalate:
		body["item_id"], body["text"], body["recommendation"], body["step"] = a.ItemID, a.Text, a.Recommendation, a.Step
		if a.StepAction != nil {
			body["step_action"] = a.StepAction
		}
		if a.Class != "" {
			body["class"], body["deferred"] = a.Class, a.Deferred
		}
		return "/orchestrator/escalations", body
	case ActAgents:
		body["active_agents"] = a.ActiveAgents
		return "/orchestrator/agents", body
	case ActProof:
		body["checks"] = a.Checks
		return item + "proof", body
	case ActReply:
		body["channel"], body["thread_ts"], body["text"] = a.Channel, a.ThreadTS, a.Text
		return "/orchestrator/replies", body
	case ActAskApproval:
		return item + "approval", body
	case ActResources:
		body["resources"] = append([]string{}, a.Resources...)
		return item + "resources", body
	case ActKeep:
		body["after"] = a.After
		return item + "keep", body
	case ActRebuild:
		body["cause"] = a.Cause
		return item + "rebuild", body
	case ActRetryQA:
		body["after"] = a.After
		return item + "retry-qa", body
	default: // ActNote
		body["text"] = a.Text
		return "/orchestrator/notes", body
	}
}

// OrchTurn is the orchestrate turn a claim carries (loopd's store.OrchTurn).
type OrchTurn struct {
	ID       int64              `json:"id"`
	Triggers []pipeline.Trigger `json:"triggers"`
	Day      string             `json:"day"`
	Resume   string             `json:"resume"`
}

// OrchTurnResult is what the runner reports for a turn.
type OrchTurnResult struct {
	SessionID string             `json:"session_id"`
	Error     string             `json:"error,omitempty"`
	Actions   []OrchActionResult `json:"actions"`
	// The turn's spend, from claude's result (both attempts when a result was refused once).
	CostUSD      float64 `json:"total_cost_usd,omitempty"`
	InputTokens  int64   `json:"usage_input,omitempty"`
	OutputTokens int64   `json:"usage_output,omitempty"`
}

// orchClient is loopd with the orchestrator's token: the actions go through it, never the
// runner's own token.
func (r *Runner) orchClient() *Client {
	return &Client{Base: r.Client.Base, Token: r.Config().OrchestratorToken, HTTP: r.Client.HTTP}
}

// OrchStatic is the first prompt of each day's session: the orchestrator's skill (who it is, its
// authority, the answer kinds, process issues; skills/orchestrator/) and the result contract.
var OrchStatic = stageSkill(StageOrchestrate) + "\n\n" + orchContract

// orchContract is the runner's part of OrchStatic: what out/result.json holds.
const orchContract = `## The result contract

Every turn, write ` + "`out/result.json`" + ` as your last step:

` + "```json" + `
{"actions": [
  {"action": "retry", "item_id": 12, "reason": "git index.lock: an environment error, first on this head"},
  {"action": "retry", "item_id": 13, "not_on": "mini", "park_minutes": 60, "reason": "mini's simulator is down; another runner, in an hour"},
  {"action": "answer", "item_id": 14, "kind": "harness", "text": "list it under not verified; the runner's verify runs it", "reason": "the standing answer"},
  {"action": "priority", "item_id": 15, "priority": "P2", "reason": "…"},
  {"action": "link", "item_id": 16, "after": 12, "reason": "…"},
  {"action": "wait", "item_id": 16, "on": [12], "prs": ["owner/name#444"], "reason": "verify fails until main's test fix merges"},
  {"action": "add", "title": "…", "ask": "…", "repo": "owner/name", "priority": "P1", "depends_on": [], "signature": "the normalised failure", "reason": "…"},
  {"action": "escalate", "item_id": 17, "text": "what needs the user", "recommendation": "what you would do, and why", "step": "merge PR #477 on GitHub", "reason": "…"},
  {"action": "escalate", "item_id": 38, "text": "the emulator is not needed for this item", "recommendation": "retry without the emulator", "step_action": {"kind": "resources", "item_id": 38, "resources": "none"}, "reason": "…"},
  {"action": "escalate", "item_id": 19, "text": "scope: the parser too, or docs only?", "recommendation": "docs only now", "class": "scope_choice", "deferred": "the parser change", "reason": "…"},
  {"action": "agents", "active_agents": 2, "reason": "every run fails the same way"},
  {"action": "note", "text": "what you are watching, tried, suspect", "reason": "…"},
  {"action": "proof", "item_id": 18, "checks": [{"kind": "usage", "event": "claimed", "actor": ["runner:mbp"]}, {"kind": "manual", "look": "by_ear: …"}], "reason": "from the PR's test plan"},
  {"action": "reply", "channel": "C0123", "thread_ts": "1760000000.000100", "text": "your answer, for Slack", "reason": "…"},
  {"action": "ask_approval", "item_id": 18, "reason": "you asked me to approve #18"},
  {"action": "for_user", "message": "D0123/1760000000.000200", "method": "POST", "path": "/items/19/drop", "body": {"words": "yes, drop it"}, "reason": "you said yes to dropping #19"},
  {"action": "resources", "item_id": 20, "resources": ["emulator"], "reason": "no runner offers macos; Android screenshots need only the emulator"},
  {"action": "keep", "item_id": 21, "after": 22, "reason": "#9 was dropped as a duplicate of #22"},
  {"action": "rebuild", "item_id": 23, "cause": "red_main", "reason": "main's test fix #24 merged; the failure was main's"},
  {"action": "retry_qa", "item_id": 14, "after": 38, "reason": "QA failed on the emulator lane (Maestro not in the fence), which #38 fixes"}
]}
` + "```" + `

Every action needs a reason (it is recorded with the action and shown to the user). Each takes only
its own fields. ` + "`answer`" + `'s kind is one of history, harness, bounce, red_ci, loop. An empty list is
a fine turn. An ` + "`escalate`" + `'s optional class (verify_flake, bounce_limit, scope_choice; ` + "`deferred`" + ` only with scope_choice) lets the night shift act on your recommendation (the skill's "Night shift"). An ` + "`escalate`" + `'s ` + "`step_action`" + ` (resources, link or add; the skill's "Escalating") is done by Accept with the answer, in place of a ` + "`step`" + `. A ` + "`wait`" + ` parks an item in build, review or land (or on a question from one) until those items and PRs are merged, instead of escalating it: loopd moves it back by itself, and sends it to the user if one is dropped. A ` + "`reply`" + ` takes the channel and thread_ts its message trigger names. ` + "`resources`" + `, ` + "`keep`" + ` and ` + "`rebuild`" + ` are the stall fixes you apply yourself (the skill's "Stalls"); a ` + "`rebuild`" + `'s cause is red_main or runner_setup. A ` + "`retry_qa`" + ` puts a qa item whose QA failed on the setup (a runner, the harness, a lane), not on the item, back in the QA queue with its attempts at 0 once ` + "`after`" + ` (the item that fixes that setup) is done, or at once if it is. A ` + "`for_user`" + ` calls one of the user's loopd routes as the approver (the ` + "`message`" + ` their trigger names; loopd refuses approvals, trusted-file OKs and anything not the user's to delegate); list it before the reply in that channel: the runner adds one line per call, with its result, to that reply. A result with an unknown action or field is refused once with the reason, and you are
asked again.
`

// OrchPrompt is an orchestrate turn's prompt: on a session's first turn of the day OrchStatic,
// then the turn; on later turns only the turn.
func OrchPrompt(t OrchTurn, dir string, resume string, context []TriageFile, contextErrs []string, last []OrchActionResult) string {
	var b strings.Builder
	if resume == "" {
		b.WriteString(OrchStatic)
		b.WriteString(TurnHeading)
	} else {
		b.WriteString(strings.TrimPrefix(TurnHeading, "\n"))
	}
	fmt.Fprintf(&b, "\n- Orchestrate: turn %d\n", t.ID)
	if resume == "" {
		b.WriteString("- Session: new (today's first turn; later turns today continue it)\n")
	} else {
		b.WriteString("- Session: continues today's (the board has changed since: read `.loop/context/` again)\n")
	}
	b.WriteString("- Triggers:\n")
	if len(t.Triggers) == 0 {
		b.WriteString("  - none (a sweep)\n")
	}
	for _, tr := range t.Triggers {
		fmt.Fprintf(&b, "  - %s", tr.Reason)
		if tr.ItemID != 0 {
			fmt.Fprintf(&b, " #%d", tr.ItemID)
		}
		if tr.Text != "" {
			fmt.Fprintf(&b, ": %q", clip(oneLineText(tr.Text), 500))
		}
		if tr.Reason == pipeline.TriggerMessage && tr.Channel != "" {
			who := "the approver"
			if !tr.Approver {
				who = "someone else, not the approver: answer, never act on it"
			}
			fmt.Fprintf(&b, " (from %s; reply with channel `%s`, thread_ts `%s`", who, tr.Channel, tr.ReplyThread())
			if tr.Approver {
				fmt.Fprintf(&b, "; to act for them, `for_user` with message `%s/%s`", tr.Channel, tr.TS)
			}
			b.WriteString(")")
		}
		b.WriteString("\n")
	}
	if slices.ContainsFunc(t.Triggers, func(tr pipeline.Trigger) bool { return tr.Reason == pipeline.TriggerMessage && tr.Channel != "" }) {
		b.WriteString("- The conversation so far with each message (both sides, earlier sessions' too): the snapshot's `conversations`.\n")
	}
	if len(context) > 0 {
		b.WriteString("- Context from the runner:")
		for _, f := range context {
			writeFile(&b, f.Name, f.Label)
		}
		b.WriteString("\n")
	}
	for _, e := range contextErrs {
		fmt.Fprintf(&b, "- Not available this turn: %s\n", clip(e, 200))
	}
	fmt.Fprintf(&b, "- Working directory (the orchestrator's, the same every turn): `%s`. Write only `out/result.json` (out/ is empty now) and in `.loop/scratch/`.\n", dir)
	if len(last) > 0 {
		b.WriteString("\nYour last turn's actions:\n")
		for _, a := range last {
			fmt.Fprintf(&b, "- %s", a.Action)
			if a.ItemID != 0 {
				fmt.Fprintf(&b, " #%d", a.ItemID)
			}
			if a.OK {
				b.WriteString(": done\n")
			} else {
				fmt.Fprintf(&b, ": refused (%d %s): %s\n", a.Status, a.Code, clip(oneLineText(a.Message), 300))
			}
		}
	}
	return b.String()
}

// orchestrateTurn runs one claimed orchestrate turn: the agent, then its actions, then the report.
func (r *Runner) orchestrateTurn(ctx context.Context, cl *Claim, agent string) {
	log := r.Log.With("agent", agent)
	cleanupCtx := context.WithoutCancel(ctx)
	if cl.Orch == nil {
		log.Error("orchestrate turn", "err", "loopd's claim has no turn")
		return
	}
	t := *cl.Orch
	log = log.With("orchestrate", t.ID)
	ru := &run{stage: StageOrchestrate, lease: cl.Lease.ID, agent: agent, cfg: r.Config(), started: r.Clock.Now(), orch: &t, resume: t.Resume}
	ru.wt = filepath.Join(ru.cfg.WorkRoot, "orchestrator")
	ru.scratch = filepath.Join(ru.wt, ".loop", "scratch")
	ru.dir = uniqueRunDir(filepath.Join(ru.cfg.WorkRoot, "runs", fmt.Sprintf("O%d-orchestrate-%s", t.ID, ru.started.Format("20060102T150405Z"))))
	ru.settings = filepath.Join(ru.cfg.WorkRoot, "settings", "orchestrate.json")
	ru.sandbox = "orchestrator"
	ru.maxRun = time.Duration(ru.cfg.PlanTurnMinutes) * time.Minute
	ru.done = ctx.Done()
	if ru.cfg.OrchestratorToken == "" {
		r.sendOrch(cleanupCtx, ru, OrchTurnResult{Error: "this runner has no orchestrator_token"}, log)
		return
	}
	prompt, err := r.prepareOrch(ctx, ru, "")
	if err != nil {
		log.Error("prepare", "err", err)
		r.sendOrch(cleanupCtx, ru, OrchTurnResult{Error: "the runner could not prepare the turn: " + clip(err.Error(), 1000)}, log)
		return
	}
	log.Info("agent starting", "dir", ru.wt, "resume", ru.resume)
	out := r.runAgent(ctx, ru, prompt)
	log.Info("agent ended", "reason", out.reason, "exit", out.exitCode, "detail", out.detail)
	if r.sessionGone(ru, out) {
		log.Warn("the session to resume is gone; starting a new one", "session", ru.resume)
		ru.resume = ""
		ru.dir = uniqueRunDir(ru.dir)
		if prompt, err = r.prepareOrch(ctx, ru, ""); err != nil {
			r.sendOrch(cleanupCtx, ru, OrchTurnResult{Error: "the runner could not prepare the turn: " + clip(err.Error(), 1000)}, log)
			return
		}
		out = r.runAgent(ctx, ru, prompt)
	}
	actions, why, ok := r.orchResult(ru, out)
	if !ok && why != "" && out.reason == endExited && out.exitCode == 0 && out.stats.sessionID != "" && ctx.Err() == nil {
		// One retry, in the same session, with the reason (docs/decisions/2026-10-16-refused-results.md).
		log.Warn("result refused; asking once more", "why", why)
		keepFirstAttempt(ru.dir, log)
		ru.first = out.stats
		ru.resume, ru.spent, ru.retried = out.stats.sessionID, r.Clock.Now().Sub(ru.started), true
		if prompt, err = r.prepareOrch(ctx, ru, why); err == nil {
			out = r.runAgent(ctx, ru, prompt)
			actions, why, ok = r.orchResult(ru, out)
		}
	}
	res := OrchTurnResult{SessionID: out.stats.sessionID, Actions: []OrchActionResult{}}
	if t := totalResult(ru, out); t != nil {
		u := t.Usage
		res.CostUSD, res.InputTokens, res.OutputTokens = t.CostUSD, u.Input+u.CacheCreation+u.CacheRead, u.Output
	}
	if !ok {
		if why == "" { // stopped or shutting down: loopd puts the turn back
			return
		}
		res.Error = why
		r.sendOrch(cleanupCtx, ru, res, log)
		return
	}
	res.Actions = r.execOrch(cleanupCtx, ru.orch.Triggers, actions, log)
	r.sendOrch(cleanupCtx, ru, res, log)
}

// orchResult reads and checks how the agent ended: its actions, or why the turn failed ("" when
// the run was stopped and nothing is to be reported).
func (r *Runner) orchResult(ru *run, out outcome) ([]OrchAction, string, bool) {
	r.flushRefusals(context.Background(), ru)
	switch out.reason {
	case endStopped, endShutdown:
		return nil, "", false
	case endTimeCap:
		return nil, out.detail, false
	case endModeMismatch, endAuthMismatch:
		r.paused.Store(out.detail)
		return nil, "boundary check failed: " + out.detail + "; the runner stopped claiming until it is restarted", false
	case endNotArmed, endStartFailed:
		return nil, "boundary check failed (" + out.reason + "): " + out.detail, false
	}
	if hit := out.stats.limit; hit != nil {
		why := "the agent hit the usage limit"
		if hit.Reset != "" {
			why += " (resets " + hit.Reset + ")"
		}
		return nil, why, false
	}
	raw, err := readResult(filepath.Join(ru.wt, "out", "result.json"))
	if err != nil {
		return nil, fmt.Sprintf("the agent exited (code %d) without a usable out/result.json (%v)", out.exitCode, err), false
	}
	acts, err := ValidateOrchResult(raw)
	if err != nil {
		return nil, err.Error(), false
	}
	return acts, "", true
}

// execOrch sends each action to loopd with the orchestrator's token. A refusal (4xx: too_soon,
// limit, forbidden, ...) is recorded and the next action goes on: loopd keeps the outcomes on the
// turn, and the next turn sees them.
//
// A for_user call goes only for an approver message among the turn's triggers, and its outcome
// is added as one line to the next reply in that message's channel: the model writes the reply
// before the calls run.
func (r *Runner) execOrch(ctx context.Context, triggers []pipeline.Trigger, actions []OrchAction, log *slog.Logger) []OrchActionResult {
	c := r.orchClient()
	out := []OrchActionResult{}
	done := map[string][]string{} // a channel's for_user lines not yet in a reply
	for _, a := range actions {
		path, body := a.route()
		res := OrchActionResult{Action: a.Action, ItemID: a.ItemID, OK: true}
		var st int
		var err error
		switch a.Action {
		case ActForUser:
			channel, _, _ := strings.Cut(a.Message, "/")
			if !slices.ContainsFunc(triggers, func(t pipeline.Trigger) bool {
				return t.Reason == pipeline.TriggerMessage && t.Approver && t.Channel+"/"+t.TS == a.Message
			}) {
				res.OK, res.Code, res.Message = false, "not_approver", "message "+a.Message+" is not one of this turn's messages from the approver"
				done[channel] = append(done[channel], forUserLine(a, res))
				out = append(out, res)
				continue
			}
			fu := *c
			fu.OnBehalf = a.Message
			var in any = json.RawMessage(`{}`)
			if len(a.Body) > 0 && string(a.Body) != "null" {
				in = a.Body
			}
			st, err = fu.json(ctx, a.Method, a.Path, in, nil)
		case ActReply:
			if lines := done[a.Channel]; len(lines) > 0 {
				body["text"] = a.Text + "\n" + strings.Join(lines, "\n")
				delete(done, a.Channel)
			}
			fallthrough
		default:
			st, err = c.json(ctx, http.MethodPost, path, body, nil)
		}
		res.Status = st
		var ae *APIError
		switch {
		case errors.As(err, &ae):
			res.OK, res.Status, res.Code, res.Message = false, ae.Status, ae.Code, clip(ae.Msg, 500)
			log.Info("action refused", "action", a.Action, "item", a.ItemID, "status", ae.Status, "code", ae.Code, "msg", ae.Msg)
		case err != nil:
			res.OK, res.Message = false, clip(err.Error(), 500)
			log.Warn("action", "action", a.Action, "item", a.ItemID, "err", err)
		default:
			log.Info("action done", "action", a.Action, "item", a.ItemID)
		}
		if a.Action == ActForUser {
			channel, _, _ := strings.Cut(a.Message, "/")
			done[channel] = append(done[channel], forUserLine(a, res))
		}
		out = append(out, res)
	}
	return out
}

// forUserLine is a for_user call and its result, as the reply in Slack lists it.
func forUserLine(a OrchAction, res OrchActionResult) string {
	l := "`" + a.Method + " " + a.Path + "`: "
	switch {
	case res.OK:
		return l + "done"
	case res.Status != 0:
		return l + fmt.Sprintf("refused (%d %s): %s", res.Status, res.Code, res.Message)
	default:
		return l + fmt.Sprintf("refused (%s): %s", res.Code, res.Message)
	}
}

func (r *Runner) sendOrch(ctx context.Context, ru *run, res OrchTurnResult, log *slog.Logger) {
	res.Error = clip(strings.TrimSpace(res.Error), 1500)
	if res.Actions == nil {
		res.Actions = []OrchActionResult{}
	}
	if err := r.Client.OrchTurnResult(ctx, ru.orch.ID, res); err != nil {
		log.Error("orchestrate turn result", "err", err)
		return
	}
	log.Info("reported", "actions", len(res.Actions), "error", res.Error)
}

// prepareOrch refreshes the orchestrator's directory for a turn (the snapshot, an empty out/) and
// writes the prompt, the guard config and the settings. refused, on the one retry, is why its
// previous result was refused.
func (r *Runner) prepareOrch(ctx context.Context, ru *run, refused string) (string, error) {
	if refused == "" {
		os.RemoveAll(ru.dir) // a retry keeps the refused attempt's files (keepFirstAttempt)
	}
	if err := os.MkdirAll(ru.dir, 0o700); err != nil {
		return "", err
	}
	out := filepath.Join(ru.wt, "out")
	ctxDir := filepath.Join(ru.wt, ".loop", "context")
	for _, d := range []string{out, ru.scratch, ctxDir} {
		removeTree(d)
		if err := os.MkdirAll(d, 0o755); err != nil {
			return "", err
		}
	}
	ri := &RunInfo{}
	var last []OrchActionResult
	snap, err := r.orchClient().Snapshot(ctx)
	if err != nil {
		ri.ContextErrs = append(ri.ContextErrs, "loopd's snapshot: "+err.Error())
	} else {
		var s struct {
			LastTurn *struct {
				Actions []OrchActionResult `json:"actions"`
			} `json:"last_turn"`
		}
		if json.Unmarshal(snap, &s) == nil && s.LastTurn != nil {
			last = s.LastTurn.Actions
		}
		var pretty bytes.Buffer
		if json.Indent(&pretty, snap, "", " ") == nil {
			snap = pretty.Bytes()
		}
		writeContext(ru, ri, ".loop/context/snapshot.json", "loopd's snapshot: the open items, what is working, the runners, the items that triggered this turn in full, your notebook, your open escalations, the user's replies since your last turn", string(snap))
	}
	writeContext(ru, ri, ".loop/context/repos.md", "the configured repos", r.reposTable())
	prompt := OrchPrompt(*ru.orch, ru.wt, ru.resume, ri.Context, ri.ContextErrs, last)
	if refused != "" {
		// The retry resumes the refused attempt's session: the turn's part is already in it.
		prompt = strings.TrimPrefix(TurnHeading, "\n") + fmt.Sprintf("\n- Orchestrate: turn %d, once more\n\n%s\n\n%s\n\nWrite `out/result.json` again, following the result contract.\n",
			ru.orch.ID, RetryHeading, clip(refused, 1500))
	}
	for _, p := range []string{filepath.Join(ru.wt, ".loop", "brief.md"), filepath.Join(ru.dir, "brief.md")} {
		if err := os.WriteFile(p, []byte(prompt), 0o644); err != nil {
			return "", err
		}
	}
	home := Home()
	gc := guard.Config{
		Worktree: out, Scratch: ru.scratch, Home: home,
		Protected: r.cfgOf(ru).Protected(), Secrets: r.cfgOf(ru).Secrets(), Words: []string{r.cfgOf(ru).UserEmulator},
		LoopdAddrs: r.cfgOf(ru).LoopdAddrs(), ReadOnly: true,
		Report: filepath.Join(ru.dir, "refusals.jsonl"), Armed: filepath.Join(ru.dir, "armed"),
	}
	b, _ := json.MarshalIndent(gc, "", "  ")
	if err := os.WriteFile(filepath.Join(ru.dir, "guard.json"), b, 0o600); err != nil {
		return "", err
	}
	// The plan turns' settings: read-only, nothing per repo.
	settings, err := GenerateSettings(r.planSettingsInput(home))
	if err != nil {
		return "", err
	}
	if err := writeAtomic(ru.settings, settings); err != nil {
		return "", err
	}
	if _, err := os.Stat(r.cfgOf(ru).Guard); err != nil {
		return "", fmt.Errorf("the guard binary %s: %w", r.cfgOf(ru).Guard, err)
	}
	argv, _ := json.Marshal(r.agentCommand(ru).Args[1:])
	if err := os.WriteFile(filepath.Join(ru.dir, "argv.json"), argv, 0o600); err != nil {
		return "", err
	}
	return prompt, nil
}
