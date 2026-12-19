# The orchestrator's new tools (2026-12-18)

Phase 10 piece 2 ([spec](../phases/10-goals.md), section 7: "The orchestrator gets more tools").

## Decision

- **Retry on another runner:** `retry` takes `not_on: "<runner>"`. The item's next claim skips that
  runner (`items.avoid_runner`, migration 0043), and the field is cleared at its next advance.
  loopd refuses it unless that runner was seen in the last day and another runner seen in the last
  day can take the item: its resources, its repo, and the stage it returns to.
- **Park on a resource that is down:** `retry` takes `park_minutes` (15 to 240). loopd takes the
  retry at once, without the backoff's `too_soon` refusal, and the item is not claimed before the
  later of the backoff and the park. It still counts toward the third-failure escalation.
  shortcut: a timed park, not "until the resource is back". loopd has no resource health signal
  yet; the verify stage (piece 4) will need one.
- **Answer from the plan:** a turn triggered by a plan's item gets the plan's newest brief and
  blueprint in the snapshot (`triggered[].plan`, each cut at 20 kB). Answer kind `plan` must name
  its source in the text ("P3 blueprint"), and loopd refuses one that does not. Answering from
  earlier answers is the existing `history` kind. Specs in the repos are not in the orchestrator's
  context. Phase 10's goals and scenarios (piece 3) will be.
- **Split a cross-repo item:** no new action. The skill says to `add` one item per further repo
  (with `depends_on` where the order matters), then `answer` the question naming them.

## Tests

`TestCheckRetryOptions`, `TestOrchRetryNotOnAndPark` (store), the `TestCheckOrchestratorAnswer`
plan rows, `TestSnapPlan`, and scenario `101-orchestrator-parks-a-retry` (park 30 min, not_on the
runner it failed on: no claim for 30 min, and none by that runner after).
