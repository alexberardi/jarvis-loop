package runner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// Result is .loop/result.json, what the agent says it did. Nothing in it is trusted for the
// pipeline's rules: the runner reports git's head and paths, pushes the branch and opens the PR
// itself (docs/decisions/2026-10-15-runner-pushes.md).
type Result struct {
	Outcome string `json:"outcome"`
	// PRTitle and PRBody are what the runner opens (or updates) the PR with.
	PRTitle string `json:"pr_title,omitempty"`
	PRBody  string `json:"pr_body,omitempty"`
	// HeadSHA is optional: when given, it must be HEAD (what the agent meant to hand over).
	HeadSHA     string     `json:"head_sha,omitempty"`
	Summary     string     `json:"summary,omitempty"`
	NotVerified []string   `json:"not_verified,omitempty"`
	Evidence    []Evidence `json:"evidence,omitempty"`
	NeedsReview bool       `json:"needs_review,omitempty"`
	// SecurityReview (a review's approval): a content risk (auth, tokens, secrets, permissions, new
	// hosts, what a merge ships) for an independent security review, not the user; SecurityWhy is
	// that risk in one line (docs/decisions/2026-12-25-security-review-approves-content-holds.md).
	SecurityReview bool   `json:"security_review,omitempty"`
	SecurityWhy    string `json:"security_why,omitempty"`
	Question       string `json:"question,omitempty"`
	// DecisionKind (review's bounce past the cap): what the question asks the user to decide
	// (pipeline.DecisionKinds).
	DecisionKind string `json:"decision_kind,omitempty"`
	// NewFiles (review's fixed) are the files the review's fix adds: the runner commits them with
	// the changes to tracked files, and refuses any other untracked file.
	NewFiles []string `json:"new_files,omitempty"`
	// NeedsQA (triage's reproduced, review's approved): once merged, the item waits in qa for the
	// user's own check (docs/decisions/2026-10-15-qa.md).
	NeedsQA bool `json:"needs_qa,omitempty"`
	// Proof (build's ready_for_pr) is how the loop can tell, once merged, that the change works:
	// a list of checks (pipeline.ParseProof; docs/decisions/2026-10-18-qa-proofs.md).
	Proof json.RawMessage `json:"proof,omitempty"`

	// Wait's (build or review): the items (On) and PRs (owner/name#444) its next step needs done
	// first, and why (docs/decisions/2026-10-22-waiting-stage.md).
	On     []int64  `json:"on,omitempty"`
	PRs    []string `json:"prs,omitempty"`
	Reason string   `json:"reason,omitempty"`

	// Triage's.
	Repo      string   `json:"repo,omitempty"`
	Area      string   `json:"area,omitempty"`
	Size      string   `json:"size,omitempty"`
	Risk      string   `json:"risk,omitempty"`
	Resources []string `json:"resources,omitempty"`
	// ChangeKind (code, docs, test) and Builder (qwen, claude) are optional: a P2 size-S docs or
	// test change may build with qwen, and triage may name the builder
	// (docs/decisions/2026-10-19-qwen-routing.md). loopd checks the values.
	ChangeKind string `json:"change_kind,omitempty"`
	Builder    string `json:"builder,omitempty"`
	// Notes are triage's notes for the build agent, or review's list for a bounce.
	Notes string `json:"notes,omitempty"`
	// Review is the review's text for the PR comment.
	Review string `json:"review,omitempty"`
	// Why is a routing run's reason for the repo it named.
	Why string `json:"why,omitempty"`
	// AskSteps (review's) is the ask's steps, each judged against the diff: done, not done (with
	// the item filed for it, if any) or out of scope. An approval with a step not done and not
	// filed after the item is a bounce (UnfiledSteps; docs/decisions/2026-10-20-partial-prs.md).
	AskSteps []AskStep `json:"ask_steps,omitempty"`

	// QA's (qa.go): a reopen's failing step, a needs_user's category (Reason says why).
	FailingStep string `json:"failing_step,omitempty"`
	Category    string `json:"category,omitempty"`
}

