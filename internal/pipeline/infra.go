package pipeline

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Infra failures (docs/decisions/2026-12-24-infra-failures-to-operator.md): a run that failed on
// the runner, its toolchain or its config, not on the item. The item never goes to needs_you for
// one: it waits on a P1 infra item (SourceInfra, one per cause) that is the operator's, and goes
// back to its stage once that item is done (merged, or closed by the operator once the cause is
// gone).

// SourceInfra is the source of an infra item: the operator's (Operator), never a ping to the user.
const SourceInfra = "infra"

// Infra classes.
const (
	InfraSetup        = "setup"         // the run's prepare or setup (the toolchain) failed
	InfraVerifyConfig = "verify_config" // a runner.json verify step failed before testing the change
	InfraCap          = "cap"           // the memory cap killed the run again after its retry
	InfraStaleHead    = "stale_head"    // the review was of a head the PR had left
	InfraLockWait     = "lock_wait"     // runs keep going over their cap waiting for a shared lock (MaxLockRequeues)
)

var infraFailures = []struct {
	class string
	re    *regexp.Regexp
}{
	{InfraSetup, regexp.MustCompile(`^the runner could not prepare the run: |^the runner's verify did not run: `)},
	// runner.VerifyConfigReason and runner.VerifyMaskedReason.
	{InfraVerifyConfig, regexp.MustCompile(`^runner config: |^the runner's verify .* this is the runner's config, not the change`)},
	{InfraStaleHead, regexp.MustCompile(`^PR #\d+ is OPEN at \S+, but the review is of `)},
}

// notInfra are runner errors that are a decision about the item after all: a commit someone else
// pushed to its branch (keep it or not) is the user's.
var notInfra = regexp.MustCompile(`have diverged; reconcile them by hand`)

// InfraClass is the infra class of a run failure's error, "" when it may be the item's. transient
// is its TransientClass: an OOM kill gets here only once its retries are spent. Only the runner's
// own text counts, as for TransientClass.
func InfraClass(msg, transient string) string {
	switch transient {
	case "":
	case ClassOOM:
		return InfraCap
	default:
		return "" // a network or git lock failure past its retries stays the user's, as before
	}
	if i := strings.Index(msg, "Last output:"); i >= 0 {
		msg = msg[:i]
	}
	if notInfra.MatchString(msg) {
		return ""
	}
	for _, f := range infraFailures {
		if f.re.MatchString(msg) {
			return f.class
		}
	}
	return ""
}

// InfraTitle is the infra item's title: its signature, one open item per class, runner and cause
// (the error with its paths, shas and numbers normalised away).
func InfraTitle(class, runner, msg string) string {
	if i := strings.Index(msg, "Last output:"); i >= 0 {
		msg = msg[:i]
	}
	cause := NormaliseSignature(strings.TrimPrefix(strings.TrimPrefix(msg, "the runner could not prepare the run: "), "runner config: "))
	if class == InfraStaleHead {
		cause = "review of a head the PR had left" // the PR number is all that differs
	}
	t := fmt.Sprintf("infra: %s on runner %s: %s", class, runner, cause)
	if len(t) > 200 {
		t = t[:197] + "..."
	}
	return t
}

// infraStep is the hand step each class usually needs.
var infraStep = map[string]string{
	InfraSetup:        "fix the runner's toolchain (reinstall what its setup is missing) on that box",
	InfraVerifyConfig: "fix the verify step in the runner's runner.json (its command or the paths it needs)",
	InfraCap:          "raise the runner's memory cap for the repo in runner.json, or move the item to a bigger runner",
	InfraStaleHead:    "nothing, usually: the PR moved while it was reviewed; drop this to send the item back",
	InfraLockWait:     "find what holds the runner's verify lock so long (a hung verify or build) on that box, or give it fewer slots",
}

// InfraQuestion is the infra item's question: what the operator does, by hand or as code.
func InfraQuestion(class, runner, msg string, item int64) string {
	if i := strings.Index(msg, "Last output:"); i >= 0 {
		msg = msg[:i]
	}
	return fmt.Sprintf("By hand: %s, then drop this item: the items waiting on it go back to their stage (if code must change, answer with the fix: it goes to build). "+
		"Runner %s, %s failure on #%d: %s", infraStep[class], runner, class, item, clipRunes(strings.TrimSpace(msg), 600))
}

// Operator reports whether an item is the operator's, not the user's: an infra item. Its question
// and escalations go to `loop brief` (OPERATOR), never to the user's Slack.
func Operator(it Item) bool { return it.Source == SourceInfra }

// ApplyInfraWait turns a run failure's transition (tr, into needs_you; before is the item as it
// was) into a wait on infra, the infra item filed for the failure's class: back in its stage, with
// infra added to its DependsOn, parked in waiting (triage, which cannot wait, stays and waits for
// the dependency). ok is false when tr applies as it is (not a run failure into needs_you).
func ApplyInfraWait(tr Transition, before Item, infra int64, class string, stages map[int64]Stage, now time.Time) (Transition, bool) {
	if tr.Outcome != Failed || tr.To != NeedsYou || !tr.From.IsWork() {
		return tr, false
	}
	it := tr.Item
	it.Stage, it.ReturnStage, it.Question = tr.From, before.ReturnStage, before.Question
	if !slices.Contains(it.DependsOn, infra) {
		it.DependsOn = append(slices.Clone(it.DependsOn), infra)
	}
	reason := fmt.Sprintf("a %s failure of the runner, not of this item: infra #%d", class, infra)
	var out Transition
	if _, ok := Waitable(it); ok {
		w, err := ApplyWait(it, []int64{infra}, nil, stages, reason, now)
		if err != nil {
			return tr, false
		}
		out = w
	} else {
		out = Transition{Item: it, From: tr.From, To: it.Stage, Kind: "waiting",
			Data: map[string]any{"waits_on": fmt.Sprintf("#%d", infra), "return_stage": string(it.Stage), "on": []int64{infra}, "reason": reason}}
	}
	for k, v := range tr.Data {
		if _, ok := out.Data[k]; !ok {
			out.Data[k] = v
		}
	}
	out.Data["infra_class"], out.Data["infra_item"] = class, infra
	out.Outcome = Failed
	return out, true
}
