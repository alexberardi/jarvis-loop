package runner

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// A review's own fix (docs/decisions/2026-12-24-review-finishes.md): a review that would bounce
// for something small and mechanical edits the worktree itself and returns `fixed`. The agent
// never commits (the guard keeps review read-only); the runner checks the edit is small, commits
// it on the PR's head and pushes it, and the new head goes back to review, where another agent
// checks only that delta (prepareReview's reviewer-fix.md) before land.

// MaxFixLines is the most changed lines (added plus deleted) a review's fix may have.
const MaxFixLines = 50

// ReviewerFixFile is the context file a delta check reads: what the previous review fixed.
const ReviewerFixFile = ".loop/context/reviewer-fix.md"

// CheckReviewerFix checks a review's edit before the runner commits it: `git diff --cached
// --numstat` and `--name-status` lines of the edit. It is small (MaxFixLines, no binary file) and
// touches no path on the hold list (rules, for repo slug) nor a file the runner trusts (deny).
// The error is for the agent: it bounces instead.
func CheckReviewerFix(numstat, nameStatus []string, rules []pipeline.HoldRule, slug string, deny []string) error {
	if len(nameStatus) == 0 {
		return fmt.Errorf("you returned %q but changed nothing in the worktree: edit the files, or approve or bounce", OutcomeFixed)
	}
	lines := 0
	for _, l := range numstat {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		add, err1 := strconv.Atoi(f[0])
		del, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			return fmt.Errorf("your fix changes a binary file (%s): that is not a small fix; bounce instead", f[len(f)-1])
		}
		lines += add + del
	}
	if lines > MaxFixLines {
		return fmt.Errorf("your fix changes %d lines, more than a review fixes (%d): bounce with the notes instead", lines, MaxFixLines)
	}
	paths, err := pipeline.ParseChangedPaths(nameStatus)
	if err != nil {
		return fmt.Errorf("the fix's paths: %v", err)
	}
	if m := pipeline.MatchHoldRules(rules, slug, paths); len(m) > 0 {
		return fmt.Errorf("your fix touches a path on the hold list (%s): a review never edits those; bounce instead", m[0])
	}
	if t := trustedPaths(deny, nameStatus); len(t) > 0 {
		return fmt.Errorf("your fix touches a file the runner trusts (%s): bounce instead", strings.Join(t, ", "))
	}
	return nil
}

// reviewerFix is a committed and pushed review fix.
type reviewerFix struct {
	Head  string
	Paths []string // the PR's changed paths at Head, against the base
}

// commitReviewerFix checks the review's edit (CheckReviewerFix), commits it on the reviewed head
// as the runner and pushes it to the PR's branch (never forced). reject is for the agent (its one
// retry: bounce instead); err fails the run.
func (r *Runner) commitReviewerFix(ctx context.Context, ru *run, v Result) (fix reviewerFix, reject string, err error) {
	it := ru.item
	if ru.branch != it.Branch {
		return fix, fmt.Sprintf("the PR's branch %q is not the loop's own: the runner cannot push your fix; bounce instead", it.Branch), nil
	}
	ctl, err := r.Client.Control(ctx)
	if err != nil {
		return fix, "", fmt.Errorf("the hold rules from loopd: %v", err)
	}
	numstat, names, reject, err := r.Git.stageReviewFix(ctx, ru.wt, it.HeadSHA, v.NewFiles)
	if err == nil && reject == "" {
		if why := CheckReviewerFix(numstat, names, ctl.HoldRules, ru.repo.Slug, ru.repo.DenyWrite); why != nil {
			reject = why.Error()
		}
	}
	if err != nil || reject != "" {
		_, _ = r.Git.run(ctx, ru.wt, "reset", "-q")
		return fix, reject, err
	}
	push := r.Push
	if push == nil {
		push = r.Git.PushBranch
	}
	msg := fmt.Sprintf("review: %s\n\nThe review's own fix on #%d (item #%d); another review checks it before land.", v.Summary, it.PR, it.ID)
	unlock := r.lockMirror(ru.mirror)
	fix.Head, err = r.Git.commitAndPushReviewFix(ctx, ru.wt, ru.mirror, ru.branch, msg, push)
	if err == nil {
		fix.Paths, err = r.Git.DiffPaths(ctx, ru.mirror, ru.repo.Base, fix.Head, it.PR)
	}
	unlock()
	return fix, "", err
}

// stageReviewFix stages a review's edit in its worktree wt, which must still be at the reviewed
// head: the changes to tracked files, and the new files the result names (newFiles). Any other
// untracked file (build or test output the repo does not ignore) is refused, so nothing the agent
// did not mean ships. It returns the staged `--numstat` and `--name-status` lines.
func (g Git) stageReviewFix(ctx context.Context, wt, reviewed string, newFiles []string) (numstat, names []string, reject string, err error) {
	if head, err := g.Head(ctx, wt); err != nil || head != reviewed {
		return nil, nil, "", fmt.Errorf("the review worktree is at %q, not the reviewed head %s (%v)", head, reviewed, err)
	}
	out, err := g.run(ctx, wt, "ls-files", "-z", "--others", "--exclude-standard") // .loop/ is excluded in the mirror
	if err != nil {
		return nil, nil, "", err
	}
	var untracked, stray []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			untracked = append(untracked, f)
		}
	}
	for _, f := range untracked {
		if !slices.Contains(newFiles, f) {
			stray = append(stray, f)
		}
	}
	for _, f := range newFiles {
		if !slices.Contains(untracked, f) {
			return nil, nil, fmt.Sprintf("new_files names %q, which is not a new file in the worktree", f), nil
		}
	}
	if len(stray) > 0 {
		return nil, nil, fmt.Sprintf("untracked files not in new_files: %s. Delete them, or list each file your fix adds in new_files", strings.Join(stray, ", ")), nil
	}
	if _, err := g.run(ctx, wt, "add", "-u"); err != nil {
		return nil, nil, "", err
	}
	if len(newFiles) > 0 {
		if _, err := g.run(ctx, wt, append([]string{"add", "--"}, newFiles...)...); err != nil {
			return nil, nil, "", err
		}
	}
	ns, err := g.run(ctx, wt, "diff", "--cached", "--numstat", "-M")
	if err != nil {
		return nil, nil, "", err
	}
	nm, err := g.run(ctx, wt, "diff", "--cached", "--name-status", "-M")
	if err != nil {
		return nil, nil, "", err
	}
	return splitLines(ns), splitLines(nm), "", nil
}

