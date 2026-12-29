package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// Automated QA (docs/decisions/2026-12-23-automated-qa.md): a runner whose config names the qa
// stage claims merged items in qa. A QA agent (skills/qa) checks the merged change from a checkout
// of its merge commit the way a user would, records an MP4 of the check, and reports verified,
// reopen or needs_user. It gets the ask, the merged diff and the goal's scenarios, never the
// builder's or the reviewer's notes.

// StageQA is the QA run's stage; a runner takes it only when its config names it.
const StageQA = "qa"

// The QA agent's outcomes, and what the runner reports for each.
var qaOutcomes = map[string]pipeline.Outcome{"verified": pipeline.QAPassed, "reopen": pipeline.QAReopen, "needs_user": pipeline.QANeedsUser}

// The kinds of QA target (QATarget.Kind).
const (
	QATargetSandbox = "sandbox"
	QATargetStaging = "staging"
)

// QATarget is where a repo's QA runs check the merged change: the dev-box sandbox the repo's
// harness brings up (the default), or a staging install that already runs every merged main.
// The staging URL and test logins are in EnvFile (KEY=value lines), which only the harness's
// commands read: never argv, logs or evidence. URLEnv names the variable holding the URL, and
// VersionPath the route that reports the running build (default /health).
type QATarget struct {
	Kind        string `json:"kind"`
	URLEnv      string `json:"url_env,omitempty"`
	EnvFile     string `json:"env_file,omitempty"`
	VersionPath string `json:"version_path,omitempty"`
}

func (t *QATarget) check(name string) error {
	switch t.Kind {
	case QATargetSandbox:
	case QATargetStaging:
		if t.URLEnv == "" || t.EnvFile == "" {
			return fmt.Errorf("config: qa_target %q: staging needs url_env and env_file", name)
		}
		if strings.ContainsAny(t.URLEnv, " =$'\"") {
			return fmt.Errorf("config: qa_target %q: url_env must be a variable name", name)
		}
		t.EnvFile = Expand(t.EnvFile)
		if t.VersionPath == "" {
			t.VersionPath = "/health"
		}
	default:
		return fmt.Errorf("config: qa_target %q: kind must be %s or %s", name, QATargetSandbox, QATargetStaging)
	}
	return nil
}

// QATargetFor is the QA target of the repo configured under key (zero: the sandbox).
func (c *Config) QATargetFor(key string) QATarget {
	for name, t := range c.QATargets {
		if k, _, ok := c.Repo(name); ok && k == key {
			return t
		}
	}
	return QATarget{Kind: QATargetSandbox}
}

// qaEnv is what a QA run's harness commands get about its target: the env file's path (sourced
// by the commands themselves) and the URL's variable name, never the values.
func qaEnv(t QATarget) []string {
	if t.Kind != QATargetStaging {
		return []string{"LOOP_QA_TARGET=" + QATargetSandbox}
	}
	return []string{"LOOP_QA_TARGET=" + QATargetStaging, "LOOP_QA_ENV_FILE=" + t.EnvFile, "LOOP_QA_URL_VAR=" + t.URLEnv,
		"LOOP_QA_VERSION_PATH=" + t.VersionPath}
}

