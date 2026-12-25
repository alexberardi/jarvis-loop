# A security review settles content holds, not the user (2026-12-25)

**Asked:** since 12-22 an independent review approves held merges
([decision](2026-12-22-independent-review-approves-holds.md)), but almost every sensitive PR still
waited for the user. The review skill's step 6 ("Content the hold list cannot see") told every
reviewer to approve with `needs_review` when a change touched auth, tokens, signing, new secrets,
new hosts, `curl | sh` lines or what a merge ships, and the independent reviewer followed the same
step, so it flagged `needs_review` on exactly the changes it was meant to judge. A `needs_review`
approval records no approval, and land holds for the user.

Stuck on the user on the night of 12-24:

- #116, "approved with needs_review because it adds a new authenticated /api route";
- #102, signs in to Home Assistant and stores a camera password;
- #118, adds the contacts permission in `app.json`;
- #142, a macOS sandbox change whose darwin tests could not run in the loop.

The operator ran a separate security review by hand on each. Five came back secure; one (#70, QR
sign-in) found two real blockers, which were then fixed. That separate security review is what the
loop now does itself.

## Decision

- Review has a new approval field, **`security_review`** (with a one-line `security_why`), next to
  `needs_review`. Step 6's content risks (the list above, plus permissions added in a mobile
  manifest or an OS sandbox or fence rule) mean `security_review: true`, never `needs_review`.
- **`needs_review` is only for what no review can settle:** a product or design choice the spec
  leaves to the user, the spec saying the user decides, or proof no agent can obtain (a real account
  or payment, a physical device, voice).
- **With `independent_hold_review` on**, the runner sends `security_review` to loopd. loopd holds
  the item (`risk: hold`, hold reason `content: <security_why>`) and keeps it in review instead of
  land; the next review of that head is the existing independent review, and its approval is
  recorded for that head and merges it, exactly as for a hold-list item. No new stage.
- **With it off**, the runner turns `security_review` into `needs_review`: held for the user, as
  before.
- **The independent review is a security review.** It still gets no builder summary or PR body, and
  its brief now lists what it must go through and write up: authn/authz on every new or changed
  route (non-member, other member, other household, child or guest, node or agent tokens) and IDOR
  through path or query ids; secrets and tokens (never logged, in URLs, in non-secure storage or in
  error text; sent only to the intended endpoint); outside input (network, QR codes and deep links,
  device announcements, mail, LLM output) and injection; SSRF; permissions added and whether they
  are minimal; what a mistake would break and whether tests cover the risky paths (a revert or
  mutation check where cheap); and, for macOS- or Windows-only code it cannot run, saying so and
  reasoning from the code. It approves, or bounces with blocking findings as `file:line` and the
  attack. Non-blocking points go in its review and, when worth doing, become items filed after this
  one (`loop add --after`, the review's existing follow-up path).
- It never sets `needs_review` because a change is sensitive, only for a product or design decision
  the user owns, named as a question. Its own `security_review` is dropped: it is that review.

## What still goes to the user

- Items whose review set `needs_review` (from either review), including an independent review that
  asks a product question.
- Everything with `independent_hold_review` off.
- The trusted-file (deny_write) OK before verify runs an agent's version of the harness.
- Goal approval.
- A hold reason land itself finds on the merged head.

The hold rules (`pipeline.DefaultHoldRules`) and the control row are unchanged.

## Follow-ups from the review of #226 (#181)

- **Another agent.** loopd records the agent whose review set `security_review` on the item
  (`security_agent`). Claim never gives that item's review to that agent, and loopd refuses that
  agent's independent approval (`same_agent`), as it refuses a builder's own approval. Agent ids are
  per claim (`<runner>-<hex>`), so another claim, another agent, can always take the review: the
  refusal never strands the item, even on a single runner.
- **No earlier review in the independent run.** It gets no evidence uploaded under a review lease
  and no earlier reviews' notes; the flag reaches it only as the hold reason, `content: <security_why>`.
- **`security_why` is required** with `security_review` (the runner checks the result, loopd the
  fields): the hold reason is never a placeholder.
- **An item already held** (a hold rule, an earlier flag) is not sent back to review by a plain
  review's `security_review`: with `independent_hold_review` on, a held item's review is already the
  independent one, so a plain review of it only happens with the user's approval of an older head
  in hand, and it goes on to land, where the merge gate wants an approval of the head.
- The plain review brief says that with `independent_hold_review` off, `security_review` goes to the
  user.

## Tests

`TestSecurityReviewGoesToIndependentReview` and `TestSecurityReviewThenIndependentApprovalMerges`
(pipeline: held for content and back to review; the independent approval is recorded for that head
and the merge gate takes only it; `needs_review` goes to the user regardless, also from the
independent review), `TestRouteSecurityReview` (runner: on → loopd, off → `needs_review`, dropped on
an independent review), `TestReviewBriefIndependent` (the checklist), the review golden brief, and
scenario `119-security-review-approves-content-hold` (a PR adding an authenticated route merges
after the independent security review, with no held stop).
#181 adds `TestSecurityReviewBypassProbes` (an approval of another head after the flag is refused;
a plain approval of the flagged item goes to land and the merge gate wants an approval; the flagging
agent's independent approval is refused, another agent's is recorded; a second flag on a held item
stays held and goes to land), the `security_why` cases, the claim case, and
`TestIndependentReviewLeavesOutReviewEvidence` (runner).