// AskStep is one step of the item's ask as review judged it.
type AskStep struct {
	Step   string `json:"step"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	// FollowUp is the item filed for a step not done (it must depend on this item).
	FollowUp int64 `json:"follow_up,omitempty"`
}

// The statuses of an ask step.
const (
	StepDone       = "done"
	StepNotDone    = "not_done"
	StepOutOfScope = "out_of_scope"
)

// MaxAskSteps bounds a review's ask_steps.
const MaxAskSteps = 30

// checkAskSteps checks review's ask_steps: a step, a known status, and a reason for any step not
// done.
func checkAskSteps(steps []AskStep) error {
	if len(steps) > MaxAskSteps {
		return fmt.Errorf("ask_steps: at most %d steps", MaxAskSteps)
	}
	for i, st := range steps {
		switch {
		case !textOK(st.Step, 500):
			return fmt.Errorf("ask_steps[%d]: step is required (at most 500 characters)", i)
		case !slices.Contains([]string{StepDone, StepNotDone, StepOutOfScope}, st.Status):
			return fmt.Errorf("ask_steps[%d]: status must be %s, %s or %s", i, StepDone, StepNotDone, StepOutOfScope)
		case st.Status != StepDone && !textOK(st.Reason, 1000):
			return fmt.Errorf("ask_steps[%d]: a step %s needs a reason (at most 1000 characters)", i, st.Status)
		case st.FollowUp < 0 || (st.FollowUp != 0 && st.Status != StepNotDone):
			return fmt.Errorf("ask_steps[%d]: follow_up is the item filed for a step not_done", i)
		}
	}
	return nil
}

// UnfiledSteps are the steps review marked not done whose follow-up is not an item filed after
// this one (followedBy: the open items that depend on it).
func UnfiledSteps(steps []AskStep, followedBy []int64) []AskStep {
	var out []AskStep
	for _, st := range steps {
		if st.Status == StepNotDone && (st.FollowUp == 0 || !slices.Contains(followedBy, st.FollowUp)) {
			out = append(out, st)
		}
	}
	return out
}

// BounceUnfiled turns a review's approval that names steps of the ask not done, and not filed, into
// a bounce: the build agent finishes them, or asks for them to be filed as items after this one.
func BounceUnfiled(v Result, unfiled []AskStep) Result {
	var b strings.Builder
	b.WriteString("The review approved, but marked steps of the ask not done with no item filed after this one for them. Do each in this PR, or return a question asking for it to be filed as an item after this one (loop add --after):\n")
	for _, st := range unfiled {
		fmt.Fprintf(&b, "\n- %s (%s)", oneLine(st.Step), oneLine(st.Reason))
		if st.FollowUp != 0 {
			fmt.Fprintf(&b, "; #%d is not an open item filed after this one", st.FollowUp)
		}
	}
	v.Outcome, v.Notes = "bounce", b.String()
	v.Review = "**The runner turned this approval into a bounce:** steps of the ask are not done and not filed.\n\n" + strings.TrimSpace(v.Review)
	v.NeedsReview, v.SecurityReview, v.SecurityWhy, v.NeedsQA, v.Summary, v.NotVerified = false, false, "", false, "", nil
	return v
}

// Evidence names a file under .loop/evidence and what it shows.
type Evidence struct {
	File  string `json:"file"`
	Label string `json:"label"`
}

// GitFacts are what the runner computed itself.
type GitFacts struct {
	HeadSHA string
	// RemoteHead is the item branch's head on the remote ("" when it is not there).
	RemoteHead string
	// ChangedPaths are `git diff --name-status base...HEAD` lines.
	ChangedPaths []string
	// Dirty are `git status --porcelain` lines: changes in the worktree that are not committed.
	Dirty []string
}

// Expect is what the run allows.
type Expect struct {
	Stage string
}

// Valid is a result the runner will act on, with git's values.
type Valid struct {
	Result
	Paths []string
	// ProofChecks is the proof as checked (nil: none stated).
	ProofChecks *pipeline.Proof
}

// OutcomeReadyForPR is the build agent's "done": committed on the item's branch, for the runner
// to push and open the PR. The runner then reports loopd's pr_opened.
const OutcomeReadyForPR = "ready_for_pr"

// OutcomeRouted is a triage run that only named the repo of an item that had none: the runner
// reports loopd's routed, and the item is triaged again with that repo checked out.
const OutcomeRouted = "routed"

// OutcomeFixed is a review that made the small, mechanical changes it would have asked for
// itself, in its worktree: the runner commits and pushes them, and the new head goes back to
// review for another agent's check of that delta (reviewfix.go).
const OutcomeFixed = "fixed"

// OutcomeWait is a build or review agent parking its item until other work is done: the runner
// reports loopd's wait, and loopd moves the item back once that work is merged.
const OutcomeWait = "wait"

// MaxWaits is the most items and PRs one wait may name.
const MaxWaits = 20

// StageOutcomes are the outcomes an agent may return per stage (the runner itself reports
// pr_opened, failed and usage_limit).
var StageOutcomes = map[string][]string{
	StageTriage: {"reproduced", OutcomeRouted, "not_reproducible", "question"},
	StageBuild:  {OutcomeReadyForPR, "question", OutcomeWait},
	StageReview: {"approved", OutcomeFixed, "bounce", OutcomeWait},
	StageQA:     {"verified", "reopen", "needs_user"},
}

// outcomeFields are the fields each outcome may carry (besides "outcome"): a field of another
// outcome is refused, so an agent cannot slip, say, a repo into a build result.
var outcomeFields = map[string][]string{
	"question":         {"question"},
	OutcomeReadyForPR:  {"pr_title", "pr_body", "head_sha", "summary", "not_verified", "evidence", "needs_review", "proof"},
	"reproduced":       {"repo", "area", "size", "risk", "resources", "change_kind", "builder", "summary", "notes", "evidence", "not_verified", "needs_qa"},
	OutcomeRouted:      {"repo", "why"},
	OutcomeWait:        {"on", "prs", "reason"},
	"not_reproducible": {"summary", "notes", "evidence", "not_verified"},
	"approved":         {"summary", "review", "head_sha", "evidence", "not_verified", "needs_review", "security_review", "security_why", "needs_qa", "ask_steps"},
	"bounce":           {"notes", "review", "head_sha", "evidence", "ask_steps", "question", "decision_kind"},
	OutcomeFixed:       {"summary", "review", "head_sha", "evidence", "not_verified", "needs_review", "security_review", "needs_qa", "ask_steps", "new_files"},
	"verified":         {"summary", "evidence", "not_verified"},
	"reopen":           {"summary", "failing_step", "evidence", "not_verified"},
	"needs_user":       {"summary", "category", "reason", "evidence", "not_verified"},
}

// Limits on what the agent's triage and review text may be.
const (
	MaxNotes   = 20000
	MaxReview  = 60000
	MaxSummary = 4000
	MaxWhy     = 500
)

// decodeResult parses result.json strictly and checks the outcome is one of the stage's and the
// fields are the outcome's.
func decodeResult(raw []byte, stage string) (Result, error) {
	var r Result
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("result.json is not valid JSON for the contract: %v", err)
	}
	if !slices.Contains(StageOutcomes[stage], r.Outcome) {
		return r, fmt.Errorf("outcome %q is not an outcome of %s (want one of %s)", r.Outcome, stage, strings.Join(StageOutcomes[stage], ", "))
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return r, fmt.Errorf("result.json is not a JSON object: %v", err)
	}
	for k := range keys {
		if k != "outcome" && !slices.Contains(outcomeFields[r.Outcome], k) {
			return r, fmt.Errorf("field %q is not part of outcome %s", k, r.Outcome)
		}
	}
	return r, nil
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Limits on evidence (loopd's per-file cap, and a count) and on the PR text (GitHub's are 256
// and 65,536 characters; the runner adds a footer to the body).
const (
	MaxEvidenceFiles = 20
	MaxEvidenceBytes = 20 << 20
	// MaxVideoBytes is loopd's cap for an MP4 (a QA run's recording).
	MaxVideoBytes = 60 << 20
	MaxPRTitle    = 256
	MaxPRBody     = 60000
)

// validWait checks a wait: at least one item or PR, at most MaxWaits, and a one-line reason.
func validWait(r Result) error {
	switch {
	case len(r.On)+len(r.PRs) == 0:
		return fmt.Errorf("outcome wait names nothing to wait on: give on (item ids) or prs (owner/name#444)")
	case len(r.On)+len(r.PRs) > MaxWaits:
		return fmt.Errorf("outcome wait names more than %d items and PRs", MaxWaits)
	case !oneLineOK(r.Reason, MaxWhy):
		return fmt.Errorf("reason must be one line of 1 to %d characters: why it waits", MaxWhy)
	}
	for _, n := range r.On {
		if n <= 0 {
			return fmt.Errorf("on: %d is not an item id", n)
		}
	}
	for _, p := range r.PRs {
		if strings.TrimSpace(p) == "" || strings.ContainsAny(p, " ,\r\n") || len(p) > 200 {
			return fmt.Errorf("prs: %q is not a PR (owner/name#444)", p)
		}
	}
	return nil
}

// WaitFields are a wait's fields for loopd's wait outcome.
func WaitFields(r Result) map[string]string {
	on := make([]string, len(r.On))
	for i, n := range r.On {
		on[i] = strconv.FormatInt(n, 10)
	}
	return map[string]string{"on": strings.Join(on, ","), "prs": strings.Join(r.PRs, ","), "reason": strings.TrimSpace(r.Reason)}
}

// ValidateResult parses and checks a result against the stage and git. loopDir is the worktree's
// .loop directory.
func ValidateResult(raw []byte, want Expect, facts GitFacts, loopDir string) (Valid, error) {
	r, err := decodeResult(raw, want.Stage)
	if err != nil {
		return Valid{}, err
	}
	if r.Outcome == "question" {
		if strings.TrimSpace(r.Question) == "" {
			return Valid{}, fmt.Errorf("outcome question but the question is empty")
		}
		return Valid{Result: r}, nil
	}
	if r.Outcome == OutcomeWait {
		return Valid{Result: r}, validWait(r)
	}
	title := strings.TrimSpace(r.PRTitle)
	switch {
	case title == "" || strings.ContainsAny(title, "\r\n") || utf8.RuneCountInString(title) > MaxPRTitle:
		return Valid{}, fmt.Errorf("pr_title must be one line of 1 to %d characters", MaxPRTitle)
	case strings.TrimSpace(r.PRBody) == "" || utf8.RuneCountInString(r.PRBody) > MaxPRBody:
		return Valid{}, fmt.Errorf("pr_body must be markdown of 1 to %d characters", MaxPRBody)
	case strings.TrimSpace(r.Summary) == "":
		return Valid{}, fmt.Errorf("summary is required")
	case r.HeadSHA != "" && (!shaRe.MatchString(r.HeadSHA) || r.HeadSHA != facts.HeadSHA):
		return Valid{}, fmt.Errorf("head_sha %q disagrees with git (HEAD is %s)", r.HeadSHA, facts.HeadSHA)
	case len(facts.Dirty) > 0:
		return Valid{}, fmt.Errorf("the worktree has uncommitted changes (%s); ready_for_pr means everything is committed, and the runner pushes only commits",
			clip(strings.Join(facts.Dirty, ", "), 400))
	case len(facts.ChangedPaths) == 0:
		return Valid{}, fmt.Errorf("no commits change anything against the base branch")
	}
	var proof *pipeline.Proof
	if len(r.Proof) > 0 && string(r.Proof) != "null" {
		if proof, err = pipeline.ParseProof(string(r.Proof), pipeline.ProofByBuild); err != nil {
			return Valid{}, fmt.Errorf("%s", strings.TrimPrefix(err.Error(), pipeline.CodeInvalidField+": "))
		}
		var b bytes.Buffer
		if err := json.Compact(&b, r.Proof); err != nil {
			return Valid{}, err
		}
		r.Proof = b.Bytes()
	}
	r.PRTitle = title
	r.HeadSHA = facts.HeadSHA
	for _, p := range normPaths(facts.ChangedPaths) {
		if strings.Contains(p, "\t.loop/") {
			return Valid{}, fmt.Errorf("the commits contain the runner's .loop/ files (%s)", p)
		}
	}
	files, skipped, err := EvidenceFiles(loopDir)
	if err != nil {
		return Valid{}, err
	}
	if err := checkNamedNotSkipped(r, skipped); err != nil {
		return Valid{}, err
	}
	if len(files) == 0 {
		return Valid{}, fmt.Errorf("ready_for_pr needs at least one evidence file in .loop/evidence")
	}
	for _, e := range r.Evidence {
		c := path.Clean(e.File)
		if !strings.HasPrefix(c, "evidence/") || strings.Count(c, "/") != 1 {
			return Valid{}, fmt.Errorf("evidence entry %q must name a file directly in evidence/", e.File)
		}
	}
	return Valid{Result: r, Paths: facts.ChangedPaths, ProofChecks: proof}, nil
}

// normPaths turns name-status lines ("M\tx", "M x", "R100\ta\tb") into a sorted canonical form.
func normPaths(lines []string) []string {
	var out []string
	for _, l := range lines {
		var parts []string
		if strings.Contains(l, "\t") {
			parts = strings.Split(strings.TrimSpace(l), "\t")
		} else {
			parts = strings.Fields(l)
		}
		if len(parts) < 2 || parts[0] == "" {
			out = append(out, "?"+l)
			continue
		}
		parts[0] = strings.ToUpper(parts[0][:1])
		for i, p := range parts[1:] {
			if u, err := strconv.Unquote(p); err == nil && strings.HasPrefix(p, `"`) { // git C-quotes some names
				parts[i+1] = u
			}
		}
		out = append(out, strings.Join(parts, "\t"))
	}
	sort.Strings(out)
	return out
}

