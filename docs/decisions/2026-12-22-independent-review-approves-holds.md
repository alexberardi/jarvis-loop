# An independent review approves held merges, not the user (2026-12-22)

*Extended 2026-12-25:* review's content risks (`security_review`) now go to this independent
review too, and it became a security review with a checklist:
[2026-12-25-security-review-approves-content-holds](2026-12-25-security-review-approves-content-holds.md).

**Asked:** the user is the bottleneck: auth, signing, CI and the other hold-list PRs wait for their
approval. They asked to drop that, with "an unbiased Claude review on the PR, and only go through
when it is right".

## Decision

- With `independent_hold_review` in the runner's config, review of an item on the hold list (hold
  rules, triage's risk hold, the trust OK) is an **independent review**:
  - the reviewer is not given the builder's summary, the PR title or the PR body: it judges the
    diff against the ask;
  - its brief says no person reviews after it and its approval merges the change, and lists what to
    check (auth and permission paths, secrets, outside input, what a mistake breaks, tests);
  - it is a different agent from the builder, as every review already is (`CodeSameAgent`).
- When it approves (without `needs_review`), loopd records the approval for the reviewed head as
  `agent:<reviewer>`, exactly where the user's approval goes. The merge gate is unchanged: the
  approval is for that one commit, and any new head is reviewed again (base merges carry, as
  before).
- It goes through only when it is right: request changes bounces to build as any review does. If
  the reviewer sets `needs_review`, no approval is recorded and land holds for the user as before.
  So does a hold reason land itself finds.
- The user's approval still works on any held item.
- Off in code by default, so the sandbox's held-flow scenarios still cover the manual path; the
  live runners turn it on.

## Tests

`TestIndependentReviewApprovesHold` (approval only for independent + held + no needs_review; the
merge gate takes that head and refuses another), `TestReviewBriefIndependent`, scenario
`103-independent-review-approves-hold` (auth-path PR merges with no held stop), and scenario 17
(setting off: held for the user, unchanged).

## When the head moves after the independent approval (#208)

The approval carry (2026-10-18-approval-carry.md) is for the user's approval. An `agent:` approval
of an older head is not carried: with `independent_hold_review` on, the runner sends no carry delta
and the review of the new head is independent again; loopd drops the old agent approval quietly
(no `approval_not_carried` to the user) and the new independent approval stands. A user's approval
still needs the user at a head that is not merges of the base. Tests:
`TestIndependentReviewReapprovesMovedHead`, `TestIndependentReviewAfterHeadMoves`, scenario
`208-independent-approval-after-head-moves`.
