package runner

import (
	"context"
	"slices"
)

// The agents' sandbox check (#3, docs/decisions/2026-12-19-agent-sandbox-preflight.md): Claude
// Code runs every Bash command of an agent in its own sandbox (bubblewrap on Linux). A host that
// keeps bwrap from making the nested user namespace that sandbox needs (Ubuntu's AppArmor profile
// bwrap-userns-restrict) fails every command, `true` included, so no agent run can reach a
// result. While that is so the runner claims no stage that starts an agent, instead of burning
// runs, and says so once in its log.

// sandboxBroken returns why an agent's sandboxed Bash cannot run here ("" when it can), checking
// it at most every GoToolchainEvery (SandboxProbe, default probeAgentSandbox).
func (r *Runner) sandboxBroken(ctx context.Context) string {
	probe := r.SandboxProbe
	if probe == nil {
		probe = r.probeAgentSandbox
	}
	return r.recheck(ctx, &r.sbh, probe,
		"agent sandbox broken: claiming no triage, build, review, plan or orchestrate work until it runs", "agent sandbox works again")
}

// runsAgent tells whether a stage's claim starts an agent: all but land and regression, which
// run scripts.
func runsAgent(stage string) bool { return stage != StageLand && stage != StageRegression }

// sandboxStages is stages without those that start an agent while the agents' sandbox is broken.
// The sandbox is probed only when stages has one.
func (r *Runner) sandboxStages(ctx context.Context, stages []string) []string {
	if !slices.ContainsFunc(stages, runsAgent) || r.sandboxBroken(ctx) == "" {
		return stages
	}
	return slices.DeleteFunc(slices.Clone(stages), runsAgent)
}