// prepareQA makes a detached checkout of the item's merge commit, with the merged diff and the
// goal's scenarios (when its feature has a goal) as context.
func (r *Runner) prepareQA(ctx context.Context, ru *run, info *RunInfo) error {
	it := ru.item
	if !shaRe.MatchString(it.MergeSHA) {
		return fmt.Errorf("the item has no merge commit to check (merge %q)", it.MergeSHA)
	}
	unlock := r.lockMirror(ru.mirror)
	err := r.Git.EnsureMirror(ctx, ru.mirror, ru.repo)
	if err == nil {
		err = r.Git.AddDetached(ctx, ru.mirror, ru.wt, it.MergeSHA)
	}
	var diff string
	if err == nil {
		// A squash merge has one parent: its diff is the PR's change.
		diff, err = r.Git.run(ctx, ru.wt, "diff", it.MergeSHA+"^1", it.MergeSHA)
	}
	unlock()
	if err != nil {
		return err
	}
	ru.repoDir = ru.wt
	info.PR, info.HeadSHA = it.PR, it.MergeSHA
	t := ru.cfg.QATargetFor(ru.repoKey)
	info.QATarget = &t
	if len(diff) > MaxDiffBytes {
		diff = diff[:MaxDiffBytes] + fmt.Sprintf("\n\n[cut at %d bytes: run `git show %s` for the rest]\n", MaxDiffBytes, short7(it.MergeSHA))
	}
	writeContext(ru, info, ".loop/context/diff.patch", fmt.Sprintf("the merged change: git diff %s^1 %s", short7(it.MergeSHA), short7(it.MergeSHA)), diff)
	r.goalContext(ctx, ru, info)
	return nil
}

// ValidateQA checks a QA result: one of the verdicts, with a summary; a reopen names the failing
// step, a needs_user one of the categories and a reason. It reports every problem at once (#272):
// the agent gets one retry, and a retry told of one error at a time fixes it and trips the next.
func ValidateQA(raw []byte) (Result, error) {
	r, err := decodeResult(raw, StageQA)
	if err != nil {
		return r, err
	}
	var errs []error
	if strings.TrimSpace(r.Summary) == "" || !oneLineOK(r.Summary, 600) {
		errs = append(errs, fmt.Errorf("summary is required: one line, at most 600 characters"))
	}
	switch r.Outcome {
	case "reopen":
		if strings.TrimSpace(r.FailingStep) == "" || !textOK(r.FailingStep, 1000) {
			errs = append(errs, fmt.Errorf("a reopen names failing_step: the step that failed, at most 1,000 characters"))
		}
	case "needs_user":
		if !slices.Contains(pipeline.QAUserCategories, r.Category) {
			errs = append(errs, fmt.Errorf("category must be one of %s (anything else is yours to check)", strings.Join(pipeline.QAUserCategories, ", ")))
		}
		if strings.TrimSpace(r.Reason) == "" || !textOK(r.Reason, 600) {
			errs = append(errs, fmt.Errorf("a needs_user result says why in reason, at most 600 characters"))
		}
	}
	if len(r.Evidence) == 0 {
		errs = append(errs, fmt.Errorf("evidence is required: the MP4 of the check, or for a change with no screen the harness or test output"))
	}
	return r, joinErrs(append(errs, checkEvidenceEntries(r)))
}

// joinErrs joins the non-nil errors into one line, "; " between them (nil when there are none).
func joinErrs(errs []error) error {
	var msgs []string
	for _, e := range errs {
		if e != nil {
			msgs = append(msgs, e.Error())
		}
	}
	if len(msgs) == 0 {
		return nil
	}
	return errors.New(strings.Join(msgs, "; "))
}

// reportQA uploads the QA run's evidence (the MP4 among it) and reports its verdict.
func (r *Runner) reportQA(ctx context.Context, ru *run, out outcome, raw []byte) {
	v, err := ValidateQA(raw)
	files, everr := r.evidence(ru, v) // checked even when the result is refused, so the retry hears of both
	if everr != nil {
		everr = fmt.Errorf("evidence: %w", everr)
	}
	if err := joinErrs([]error{err, everr}); err != nil {
		r.reject(ctx, ru, out, err.Error())
		return
	}
	if err := redactEvidence(files, runSecrets(ru)); err != nil {
		r.reject(ctx, ru, out, "evidence: "+err.Error())
		return
	}
	ev := v
	ev.Notes = ""
	if !r.uploadNotesAndEvidence(ctx, ru, out, ev, files, "", "") {
		return
	}
	fields := map[string]string{"summary": clip(oneLine(v.Summary), 600)}
	switch v.Outcome {
	case "reopen":
		fields["failing_step"] = clip(v.FailingStep, 1000)
	case "needs_user":
		fields["category"], fields["reason"] = v.Category, clip(v.Reason, 600)
	}
	r.advance(ctx, ru, string(qaOutcomes[v.Outcome]), r.metrics(ru, out, fields), nil)
}

