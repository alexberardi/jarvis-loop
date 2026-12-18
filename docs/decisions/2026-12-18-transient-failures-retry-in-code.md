# Transient run failures retry in code, not through the user (2026-12-18)

Phase 10 piece 2 ([spec](../phases/10-goals.md), section 7).

**Seen:** of 474 stops for the user from 2026-10-14 to 10-26, 181 were runner or environment
failures. Many were plain transients: `Could not resolve host: github.com`, GitHub's
`504 Gateway Timeout`, `could not lock config file`. Each one went to needs_you, then took an
orchestrator turn (OrchRetry, with its 2 m / 10 m backoff), and showed in the brief while it waited.

## Decision

- `pipeline.TransientClass` classifies a failed run's error by a table of patterns. Each row is
  tested with a real message: `network` (unable to access, resolve host, connection reset/refused/timed
  out, i/o timeout, early EOF, HTTP 500/502/503/504) and `git_lock` (config, index or ref lock). Only
  the runner's text before `Last output:` counts, because the agent's text may say anything.
- In `Store.Advance`, a transient `failed` does not go to needs_you: the item stays in its stage
  (`auto_retried` event with `class`, `attempt` and `not_before`) and is not claimed before 2 m, then
  10 m (`Item.Deferred` now covers every work stage, not only land). Any runner may take the retry.
- The third transient failure of one class since the item's last real advance goes to needs_you as
  before, where the orchestrator gets a run-failure turn.
- Not transient, left to the orchestrator: a rejected push, a diverged mirror, a stale worktree,
  the agent exiting without a result, the time cap, and a runner that lacks the repo. These need a
  decision or a fix, not another try.
- A retry applies even in a frozen repo, because it changes no code.

## Tests

`TestTransientClass` (real messages, including non-transient ones and agent text that mentions a
lock), `TestAutoRetry`, `TestTransientFailureRetriesInCode` (store: two retries, nothing claimed
inside the backoff, the third failure asks), and scenario `99-transient-failure-retries` (the fake
GitHub's PR read times out twice; land retries and merges, with no needs_you).
