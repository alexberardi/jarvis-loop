# Verify: a failure that main also has is not the item's (2026-12-22)

Item #24. jarvis-server's main failed the macOS race suite (`internal/agent/desktop`
TestOpenSoundNearIsOnlySuggested hung 10 minutes; `internal/modules/cc/camera`
TestOneCameraFeedsHLSAndWebRTCViewers). Every item verified on a Mac runner then failed verify,
bounced twice and landed in needs_you as the user's problem (#12, #20). The orchestrator tried to
file the camera failure and was refused at its daily add cap.

Why the existing pieces did not catch it: base reruns existed only for `pipeline:` steps
([2026-10-21-pipeline-verify-flakes.md](2026-10-21-pipeline-verify-flakes.md)); the race suite is a
plain step. `trust_base_first` runs the base's trusted files on the change, which is a different
question. Red main and the freeze
([2026-10-18-main-red-freeze.md](2026-10-18-main-red-freeze.md)) come only from GitHub CI after a
merge, never from a runner's own verify, and know nothing about a single runner.

## Decision

- **A failed plain step runs again on the change's merge base**, on the same runner
  (`internal/runner/basecheck.go`): a fresh detached checkout, the repo's `prepare`, then the
  **whole step** (steps are opaque shell lines, so there is no per-test rerun). Not for `pipeline:`
  steps (they compare with the base themselves), steps in another repo's checkout (already at its
  base), masked-path failures, environment failures (exit 3 and the like), or a step cut short by
  the run's time cap (not a fair comparison). The base run gets the step's full timeout, so it
  runs only when that much is left before the run's deadline (max_run_minutes - 1m); otherwise
  the step stays failed (a cached base result is still used).
- **What failed** is read from the log: `--- FAIL` tests, `FAIL\t<pkg>` packages, and the tests
  listed under go test's `panic: test timed out`; the step's name when nothing is named (a plain
  exit 1, or the step's own timeout). If the base failed too, and failed **every** name the change
  failed, the failure is main's (when the change named nothing but the step, only for the same
  kind of failure: both timed out, or the same exit code; a lint exit 1 is not main's timeout): the step counts as passed with the status
  `passed (fails on main too: TestX, pkg; exit 1, 4m 10s)`, which is the PR footer's line. The
  base's log is evidence (`verify-<n>-<step>-base.log`). A change that fails anything more, or a
  base that passes, fails verify as before.
- **Cached per runner** by (repo, base commit, step name, hash of the step's command) under
  `<work_root>/verify-base/`: the 10-minute hang costs one base run per main commit, not one per
  item. The cache is never pruned (a few hundred bytes per entry).
- **One P1 finding** per repo, runner and failing names. The runner sends `fails_on_main`,
  `fails_on_main_steps`, `fails_on_main_sha` and `fails_on_main_log` with pr_opened; loopd
  (`store.runnerRed`, in the same transaction) files `main red on runner <name> in <repo>: <tests>`
  (source finding, P1), or, when an open one has that title, adds a `red_main_seen` event to it.
  The pr_opened event records `red_main_item` and `red_main_reused`. Unlike CI's main-red P1 it
  **freezes nothing**: one runner's red (a Mac-only failure) must not block other runners or
  items. Its title does not match `pipeline.IsMainRed`, so the freeze rules leave it alone.
- **needs_you** follows: no verify_failed is sent, so there is no bounce.
- **The orchestrator's daily add cap** never refuses a red-main finding (P1, with a title `pipeline.IsRedMainFinding`
  matches: `main red in `, `main red after #` or `main red on runner `), and such an add is
  no night action. The runner's own findings do not go through the orchestrator at all.

## Not done

- A test that is flaky on main (fails there only sometimes) is judged by one base run, cached for
  that commit. A base run that happened to pass makes the change's failure count against it, as
  before this change; one that happened to fail lets that test through for that commit only.