// EvidenceFile is one file to upload.
type EvidenceFile struct {
	Name string
	Path string
	Size int64
}

// EvidenceFiles lists .loop/evidence: regular files only (a symlink could point at a secret),
// at most MaxEvidenceFiles, each at most MaxEvidenceBytes. Directories and dotfiles (a tool's own
// state, like .claude/) are not evidence: they are skipped and named in skipped, not uploaded.
// A symlink or any other irregular entry is still refused.
func EvidenceFiles(loopDir string) (files []EvidenceFile, skipped []string, err error) {
	dir := filepath.Join(loopDir, "evidence")
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !st.IsDir() {
		return nil, nil, fmt.Errorf(".loop/evidence is not a directory")
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	var errs []error
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		fi, err := os.Lstat(p)
		if err != nil {
			return nil, nil, err
		}
		if !fi.Mode().IsRegular() && !fi.IsDir() {
			return nil, nil, fmt.Errorf("evidence %s is not a regular file", e.Name())
		}
		if fi.IsDir() || strings.HasPrefix(e.Name(), ".") {
			skipped = append(skipped, e.Name())
			continue
		}
		if limit := int64(MaxEvidenceBytes); fi.Size() > limit && !(strings.HasSuffix(strings.ToLower(e.Name()), ".mp4") && fi.Size() <= MaxVideoBytes) {
			errs = append(errs, fmt.Errorf("evidence %s is %d bytes; at most 20 MB (60 MB for an .mp4)", e.Name(), fi.Size()))
		}
		files = append(files, EvidenceFile{Name: e.Name(), Path: p, Size: fi.Size()})
	}
	if len(files) > MaxEvidenceFiles {
		errs = append(errs, fmt.Errorf(".loop/evidence has %d files; at most %d", len(files), MaxEvidenceFiles))
	}
	if err := joinErrs(errs); err != nil {
		return nil, nil, err
	}
	return files, skipped, nil
}

