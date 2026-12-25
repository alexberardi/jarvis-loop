# A diverged mirror takes the remote's head (2026-12-25)

Item #154. #101 and #102 parked in needs_you on the mini with "have diverged; reconcile them by
hand": the mini's mirror held a commit from a run that never pushed (it ran out of memory), while
devbox and mbp had since pushed newer work to the remote. Neither remote head was the PR's
recorded one, so case 3 of [the stale-mirror decision](2026-10-19-stale-mirror-trusts-recorded-head.md)
refused, and the operator reset the branches by hand.

## Decision

The remote is the record of a loop branch: only pushed work counts. `Git.AddWorktree` amends
case 3: when the branches diverged and neither earlier case applies, it keeps the mirror's head
under `refs/backup/<item>-<sha>`, resets the branch to the remote's, and `prepareBuild` logs
"reset the mirror's branch to the remote's" (old, new, backup). The item is not parked.

It still refuses one case: the mirror's head is one the user OK'd (`Recorded.Heads`: a Trust or
approval) and the remote moved past the PR's recorded head (someone else pushed over a trusted,
unpushed rebase, `scenarios/74-foreign-remote-commit-asks.json`). A reset there would silently drop
the user's OK, so the item goes to the user as before.

The backup is always kept, even if the item has moved on since: backups are small, and nothing
prunes them (as before).

Scenario: `scenarios/118-stale-mirror-takes-remote.json`.
