package pipeline

import (
	"slices"
	"strings"
)

// Review finishes what it can (docs/decisions/2026-12-24-review-finishes.md): a review may fix a
// small, mechanical point itself (the runner commits and pushes its edit, and the new head goes
// back to review for a check of that delta by another agent), and past BounceCap bounces a review
// never bounces with generic notes again: it fixes and approves, or asks the user one question.

// BounceCap is the bounces (review, verify or red CI) after which a review's bounce must be a
// question for the user with a decision kind.
const BounceCap = 2

// DecisionKinds are what a capped review's question asks the user to decide: how to build it
// (design), what the ask covers (scope), or what the user wants it to do (product).
var DecisionKinds = []string{"design", "scope", "product"}

// DecisionPrefix starts the needs-you question of a capped review's bounce ("Review asks (design): …").
const DecisionPrefix = "Review asks ("

// The fields of a review's back_to_review for its own fix: reviewer_fix "true", and fixed_from,
// the head it reviewed and fixed.
const (
	FieldReviewerFix = "reviewer_fix"
	FieldFixedFrom   = "fixed_from"
)

// cappedBounce is the question a bounce past BounceCap puts to the user, or why it is refused.
func cappedBounce(it Item, f fields) (string, error) {
	q := strings.TrimSpace(f["question"])
	if q == "" {
		return "", errf(CodeMissingField, "the item was sent back %d times: a review now fixes and approves (small changes), "+
			"or asks the user one specific question (question and decision_kind), never another generic bounce", it.BounceCount)
	}
	kind := strings.TrimSpace(f["decision_kind"])
	if !slices.Contains(DecisionKinds, kind) {
		return "", errf(CodeInvalidField, "decision_kind must be one of %s", strings.Join(DecisionKinds, ", "))
	}
	return DecisionPrefix + kind + "): " + q, nil
}

// applyReviewerFix checks a review's back_to_review for its own fix: of the head under review,
// from review only, never on a held item; a needs_qa the review set carries to the item. The fixer becomes the new head's builder, so it can never approve its own fix
// (reviewApproves, claim): another agent checks the delta.
func applyReviewerFix(it *Item, a Advance, from Stage) error {
	if from != Review {
		return errf(CodeWrongStage, "only a review fixes a PR, not %s", from)
	}
	if got := strings.TrimSpace(a.Fields[FieldFixedFrom]); got != it.HeadSHA {
		return errf(CodeSHAMismatch, "the review fixed %q but the PR head is %s", got, it.HeadSHA)
	}
	if a.Agent == "" {
		return errf(CodeMissingField, "agent is required for a reviewer's fix")
	}
	// A held item merges on a review of its whole head (independent review or the user), never on
	// a check of a review's fix alone: its review bounces instead.
	if it.Risk == RiskHold {
		return errf(CodeInvalidField, "the item is on the hold list (%s): a review never fixes it itself", it.HoldReason)
	}
	qa, err := fields(a.Fields).needsQA()
	if err != nil {
		return err
	}
	it.NeedsQA = it.NeedsQA || qa
	it.BuilderAgent = a.Agent
	return nil
}
