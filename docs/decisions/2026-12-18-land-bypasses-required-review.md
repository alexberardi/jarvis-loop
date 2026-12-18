# Land bypasses a required GitHub review once its own gates pass (2026-12-18)

Supersedes [2026-10-24-land-waits-for-github-review.md](2026-10-24-land-waits-for-github-review.md).

**Seen:** jarvis-server's rulesets (and jarvis-node-mobile's and jarvis-node-setup's) require one
approving review, with the user as a bypass actor. The loop opens PRs as the user, and GitHub does not
let an author approve their own PR, so the review that `review_pending` waited for could never come:
every loop PR in those repos sat in land until the user merged it by hand. That is the "verify 70
tickets a night" problem phase 10 removes.

## Decision (the user, 2026-12-18: "Yes, all repos")

- Gate 6b: `reviewDecision == REVIEW_REQUIRED` no longer ends the pass in `review_pending`. Land goes
  on to gate 7 and merges with **`--admin`** (`Decision.Admin`), the bypass the user already uses by
  hand. That happens only after every earlier gate passed: review approved this exact head, CI green
  on it (gate 4: `--admin` would also skip required checks, so land checks them itself), the build's
  evidence and Verification footer, and the hold rules (a held PR still needs the user's approval
  first).
- All repos, mobile included (every mobile merge ships a TestFlight/Play build; the user accepted that).
- `CHANGES_REQUESTED` still fails to the user: a person asked for changes on GitHub.
- `--auto` is still never passed. `--admin` is passed only from gate 6b.
- The `review_pending` outcome stays in loopd for items recorded before this change. Land no longer
  sends it.

## Tests

`TestDecide` (6b rows: merge with admin; a held and approved PR merges with admin; mergeability
unknown waits), `TestGHMergeAdmin` (argv), scenario `98-land-bypasses-github-review` (fake GitHub
refuses a merge without `--admin` on a review-required base and records `admin` per merge call).