// qaBrief is the QA run's part of the brief: what was merged and where to check it.
func qaBrief(it Item, r RunInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- Repository: `%s` (base branch `%s`%s)\n- Merged: PR #%d as `%s` (your checkout; the change is in `.loop/context/diff.patch`)\n",
		r.Slug, r.Base, groupNote(r.RepoGroup), it.PR, it.MergeSHA)
	t := r.QATarget
	switch {
	case t != nil && t.Kind == QATargetStaging:
		fmt.Fprintf(&b, "- **QA target: staging.** Check the change on the staging install, which runs every merged `%s`. Its URL is in `$%s` and its test logins are in the env file `$LOOP_QA_ENV_FILE`: source it inside each `loop-harness run` command (`set -a; . \"$LOOP_QA_ENV_FILE\"; set +a; ...`), and never print, log or record its values. "+
			"First confirm staging runs a build that contains `%s`: `GET $%s%s` names the running version; it contains the merge when `git merge-base --is-ancestor %s <that commit>` succeeds here. Staging updates about every 10 minutes: check again once a minute for up to 20 minutes, then fall back to the sandbox (`loop-harness up`) and say so in the summary. "+
			"Staging is shared: never reseed, reset or delete its data; name everything you create `qa-%d-…` and delete it before you finish.\n",
			r.Base, t.URLEnv, short7(it.MergeSHA), t.URLEnv, t.VersionPath, short7(it.MergeSHA), it.ID)
	case r.Harness != nil && slices.Contains(it.Resources, pipeline.ResourceEmulator):
		fmt.Fprintf(&b, "- **QA target: an emulator of this run's own** (never `emulator-5554`), through %s's e2e lane, which brings its own sandbox up with the dev model: "+
			"`loop-harness run 'scripts/e2e mobile --name \"$LOOP_SANDBOX\" --mobile-repo \"$LOOP_WORKTREE\" --filter \"<regex of the flows>\"'`. "+
			"It plays the Maestro flows of your checkout's HEAD commit: to check what no flow covers, add `.maestro/qa-%d.yaml` and commit it there (a local commit the runner never pushes; never push it yourself). "+
			"Add `--record \"$LOOP_EVIDENCE_DIR/rec\"` to film each flow for the MP4 (the skill has the rest). `adb` is refused to you, inside `loop-harness run` too. Never prod.\n",
			harnessRepoName(r), it.ID)
	case r.Harness != nil:
		b.WriteString("- **QA target: the dev-box sandbox** the harness brings up from this checkout (`loop-harness up`), with the dev model. Never prod.\n")
	default:
		b.WriteString("- **QA target: none through the runner** (this repo has no harness). Check what you can in your own sandbox (its tests, its CLI); an MP4 is then optional, the test output is the evidence.\n")
	}
	// #41: the proof's manual looks are the QA agent's to check first, not the user's.
	if looks := it.Proof.Looks(); len(looks) > 0 {
		b.WriteString("- **The proof's manual looks, yours to check first** (each starts with why the builder thought only a person could): ")
		for i, l := range looks {
			if i > 0 {
				b.WriteString("; ")
			}
			fmt.Fprintf(&b, "`%s`", strings.ReplaceAll(l, "`", "'"))
		}
		b.WriteString(". Check each on screen, on video or in the logs; leave one to the user (`needs_user`) only when you could not check it and it really is in its category.\n")
	}
	return b.String()
}

// harnessRepoName is the repo whose scripts the harness runs: its own repo, else this one.
func harnessRepoName(r RunInfo) string {
	if r.Harness != nil && r.Harness.Repo != "" {
		return "`" + r.Harness.Repo + "`"
	}
	return "this repo"
}
