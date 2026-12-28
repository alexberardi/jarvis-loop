package pipeline

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Transient run failures (docs/phases/10-goals.md section 7): a run that failed on the network, a
// git lock or GitHub's own 5xx did nothing wrong, so loopd puts the item back in its stage after a
// backoff instead of in needs_you. Only the failure after AutoRetries retries of the same class
// goes to needs_you (where the orchestrator gets a turn, as for any run failure). The table comes
// from the stops recorded 2026-10-14..26; each row has a test with a real message.

// KindAutoRetried is the event of a transient failure put back in its stage.
const KindAutoRetried = "auto_retried"

// AutoRetries is how many transient failures of one class in a row are retried; the next one goes
// to needs_you.
const AutoRetries = 2

// AutoRetryBackoff is the wait before the n-th retry (index n-1).
var AutoRetryBackoff = []time.Duration{2 * time.Minute, 10 * time.Minute}

var transientFailures = []struct {
	class string
	re    *regexp.Regexp
}{
	{"network", regexp.MustCompile(`(?i)unable to access '|could not resolve host|connection (reset|refused|timed out)|` +
		`i/o timeout|tls handshake timeout|early eof|remote end hung up|operation timed out|` +
		`HTTP 50[0234]|50[234] (bad gateway|service unavailable|gateway timeout)|` +
		`was not able to connect|error connecting to api\.github\.com`)},
	{"git_lock", regexp.MustCompile(`could not lock config file|index\.lock': File exists|Unable to create '.*\.lock'|cannot lock ref`)},
	// The runner's memory cap killed the run (runner/memcap.go, #58): retried once (OOMRetries).
	{ClassOOM, regexp.MustCompile(`^out of memory: `)},
	// A verify the run's time cap cut short (runner errVerifyCapped, #230): the runner kept the
	// build's result, so the retry runs only the verify, with a fresh cap.
	{ClassVerifyCap, regexp.MustCompile(`the run's time cap cut verify short`)},
}

// ClassVerifyCap is a verify the run's time cap cut short: not the runner's toolchain (no infra
// item) nor the item's; retried AutoRetries times, then the user's (a verify longer than a whole cap).
const ClassVerifyCap = "verify_cap"

// ClassOOM is a run the runner's memory cap killed: a harness error, retried OOMRetries times
// (another kill at the same limit is likely) before it goes to needs_you.
const ClassOOM = "oom"

// OOMRetries is how many memory-cap kills in a row are retried.
const OOMRetries = 1

// TransientClass is the class of a run failure's error if it is transient, else "". Only the
// runner's own text counts: the agent's "Last output:" after it may say anything.
func TransientClass(msg string) string {
	if i := strings.Index(msg, "Last output:"); i >= 0 {
		msg = msg[:i]
	}
	for _, t := range transientFailures {
		if t.re.MatchString(msg) {
			return t.class
		}
	}
	return ""
}

// AutoRetry turns a run failure's transition (tr, from ApplyAdvance with outcome failed: it put
// before, the item as it was, in needs_you) into a retry: the item stays in its stage, claimable
// after the backoff. prior is how many retries of class came since the item's last real advance.
// ok is false when tr is to be applied as it is (not a failure into needs_you, or the retries are
// used up).
func AutoRetry(tr Transition, before Item, class string, prior int, now time.Time) (Transition, bool) {
	limit := AutoRetries
	if class == ClassOOM {
		limit = OOMRetries
	}
	if class == "" || tr.Outcome != Failed || tr.To != NeedsYou || prior >= limit || !tr.From.IsWork() {
		return tr, false
	}
	it := tr.Item
	it.Stage, it.ReturnStage, it.Question = tr.From, before.ReturnStage, before.Question
	it.NotBefore = now.Add(AutoRetryBackoff[prior])
	tr.Item, tr.To, tr.Kind = it, tr.From, KindAutoRetried
	tr.Data["class"] = class
	tr.Data["attempt"] = prior + 1
	tr.Data["not_before"] = it.NotBefore.UTC().Format(time.RFC3339)
	tr.Data["note"] = fmt.Sprintf("transient %s failure %d of %d: retrying after %s", class, prior+1, limit+1, AutoRetryBackoff[prior])
	return tr, true
}
