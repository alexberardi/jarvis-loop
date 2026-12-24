# Every run has a memory cap (2026-12-23)

**Asked (#58):** #35's QA run ran jarvis-node-setup's pytest from its own Bash; it grew to 17 GB of
the dev box's 30 GB, Claude Code reaped background shells and the user's browser crashed. The dev
box is the user's desktop: a run must never be able to do that.

## Decision

- **What is capped:** each agent session (claude, and qwen's OpenCode) and each fenced command
  (setup, prepare, cleanup, verify steps and their pytest and pipeline rounds, proofs, the overnight
  regression, the harness's fences), each with its own limit. The 17 GB came from a grandchild of
  claude, so capping only the fence would have missed it.
- **How much:** `memory_max` in runner.json: a size (`"8G"`), a percentage of RAM (`"25%"`) or
  `"off"`. Default 25% of RAM. It is read per command, so a reload applies it.
- **Linux:** `systemd-run --user --scope -p MemoryMax=<n> -p MemorySwapMax=0 -p OOMPolicy=continue`
  around the command: the kernel kills inside the scope at the limit, the biggest process first,
  and `continue` keeps the rest (claude above a killed pytest, and the wrapper shell that writes
  the scope's `oom_kill` and `memory.peak` for the runner). The runner probes `systemd-run --user`
  once.
- **No systemd user manager (macOS, CI, a sandbox):** a shell watchdog around the command samples
  its process tree's RSS every second and kills its biggest process past the limit. It is not a
  hard cap (an allocation faster than the sample overshoots); `ulimit -v` was rejected because Go
  and V8 reserve far more address space than they use. The runner does not refuse to run without
  systemd: a watchdog is far better than nothing, and the start log says which one is active.
- **A kill is a harness error, never a verdict:** the error says `out of memory: <step> peaked at
  <peak> (limit <n>)`.
  - Verify step or round: the step's `Err`, the existing verify-harness-error path (the build is
    told, and the orchestrator's verify re-run is once per head). It is not compared with the base.
  - Agent session (or a harness command under it): the run fails with that error **whatever
    result.json says** (a QA agent whose pytest was killed may still write `reopen`). A QA run's
    failure retries once and then goes to the orchestrator before the user, as any QA run failure;
    a work stage's is a transient failure (`pipeline.ClassOOM`) that loopd retries once by itself.
- Proofs, setup and the regression run are capped too, but a kill there reads as the command's own
  failure (exit 137).

## Not decided here

Why #35's pytest grew. The verify step logs every fenced step's peak (`verify process memory`, per
pytest round), so #31's verify on the dev box names the round that grows.
