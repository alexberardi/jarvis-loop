# loopd queues a regression run for waiting e2e proofs (2026-12-25)

**Asked (#160):** three jarvis-node-mobile items (#92, #94, #96) sat in qa for hours with e2e
proofs (Maestro flows) "waiting for the next regression run". Nothing queued one: only the
approver (Slack, board, API) or the overnight run, which is off by default and needs gpu and
voice too. The report-back path (`store.regressionProofs`) and the suite (`scripts/e2e mobile`
runs every flow) were already there; only the trigger was missing.

## Decision

- **Every claim poll** (whoever polls, next to the overnight schedule) may queue a run, via
  `auto`, actor `loopd` (`store.autoRegression`), when:
  - no run is queued or running;
  - some qa item (not waiting for its deploy) has an e2e check still waiting and merged after the
    last run was claimed. An item an earlier run already had the chance to decide (its test
    matched nothing, or the run errored) does not queue another; a manual run still can;
  - the newest such merge is `pipeline.AutoRegressionSettle` (20 min) old, so a burst of merges
    shares one run;
  - a runner seen can take it (`pipeline.RegressionTaker`), as for the nightly run (#505): a run
    nobody can take is not queued.
- **Suite** (`pipeline.AutoSuite`): `mobile` when every waiting test is a Maestro flow
  (`.maestro/` path or `mobile: title`), `web` when none is, else `all`.

## Left open

- No runner taking regression runs means no run, silently: the proof line still says "waits for
  the next regression run". A runner takes them when its config names the `regression` stage and
  has the suite's resources (`emulator` for mobile).
- The QA agent plays the same Maestro flows, but its result still does not decide an e2e check
  (that would trust an agent-reported pass for a proof).