// checkNamedNotSkipped refuses a result that names, as its evidence, an entry EvidenceFiles
// skipped: the agent meant it as evidence, and it would not be uploaded.
func checkNamedNotSkipped(r Result, skipped []string) error {
	for _, e := range r.Evidence {
		if name := strings.TrimPrefix(path.Clean(e.File), "evidence/"); slices.Contains(skipped, name) {
			return fmt.Errorf("evidence entry %q is a directory or a dotfile, not a file the runner uploads", e.File)
		}
	}
	return nil
}

// checkEvidenceEntries checks the result's evidence entries name files directly in evidence/.
func checkEvidenceEntries(r Result) error {
	var errs []error
	for _, e := range r.Evidence {
		c := path.Clean(e.File)
		if !strings.HasPrefix(c, "evidence/") || strings.Count(c, "/") != 1 {
			errs = append(errs, fmt.Errorf("evidence entry %q must name a file directly in evidence/ (no subfolders)", e.File))
		}
	}
	return joinErrs(errs)
}

func textOK(s string, max int) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= max
}

func oneLineOK(s string, max int) bool {
	return textOK(s, max) && !strings.ContainsAny(s, "\r\n")
}

// TriageExpect is what a triage result is checked against: the item's repo ("" when it has none)
// and how to resolve a repo the agent names (by config key or slug) to its slug.
type TriageExpect struct {
	ItemRepo string
	Resolve  func(name string) (slug string, ok bool)
}