// commitAndPushReviewFix commits the staged fix in wt as jarvis-loop, points the mirror's branch
// at it and pushes it (never forced; the caller holds the mirror's lock). When the push fails, the
// mirror's branch goes back to where it was, so the next build does not find it diverged.
func (g Git) commitAndPushReviewFix(ctx context.Context, wt, mirror, branch, msg string, push func(context.Context, string, string) error) (string, error) {
	if _, err := g.run(ctx, wt, "-c", "user.name=jarvis-loop", "-c", "user.email=jarvis-loop@localhost",
		"commit", "-q", "--no-verify", "-m", msg); err != nil {
		return "", err
	}
	head, err := g.Head(ctx, wt)
	if err != nil {
		return "", err
	}
	ref := "refs/heads/" + branch
	prev := g.revParse(ctx, mirror, ref)
	if _, err := g.run(ctx, mirror, "update-ref", ref, head); err != nil {
		return "", err
	}
	restore := func() {
		if prev != "" {
			_, _ = g.run(ctx, mirror, "update-ref", ref, prev)
		} else {
			_, _ = g.run(ctx, mirror, "update-ref", "-d", ref)
		}
	}
	if err := push(ctx, mirror, branch); err != nil {
		restore()
		return "", fmt.Errorf("the runner could not push the review's fix to %s: %v", branch, err)
	}
	if remote, err := g.RemoteHead(ctx, mirror, branch); err != nil || remote != head {
		return "", fmt.Errorf("after the push, %s on the remote is %q, not the fix %s (%v)", branch, remote, head, err)
	}
	return head, nil
}

// reviewerFixFrom is the head the previous review fixed, when the item's head is that review's
// own fix (its back_to_review event), and that fix's notes; "" otherwise.
func reviewerFixFrom(events []EventInfo, head string) (from, notes string) {
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if e.Outcome != string(pipeline.BackToReview) {
			continue
		}
		if h, _ := e.Data["head_sha"].(string); h != head {
			continue
		}
		if fx, _ := e.Data[pipeline.FieldReviewerFix].(string); fx == "true" {
			from, _ = e.Data[pipeline.FieldFixedFrom].(string)
			notes, _ = e.Data["notes"].(string)
		}
		return from, notes
	}
	return "", ""
}

// reviewerFixContext tells a review whether its head is the previous review's own fix, and if so
// writes that delta to ReviewerFixFile for a check of only that.
func (r *Runner) reviewerFixContext(ctx context.Context, ru *run, info *RunInfo) {
	d, err := r.Client.Detail(ctx, ru.item.ID)
	if err != nil {
		info.ContextErrs = append(info.ContextErrs, "the item's history from loopd: "+err.Error())
		return
	}
	from, notes := reviewerFixFrom(d.Events, ru.item.HeadSHA)
	if from == "" {
		return
	}
	diff, err := r.Git.run(ctx, ru.wt, "diff", from+".."+ru.item.HeadSHA)
	if err != nil {
		info.ContextErrs = append(info.ContextErrs, "the review fix's delta: "+err.Error())
		return
	}
	ru.fixHead = true
	body := fmt.Sprintf("# The previous review's own fix\n\nIt reviewed `%s`, found the rest right, and changed only this (`git diff %s..%s`):\n\n%s\n\n```diff\n%s\n```\n",
		short7(from), short7(from), short7(ru.item.HeadSHA), strings.TrimSpace(notes), strings.TrimRight(diff, "\n"))
	if writeContext(ru, info, filepath.ToSlash(ReviewerFixFile), "the previous review's own fix: the delta to check", body) {
		info.ReviewerFix, info.ReviewerFixFrom = ReviewerFixFile, from
	}
}

// capBounce gives a bounce past the cap the question loopd requires (pipeline.BounceCap): the
// agent's, or for a bounce the runner made itself (steps of the ask not filed, a blocking second
// opinion) a scope question on the notes.
func capBounce(fields map[string]string, v Result, it Item) {
	bounces := it.BounceCount
	if bounces < pipeline.BounceCap || it.BuiltBy == pipeline.BuilderQwen {
		return
	}
	if strings.TrimSpace(v.Question) != "" {
		fields["question"], fields["decision_kind"] = clip(v.Question, MaxSummary), v.DecisionKind
		return
	}
	fields["question"], fields["decision_kind"] = fmt.Sprintf("Sent back %d times, and the check that bounced it again was the runner's (in the notes): "+
		"rebuild with those notes, or drop the item?", bounces), "scope"
}
