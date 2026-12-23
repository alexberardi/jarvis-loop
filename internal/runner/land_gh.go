package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
)

// LandView reads the PR for the gates (gh pr view): state, head, base, mergeability, body and the
// status rollup of its head commit, in one consistent answer.
func (g GH) LandView(ctx context.Context, slug string, pr int) (LandPR, error) {
	out, err := g.run(ctx, "pr", "view", strconv.Itoa(pr), "--repo", slug, "--json", landViewFields)
	if err != nil {
		return LandPR{}, err
	}
	return ParseLandView([]byte(out))
}

// Merge squash-merges the PR, only at head (--match-head-commit: GitHub refuses if the head moved
// since the gates read it), and deletes the branch. It never passes --auto (which would merge
// later, unchecked); --admin only when admin, for a base that requires a review the loop cannot
// give, after land's own gates passed. With --repo, gh deletes only the remote branch, never a
// local one.
func (g GH) Merge(ctx context.Context, slug string, pr int, head string, admin bool) error {
	if pr <= 0 {
		return fmt.Errorf("no PR to merge")
	}
	if !shaRe.MatchString(head) || len(head) != 40 {
		return fmt.Errorf("merge needs the full head commit the gates checked, not %q", head)
	}
	args := []string{"pr", "merge", strconv.Itoa(pr), "--repo", slug, "--squash", "--delete-branch", "--match-head-commit", head}
	if admin {
		args = append(args, "--admin")
	}
	_, err := g.run(ctx, args...)
	return err
}

// CommitRuns lists the Actions runs on a commit (gh run list --commit).
func (g GH) CommitRuns(ctx context.Context, slug, sha string) ([]WorkflowRun, error) {
	if !shaRe.MatchString(sha) {
		return nil, fmt.Errorf("not a commit sha: %q", sha)
	}
	out, err := g.run(ctx, "run", "list", "--repo", slug, "--commit", sha, "--limit", "50", "--json", "databaseId,name,workflowName,status,conclusion,url")
	if err != nil {
		return nil, err
	}
	return ParseRuns([]byte(out))
}

// FailedLog is the log of a run's failed jobs (gh run view --log-failed): one line per log line,
// "job<TAB>step<TAB>timestamp text".
func (g GH) FailedLog(ctx context.Context, slug string, runID int64) (string, error) {
	if runID <= 0 {
		return "", fmt.Errorf("not a run id: %d", runID)
	}
	return g.run(ctx, "run", "view", strconv.FormatInt(runID, 10), "--repo", slug, "--log-failed")
}

// RerunFailed re-runs a run's failed jobs (gh run rerun --failed): main's CI gets one re-run
// before a red main freezes the repo, to rule out a flake.
func (g GH) RerunFailed(ctx context.Context, slug string, runID int64) error {
	if runID <= 0 {
		return fmt.Errorf("not a run id: %d", runID)
	}
	_, err := g.run(ctx, "run", "rerun", strconv.FormatInt(runID, 10), "--repo", slug, "--failed")
	return err
}

// LastDeploy is the newest loop-deploy run on main (gh run list --workflow), with its first
// failed step (gh run view --json jobs) when it failed.
func (g GH) LastDeploy(ctx context.Context, slug string) (DeployRun, error) {
	out, err := g.run(ctx, "run", "list", "--repo", slug, "--workflow", DeployWorkflow+".yml", "--branch", "main", "--limit", "1",
		"--json", "databaseId,headSha,conclusion")
	if err != nil {
		return DeployRun{}, err
	}
	var runs []struct {
		ID         int64  `json:"databaseId"`
		SHA        string `json:"headSha"`
		Conclusion string `json:"conclusion"`
	}
	if err := json.Unmarshal([]byte(out), &runs); err != nil || len(runs) == 0 {
		return DeployRun{}, err
	}
	run := DeployRun{ID: runs[0].ID, SHA: runs[0].SHA, Conclusion: runs[0].Conclusion}
	if run.Conclusion != "failure" {
		return run, nil
	}
	out, err = g.run(ctx, "run", "view", strconv.FormatInt(run.ID, 10), "--repo", slug, "--json", "jobs")
	if err != nil {
		return run, nil // the step is a nicety: the failure is still told
	}
	run.Step = FailedStep([]byte(out))
	return run, nil
}

// FailedStep is the first failed step of `gh run view --json jobs`, as "job: step".
func FailedStep(jobsJSON []byte) string {
	var v struct {
		Jobs []struct {
			Name  string `json:"name"`
			Steps []struct {
				Name       string `json:"name"`
				Conclusion string `json:"conclusion"`
			} `json:"steps"`
		} `json:"jobs"`
	}
	if json.Unmarshal(jobsJSON, &v) != nil {
		return ""
	}
	for _, j := range v.Jobs {
		for _, s := range j.Steps {
			if s.Conclusion == "failure" {
				return j.Name + ": " + s.Name
			}
		}
	}
	return ""
}