// ValidateTriage checks a triage result. A reproduced result for an item with no repo must name a
// configured repo (the runner reports its slug); for an item with one, it may only repeat it (and
// the runner drops it). Nothing the agent says reaches loopd unchecked.
func ValidateTriage(raw []byte, want TriageExpect) (Result, error) {
	r, err := decodeResult(raw, StageTriage)
	if err != nil {
		return r, err
	}
	switch r.Outcome {
	case "question":
		if strings.TrimSpace(r.Question) == "" {
			return r, fmt.Errorf("outcome question but the question is empty")
		}
		return r, nil
	case OutcomeRouted:
		if want.ItemRepo != "" {
			return r, fmt.Errorf("the item's repo is already %s: routed is only for an item with none (triage it instead)", want.ItemRepo)
		}
		slug, ok := want.Resolve(strings.TrimSpace(r.Repo))
		if strings.TrimSpace(r.Repo) == "" || !ok {
			return r, fmt.Errorf("routed must name one of the configured repos in repo, not %q", r.Repo)
		}
		if !oneLineOK(r.Why, MaxWhy) {
			return r, fmt.Errorf("why must be one line of 1 to %d characters: why this repo", MaxWhy)
		}
		r.Repo, r.Why = slug, strings.TrimSpace(r.Why)
		return r, nil
	case "reproduced":
		switch {
		case !oneLineOK(r.Area, 100):
			return r, fmt.Errorf("area must be one line of 1 to 100 characters")
		case !slices.Contains([]string{"S", "M", "L"}, r.Size):
			return r, fmt.Errorf("size must be S, M or L")
		case r.Risk != "normal" && r.Risk != "hold":
			return r, fmt.Errorf("risk must be normal or hold")
		}
		for _, res := range r.Resources {
			if !slices.Contains(pipeline.Resources, res) {
				return r, fmt.Errorf("unknown resource %q (have %s)", res, strings.Join(pipeline.Resources, ", "))
			}
		}
		repo := strings.TrimSpace(r.Repo)
		switch {
		case want.ItemRepo == "" && repo == "":
			return r, fmt.Errorf("the item has no repo: reproduced must name one of the configured repos in repo")
		case repo != "":
			slug, ok := want.Resolve(repo)
			if !ok {
				return r, fmt.Errorf("repo %q is not a configured repo", repo)
			}
			if want.ItemRepo != "" {
				if itemSlug, _ := want.Resolve(want.ItemRepo); itemSlug != slug {
					return r, fmt.Errorf("the item's repo is %s; triage cannot change it to %s", want.ItemRepo, repo)
				}
				slug = "" // already set: nothing to report
			}
			r.Repo = slug
		}
	}
	switch {
	case !textOK(r.Summary, MaxSummary):
		return r, fmt.Errorf("summary is required (at most %d characters)", MaxSummary)
	case !textOK(r.Notes, MaxNotes):
		return r, fmt.Errorf("notes are required: what you checked, and for the build agent what to change and how to verify (at most %d characters)", MaxNotes)
	}
	return r, checkEvidenceEntries(r)
}

