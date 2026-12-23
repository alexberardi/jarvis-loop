package pipeline

import (
	"slices"
	"strings"
	"time"
)

// Self-unstick (item #25): the low-risk fixes the orchestrator may apply itself for a stall that is
// not a product decision, and the stall watchdog. Each fix is narrow by construction, checked here:
// resources only shrink to what a live runner offers, a dependency is unlinked only once it is done
// or closed, and a rebuild for a red main or a runner setup fault runs once per head. Product
// decisions, held-merge approvals, drops and agent counts stay the user's.

const (
	// TriggerUnservable: loopd flagged an item no runner offers (KindUnservable): the orchestrator
	// looks at once, as it may narrow the item's resources.
	TriggerUnservable = "unservable"
	// TriggerUnmoved: an open item had no event for UnmovedAfter (the watchdog).
	TriggerUnmoved = "unmoved"
)

// UnmovedAfter is how long an open item may go without an event before the watchdog gives it one
// orchestrator look.
const UnmovedAfter = 2 * time.Hour

// Unmoved says an item that last moved at since has been still for UnmovedAfter at now.
func Unmoved(since, now time.Time) bool {
	return !since.IsZero() && !now.Before(since.Add(UnmovedAfter))
}

// UnmovedHours is the "Nh" of "unmoved for Nh".
func UnmovedHours(since, now time.Time) int { return int(now.Sub(since) / time.Hour) }

// CheckNarrowResources refuses a resources change the orchestrator may not make: the item must be
// unservable now (no live runner offers its resources), want must drop at least one of them and add
// none, and a runner seen lately must offer want (and the repo).
func CheckNarrowResources(it Item, want []string, runners []RunnerSeen, now time.Time) error {
	if it.Stage == Done || it.Stage == Closed || BeforeBuild(it) {
		return errf(CodeWrongStage, "item is %s: only a triaged, open item's resources are narrowed", it.Stage)
	}
	if len(Unservable(it.Resources, it.Repo, runners, now)) == 0 {
		return errf(CodeInvalidField, "a runner offers #%d's resources already: nothing to narrow", it.ID)
	}
	for _, r := range want {
		if !slices.Contains(it.Resources, r) {
			return errf(CodeLimit, "resources only narrow: %q is not one of #%d's (%s); adding one is the user's", r, it.ID, strings.Join(it.Resources, ", "))
		}
	}
	if len(want) >= len(it.Resources) {
		return errf(CodeInvalidField, "resources must drop at least one of %s", strings.Join(it.Resources, ", "))
	}
	if m := Unservable(want, it.Repo, runners, now); len(m) > 0 {
		return errf(CodeLimit, "no runner seen in the last %s offers %s either: escalate instead", RunnerSeenWindow, strings.Join(m, " + "))
	}
	return nil
}

// The causes the orchestrator may rebuild an item for itself: the failure was not the change's.
const (
	RebuildRedMain     = "red_main"     // main was red under the PR, and is fixed
	RebuildRunnerSetup = "runner_setup" // the runner's setup failed (a missing tool, the fence), not the code
)

// RebuildCauses are the causes an orchestrator rebuild may give.
var RebuildCauses = []string{RebuildRedMain, RebuildRunnerSetup}

// CheckUnstickRebuild refuses a rebuild the orchestrator may not do: cause must be one of
// RebuildCauses, the item must wait in needs_you on a verify failure or a red CI (outcome and
// question of the event that put it there) with a build to send back, and it is once per head
// (rebuilt are the heads it was rebuilt on before).
func CheckUnstickRebuild(it Item, cause string, outcome Outcome, rebuilt []string) error {
	if !slices.Contains(RebuildCauses, cause) {
		return errf(CodeInvalidField, "cause must be one of %s; any other rebuild is the user's", strings.Join(RebuildCauses, ", "))
	}
	if it.Stage != NeedsYou || !Rebuildable(it) {
		return errf(CodeWrongStage, "item is %s, not a needs_you item with a build", it.Stage)
	}
	if outcome != VerifyFailed && !strings.HasPrefix(it.Question, "CI failed on") {
		return errf(CodeWrongStage, "the item waits on a question, not a verify failure or red CI: that is the user's")
	}
	if slices.Contains(rebuilt, it.HeadSHA) {
		return errf(CodeLimit, "already rebuilt once on this head; the next one is the user's")
	}
	return nil
}

// UnstickRebuildNotes are the builder's notes of an orchestrator rebuild.
func UnstickRebuildNotes(cause, reason string) string {
	if cause == RebuildRedMain {
		return MainRedNotes + " (the orchestrator: " + strings.TrimSpace(reason) + ")"
	}
	return "The orchestrator judged the failure a runner setup fault, not this change (" + strings.TrimSpace(reason) +
		"): do not change code for it; rebuild the same change so the runner's verify runs again, and fix only what the new verify output shows is this change's."
}

// KindKept is the orchestrator's "keep" on an item whose dependency (or waited-on PR) was
// closed: back to its stage, re-linked to a replacement when one is given.
const KindKept = "kept"

// ApplyKeep answers the keep, change or drop question an item asks when a dependency or a PR it
// waited on was closed (lastKind, the kind of the event that put it in needs_you:
// dependency_closed, wait_pr_closed) with keep: the item goes back to its stage. Change and drop
// stay the user's, as does any other question.
func ApplyKeep(it Item, lastKind, reason string) (Transition, error) {
	if it.Stage != NeedsYou || (lastKind != "dependency_closed" && lastKind != "wait_pr_closed") {
		return Transition{}, errf(CodeWrongStage, "#%d does not wait on a closed dependency's keep, change or drop question; that is the user's", it.ID)
	}
	tr, err := ApplyAnswer(it, "Keep: go on without it (the orchestrator: "+strings.TrimSpace(reason)+").")
	tr.Kind = KindKept
	return tr, err
}
