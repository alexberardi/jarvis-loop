package pipeline

import "time"

// The stuck detector (docs/phases/10-goals.md section 7): an item run in its work stage at least
// once (store.stuckInfo) and still there after longer than the stage normally takes gets an orchestrator turn (TriggerStuck); one stuck past
// StuckBriefFactor times that is in the user's brief with its age, last error and what was tried.
// Unlike IdleLimits, the clock runs from when the item entered the stage (or, later, when its last
// dependency merged or its unservable flag cleared: waiting is not being stuck), so retries and
// requeues inside the stage do not reset it. The limits are from the October board's p90s (build
// under 1 h, review 0.3 h, land 0.2 h), with room for land's CI.

// TriggerStuck: an item stayed in its stage past StuckAfter.
const TriggerStuck = "stuck"

// StuckAfter is how long an item may stay in a work stage before it is stuck.
var StuckAfter = map[Stage]time.Duration{
	Triage: 30 * time.Minute,
	Build:  90 * time.Minute,
	Review: 30 * time.Minute,
	Land:   45 * time.Minute,
}

// StuckBriefFactor: stuck this many times StuckAfter puts the item in the user's brief.
const StuckBriefFactor = 2

// StuckLevel is 0 (not stuck), 1 (stuck: the orchestrator's) or 2 (long stuck: also in the brief)
// for an item in stage since since.
func StuckLevel(stage Stage, since, now time.Time) int {
	limit, ok := StuckAfter[stage]
	switch {
	case !ok || since.IsZero():
		return 0
	case !now.Before(since.Add(StuckBriefFactor * limit)):
		return 2
	case !now.Before(since.Add(limit)):
		return 1
	}
	return 0
}