// ValidateReview checks a review result for the head the run reviewed.
func ValidateReview(raw []byte, head string) (Result, error) {
	r, err := decodeResult(raw, StageReview)
	if err != nil {
		return r, err
	}
	if r.HeadSHA != "" && r.HeadSHA != head {
		return r, fmt.Errorf("head_sha %q is not the reviewed commit %s", r.HeadSHA, head)
	}
	r.HeadSHA = head
	if r.Outcome == OutcomeWait {
		return r, validWait(r)
	}
	if err := checkAskSteps(r.AskSteps); err != nil {
		return r, err
	}
	switch r.Outcome {
	case "approved":
		if !textOK(r.Summary, MaxSummary) {
			return r, fmt.Errorf("summary is required (at most %d characters)", MaxSummary)
		}
		if !textOK(r.Review, MaxReview) {
			return r, fmt.Errorf("review (the PR comment) is required (at most %d characters)", MaxReview)
		}
		if r.SecurityReview && strings.TrimSpace(r.SecurityWhy) == "" {
			return r, fmt.Errorf("security_why is required with security_review: the content risk, one line")
		}
	case OutcomeFixed:
		if !oneLineOK(r.Summary, MaxFixSubject) {
			return r, fmt.Errorf("summary is required: one line, the fix's commit subject (at most %d characters)", MaxFixSubject)
		}
		if !textOK(r.Review, MaxReview) {
			return r, fmt.Errorf("review (the PR comment: what you checked, and what you fixed) is required (at most %d characters)", MaxReview)
		}
		if len(r.NewFiles) > MaxFixNewFiles {
			return r, fmt.Errorf("new_files: at most %d (a review's fix is small)", MaxFixNewFiles)
		}
		for _, f := range r.NewFiles {
			if c := path.Clean(f); !oneLineOK(f, 300) || c != f || path.IsAbs(c) || c == "." || c == ".." || strings.HasPrefix(c, "../") || strings.HasPrefix(c, ".loop/") {
				return r, fmt.Errorf("new_files: %q is not a clean path in the worktree", f)
			}
		}
	case "bounce":
		if r.Question != "" && !textOK(r.Question, MaxSummary) {
			return r, fmt.Errorf("question is at most %d characters", MaxSummary)
		}
		if !textOK(r.Notes, MaxNotes) {
			return r, fmt.Errorf("notes are required: what the build agent must change (at most %d characters)", MaxNotes)
		}
		if strings.TrimSpace(r.Review) == "" {
			r.Review = r.Notes
		}
		if utf8.RuneCountInString(r.Review) > MaxReview {
			return r, fmt.Errorf("review is at most %d characters", MaxReview)
		}
	}
	return r, checkEvidenceEntries(r)
}

