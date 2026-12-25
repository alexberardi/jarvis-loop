# Review finishes small things; no third generic bounce (2026-12-24)

**Asked:** "this is not a software factory at all. it's far too manual. far too much friction."
Measured: reviews bounced 26 items 45 times back to build; #112 bounced 7 times, each a fresh
build agent re-reading everything. Many bounces were small (a missing test for one branch, a stale
PR title, a doc line), and each cost a build run, another review and another CI run.

## Decision

1. **Review fixes small things itself (`fixed`).** A review that would approve but for small,
   mechanical points edits its worktree and returns `fixed` (summary: the commit subject). The
   agent still never commits (the guard keeps review read-only). The runner:
   - checks the edit: at most `MaxFixLines` (50) changed lines, no binary file, no path on the
     hold list (loopd's rules) and no file the runner trusts. A bigger or held edit is refused
     back to the agent (its one retry), which then bounces;
   - commits it on the reviewed head as `jarvis-loop`, pushes it to the PR's loop branch (never
     forced), posts the review as "fixed by the review", and reports `back_to_review` with the
     new head, `reviewer_fix: true` and `fixed_from` (the reviewed head). It is not a bounce.
   - loopd checks `fixed_from` is the head under review and makes the fixer the new head's
     builder (`BuilderAgent`), so `CodeSameAgent` stops it approving its own fix.
   - The next review is another agent. Its brief says the head is the previous review's own fix,
     and `.loop/context/reviewer-fix.md` has that delta (`git diff fixed_from..head`) and its
     notes: it approves if the delta does what the notes say and nothing else, or bounces. It may
     not return `fixed` (no fix of a fix).
   - **Never on a held item.** A held item merges only on a review of its whole head (the
     independent review or the user), so its review never fixes it: the runner refuses `fixed`
     when the item is on the hold list or the review is independent (back to the agent, which
     bounces as before), and loopd refuses a `reviewer_fix` on a held item. An independent review
     never gets the delta-only brief.
   - `fixed` carries `ask_steps`, `needs_qa` and `new_files`. A step not done and not filed turns
     it into a bounce before anything is pushed, as for an approval; `needs_qa` carries to the
     item; `needs_review` refuses the fix (the agent approves with it instead). The runner stages
     only changes to tracked files plus the files `new_files` names, and refuses the fix when any
     other untracked file is there. A refused push puts the mirror's branch back.
   "Small" is defined for the agent in `skills/review/SKILL.md`: a missing test for code already
   right, wording, a one-line fix not in doubt; no new behaviour.
2. **Bounce cap.** Once an item was sent back `BounceCap` (2) times, a review's bounce must carry
   `question` (one specific question, with a recommendation) and `decision_kind` (`design`,
   `scope`, `product`); loopd refuses a generic one, and the runner refuses it back to the agent
   first. The item goes to needs-you with "Review asks (<kind>): <question>" instead of the notes.
   Bounces the runner makes itself (ask steps not filed, a blocking Gemini opinion) get a runner
   question of kind `scope`. The night shift does not auto-rebuild such a question. Qwen builds'
   bounces are qwen's (never counted), so neither loopd nor the runner caps them.
3. **Red CI goes straight to the failing test.** Land already attached `ci-failure.log` with the
   failing tests. A build after that now also gets, in its brief, the log's "Failing tests:" line
   and the first failure's first 20 lines (`CIFirstFailure`, each clipped to 300 characters, in a
   fence longer than any in the log), so it starts there.

## Not done

- The runner does not run the repo's verify steps on a review's fix; the reviewer runs the tests
  it touched, the delta review checks it, and CI runs on the new head before land.
- A stale PR title or body is not fixed by review (it holds no GitHub credentials and the runner
  does not take a new title from review); the skill says it is not worth a bounce.
- Land's own `back_to_build` reason (Slack, `loop show`) is unchanged: the failing tests are in
  the attached log and the build's brief, not in the land event (land's files are on the hold list).

## Tests

`TestBounceCap`, `TestReviewerFix`, `TestReviewerFixRefusedOnHeld` (pipeline), `TestCheckReviewCap`,
`TestCheckReviewerFix` (renames, type changes), `TestStageReviewFix` (stray files, moved head),
`TestCommitAndPushReviewFix` (refused push restores the mirror), `TestReviewerFixFrom`,
`TestCapBounce`, `TestCIFirstFailure`, `TestCIFirstFailureClipsLines`, `TestBriefCIFirstFence`,
`TestReviewBriefCapAndFix`, `TestValidateReview` (runner), the night-shift row "bounce cap
question"; scenarios `115-review-fixes-and-approves` (fix, push, delta check, land, one build run),
`116-third-bounce-asks` (needs-you with the question) and `117-held-review-never-fixes`.
