package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// Step action kinds: the loop commands an escalation's step may be, which Accept runs for the
// approver instead of holding for their hand (#40).
const (
	StepResources = "resources"
	StepLink      = "link"
	StepAdd       = "add"
)

// StepAction is a step the loop can do itself once the approver says yes: Accept runs it, as the
// approver, in the same transaction as the answer. ItemID is the item a resources or link step
// changes (0: the escalation's). An add's id goes into the answer: the recommendation's "{item}"
// becomes "#N" (or "(filed as #N)" is appended), so the agent is not asked for it again.
type StepAction struct {
	Kind      string  `json:"kind"`
	ItemID    int64   `json:"item_id,omitempty"`
	Resources string  `json:"resources,omitempty"`
	After     []int64 `json:"after,omitempty"`
	Title     string  `json:"title,omitempty"`
	Ask       string  `json:"ask,omitempty"`
	Repo      string  `json:"repo,omitempty"`
	Priority  string  `json:"priority,omitempty"`
}

// checkStep fills a step action's item (escItem, the escalation's) and refuses one Accept could
// not run.
func checkStep(a StepAction, escItem int64) (StepAction, error) {
	a.Kind = strings.TrimSpace(a.Kind)
	switch a.Kind {
	case StepResources, StepLink:
		if a.ItemID == 0 {
			a.ItemID = escItem
		}
		if a.ItemID <= 0 {
			return a, errf(pipeline.CodeMissingField, "a %s step needs item_id (or an escalation about an item)", a.Kind)
		}
		if a.Kind == StepResources && strings.TrimSpace(a.Resources) == "" {
			return a, errf(pipeline.CodeMissingField, "a resources step needs resources (\"none\" clears them)")
		}
		if a.Kind == StepLink && len(a.After) == 0 {
			return a, errf(pipeline.CodeMissingField, "a link step needs after: the items to wait for")
		}
	case StepAdd:
		if strings.TrimSpace(a.Title) == "" {
			return a, errf(pipeline.CodeMissingField, "an add step needs a title")
		}
	default:
		return a, errf(pipeline.CodeInvalidField, "step_action kind is resources, link or add, not %q", a.Kind)
	}
	return a, nil
}

// Describe is what Accept will do, for the message.
func (a StepAction) Describe() string {
	switch a.Kind {
	case StepResources:
		return fmt.Sprintf("set #%d's resources to %s", a.ItemID, strings.TrimSpace(a.Resources))
	case StepLink:
		ids := make([]string, len(a.After))
		for i, id := range a.After {
			ids[i] = fmt.Sprintf("#%d", id)
		}
		return fmt.Sprintf("make #%d wait for %s", a.ItemID, strings.Join(ids, ", "))
	case StepAdd:
		return fmt.Sprintf("file %q", strings.TrimSpace(a.Title))
	}
	return ""
}

// stepActionOf is an escalation's step action, or nil.
func stepActionOf(data map[string]any) (*StepAction, error) {
	raw, ok := data["step_action"]
	if !ok || raw == nil {
		return nil, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var a StepAction
	if err := json.Unmarshal(b, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// runStep runs an accepted step action as actor in tx, and returns the answer: the recommendation
// with an added item's id put in.
func (s *Store) runStep(tx *sql.Tx, actor string, a StepAction, recommendation string) (string, error) {
	switch a.Kind {
	case StepResources:
		rule, then := s.resourcesRule(a.ItemID, a.Resources)
		_, err := s.humanIn(tx, actor, a.ItemID, rule, then)
		return recommendation, err
	case StepLink:
		_, err := s.humanIn(tx, actor, a.ItemID, linkRule(a.After), nil)
		return recommendation, err
	case StepAdd:
		it, err := s.addItemIn(tx, actor, NewItem{Title: a.Title, Ask: a.Ask, Repo: a.Repo, Priority: a.Priority})
		if err != nil {
			return "", err
		}
		ref := fmt.Sprintf("#%d", it.ID)
		if strings.Contains(recommendation, "{item}") {
			return strings.ReplaceAll(recommendation, "{item}", ref), nil
		}
		return recommendation + " (filed as " + ref + ")", nil
	}
	return "", errf(pipeline.CodeInvalidField, "unknown step_action kind %q", a.Kind)
}

// StepSeen is what the loop can see changed since escalation escalationID that a hand step may
// have done: an item filed, the item's resources or links changed. Done says it with the answer,
// so a step that was not done shows before the item fails the same way again. Empty: nothing.
func (s *Store) StepSeen(ctx context.Context, escalationID int64) ([]string, error) {
	esc, err := s.GetEvent(ctx, escalationID)
	if err != nil {
		return nil, err
	}
	evs, err := scanEventRows(s.r.QueryContext(ctx, `SELECT `+eventCols+` FROM events WHERE id > ?
		AND (kind = 'created' OR (item_id = ? AND kind IN (?, ?))) ORDER BY id`,
		esc.ID, esc.ItemID, pipeline.KindResources, KindLinked))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range evs {
		switch e.Kind {
		case "created":
			out = append(out, fmt.Sprintf("#%d filed", e.ItemID))
		case pipeline.KindResources:
			to := fmt.Sprint(e.Data["to"])
			if l, ok := e.Data["to"].([]any); ok {
				to = "none"
				if len(l) > 0 {
					to = strings.Trim(fmt.Sprint(l), "[]")
				}
			}
			out = append(out, fmt.Sprintf("#%d's resources set to %s", e.ItemID, to))
		case KindLinked:
			out = append(out, fmt.Sprintf("#%d linked after %v", e.ItemID, e.Data["after"]))
		}
	}
	return out, nil
}
