# Trusted files get a second check, not the user (2026-12-18)

Phase 10 piece 2 ([spec](../phases/10-goals.md), section 7). Builds on
[2026-10-16-trusted-files.md](2026-10-16-trusted-files.md).

**Seen:** 62 of October's 474 stops for the user were a build touching a file the runner trusts
(jarvis-server's harness: `scripts/sandbox`, `scripts/screenshots`, `scripts/mobile-shot`,
`tools/pipeline`). Verify refused, the user OK'd the commit, and land then held the PR for the
user's approval again.

## Decision

- **Verify runs the base's harness first** (`trust_base_first` per repo in the runner's config).
  When a change touches `deny_write` files and nobody OK'd it, verify puts the base's version of
  those files in the worktree (removing ones the base lacks), runs every step on the change, puts
  the head's version back (and checks they match the head), then runs every step again with the
  change's own version. Both must pass. The first run's results are named `base harness: <step>`
  in the PR's Verification footer.
- The verdict that counts comes from the trusted version: the agent's harness cannot pass the
  change by itself. Its own run is the side-by-side check that it still works.
- **When the base's harness fails the change** (the change needs its own harness to pass), verify
  refuses it for the user as before, now naming the step that failed with the base's version. The
  user's trust OK still works the same.
- **Review is the second check.** When the reviewed PR changes trusted files, the review brief
  lists them and says to bounce a change that weakens verification: a check, test or scenario
  removed or skipped, a loosened assertion, a timeout or retry that hides a failure, a fixture that
  makes a failing case pass, output claiming a pass it did not see.
- **Land no longer holds jarvis-server's harness files** (`DefaultHoldRules` drops their
  `trusted-file` rules; the list before is in `EarlierDefaultHoldRules`, so a stored copy of it goes
  back to the live defaults). jarvis-loop's own verify gate (`internal/runner/verify.go`), CI, auth
  and the loop's merge rules stay held.
- Off by default in code, so a repo without the setting keeps the old behaviour. The live runners
  turn it on for every repo with `deny_write` paths.

## Tests

`TestUseBaseFiles` (git: the base's files in, removed when new, the head's back; refuses trusted
files that already differ), `TestReviewBriefTrustedChanged`, `TestDefaultHoldRules`,
`TestLoopVerifyGateStaysHeld`, the existing trusted-file tests and scenarios (setting off), and
scenario `102-trusted-change-base-harness` (setting on: tools/shoot changed, both runs pass, the PR
opens and goes to review; no needs_you).