// MaxFixSubject bounds a review fix's summary, its commit subject; MaxFixNewFiles its new files.
const (
	MaxFixSubject  = 200
	MaxFixNewFiles = 10
)

// ReviewCheck is what CheckReviewCap judges a review result against.
type ReviewCheck struct {
	// Bounces is the item's bounce count; Qwen: its head is a qwen build (whose bounces loopd
	// never counts, so never caps); Held: it is on the hold list; FixHead: its head is the
	// previous review's own fix.
	Bounces             int
	Qwen, Held, FixHead bool
}

// CheckReviewCap checks a valid review result against the item (docs/decisions/2026-12-24-review-finishes.md):
// a review fixes only a PR off the hold list, never a head that is already a review's fix, and
// never what needs a person (needs_review); past pipeline.BounceCap bounces a bounce asks the
// user one question with a decision kind.
func CheckReviewCap(r Result, c ReviewCheck) error {
	if r.Outcome == OutcomeFixed {
		switch {
		case c.FixHead:
			return fmt.Errorf("this head is the previous review's own fix: approve it or bounce it; a fix is never fixed by the next review")
		case c.Held:
			return fmt.Errorf("the item is on the hold list: a review never fixes a held PR itself; approve it or bounce it")
		case r.NeedsReview:
			return fmt.Errorf("a change that needs a person's review is not fixed by review: approve with needs_review instead, or bounce")
		case r.SecurityReview:
			return fmt.Errorf("a change that needs a security review is not fixed by review: approve with security_review instead, or bounce")
		}
	}
	if r.Outcome != "bounce" || c.Qwen || c.Bounces < pipeline.BounceCap {
		return nil
	}
	if strings.TrimSpace(r.Question) == "" || !slices.Contains(pipeline.DecisionKinds, r.DecisionKind) {
		return fmt.Errorf("the item was sent back %d times: no generic bounce now. If what is left is small and mechanical, make the change yourself and return %q; "+
			"if it is a real problem, return bounce with question (one specific question the user can answer, with your recommendation) and decision_kind (%s)",
			c.Bounces, OutcomeFixed, strings.Join(pipeline.DecisionKinds, ", "))
	}
	return nil
}
