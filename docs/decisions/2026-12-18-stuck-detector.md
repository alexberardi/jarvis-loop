# The stuck detector (2026-12-18)

Phase 10 piece 2 ([spec](../phases/10-goals.md), section 7).

**Seen:** before this, nothing noticed an item that kept being run without leaving its stage. The
idle trigger (`IdleLimits`) only covers items waiting unclaimed and unchanged, and every retry or
requeue resets it. Lease overtime covers one run, not many.

## Decision

- An item is **stuck** when it has been run in its work stage at least once (a `claimed` event
  since it entered the stage) and is still there past `pipeline.StuckAfter`: triage 30 min, build
  90 min, review 30 min, land 45 min. Those are October's p90s, with room for land's CI. The clock
  starts when the item entered the stage (the newest event into it from another stage), so
  retries and requeues inside the stage do not reset it.
- An item never claimed in its stage waits in the queue and is not stuck: the idle trigger and the
  runway cover it. Neither is one waiting on its dependencies, or flagged as needing a resource no
  runner offers.
- **Level 1** (past the limit): the orchestrator's 15-minute tick records one `stuck` event per
  stage entry (data `since`, `tried`, `last_error`) and queues a turn (trigger `stuck`). The
  orchestrator skill says how to read it.
- **Level 2** (past twice the limit): `loop brief` lists the item under STUCK, with its age in the
  stage, what was tried (runs, automatic retries, orchestrator retries, answers, expired leases)
  and the last error.
- The snapshot carries `stuck` on each stuck item, so the orchestrator and the brief read the same
  data.

## Tests

`TestStuckLevel`, `TestStuckDetector` (store: no trigger before 30 min, one at 30, none again in
the same stage entry, level 2 at 60, tried and last error), `TestStuckNeedsARun`, `TestWriteBrief`
(STUCK section with level 2 only), and scenario `100-stuck-detector` (CI pending on land: one
`stuck` event at 45 min with "2 runs", none later).
