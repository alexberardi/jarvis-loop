# The agents' sandbox preflight (2026-12-19)

Item #3.

**Seen:** on the devbox every sandboxed Bash command of every agent failed before it started,
`true` included: `apply-seccomp: write /proc/self/setgroups (nested userns is
capability-restricted; caller must provide CAP_SYS_ADMIN): Permission denied`. Ubuntu's AppArmor
profile `bwrap-userns-restrict` (its `unpriv_bwrap` child profile denies every capability) kept
Claude Code's bubblewrap sandbox from making the nested user namespace it needs. Triage advanced
reading code only, builds asked needs_you, and each claim burned a run.

## Decision

- Before a claim that holds a stage starting an agent (all but land and regression), the runner
  probes the sandbox (`sandboxBroken`, `internal/runner/agentsandbox.go`) with the Go toolchain
  check's cache (`recheck`): once an hour, a WARN only when the problem changes, an INFO when it
  clears.
- While it is broken the runner drops those stages from the claim: land and regression still run,
  and with nothing left it claims nothing, so no item is touched and no run is burned.
- **The probe** does what Claude Code's sandbox does to start a command, without a model turn:
  `bwrap --dev-bind / / --unshare-user --unshare-pid --proc /proc -- unshare --user
  --map-root-user true`, a nested user namespace writing `/proc/self/setgroups` inside bwrap's.
  Any failure, bwrap missing included, counts as broken. A headless `claude -p` running `true` is
  exact but spends a model turn every hour: not taken. macOS's sandbox is sandbox-exec: no probe.
- Reported once in the runner's log only. A `sandbox_broken` runner state for the board or Slack
  would change loopd's API: left out.

## Tests

`TestSandboxBrokenRunnerClaimsNoAgentWork` (no claim, probes once an hour, one WARN, claims once
mended, land and regression kept), `TestProbeAgentSandbox` (real probe; skipped where bwrap has no
user namespace at all), scenario `99-agent-sandbox-broken`.

## Not checked

That the probe fails under `bwrap-userns-restrict`: the host was fixed before the build could run,
and inside an agent's own sandbox no further namespace can be made.
