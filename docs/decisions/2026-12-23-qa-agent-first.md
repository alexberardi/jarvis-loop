# QA: an agent checks every item; the user is the last resort (2026-12-23, #41)

**Asked** (Slack DM, 2026-12-23): "I see some tickets with messages for me to verify. This should be
a last resort. An independent agent should be reviewing all of them unless it requires voice or some
other interaction the agent can't replicate."

Before this, a qa item reached the user (a) at merge or deploy when its proof had `manual` checks or
no proof and no QA runner was seen (the merge line pinged them), (b) when two QA runs ended without
a verdict, (c) when no QA run took it in 6 hours (#12), and (d) on a `needs_user` verdict.

## Decision

- **`manual` is only for what an agent cannot replicate, and says why.** A manual check's `look`
  starts with one of the `needs_user` categories and a colon: `physical_device:`, `by_ear:`,
  `real_account:`, `payment:`, `judgement:` (`pipeline.ParseProof` refuses any other, for builds
  and for the orchestrator's proofs alike). A page, a screen, a colour or a log is never `manual`:
  the QA agent checks it. The build brief, `skills/build` and `skills/orchestrator` say so.
  `judgement`, `real_account` and `payment` stay: they are things an agent cannot do (a product taste
  call, the user's own account, real money).
- **The QA agent checks the manual looks first.** The QA brief lists the proof's looks as its own
  to check (`qaBrief`); `skills/qa` says a look is not a reason by itself, and `needs_user` keeps
  only what it could not check, with why.
- **No ping before an agent tried.** The merge and deploy lines never mention the approver: "the QA
  agent checks it" when a QA runner is seen for the item, else "waiting for the QA agent … if no QA
  run takes it in 6 h, the orchestrator looks at it before you are asked". These lines carry no
  Verified and Reopen buttons either (user, 2026-12-23: "if something is picked up by automated QA,
  i shouldn't get a slack message to verify"); nor does "Proof passed" when only manual looks are
  left, or the loop repo's "Merged; the QA agent checks it once it's deployed". The buttons come
  only with a QA outcome that asks the user (`needs_user`, or a give-up after the orchestrator's
  retry); `loop verified` and the board still work by hand.
- **QA gave up → the orchestrator first.** After `MaxQAAttempts` (2) runs without a verdict the item
  waits for the orchestrator (`qa_user = orchestrator`, trigger `qa_gave_up`), not the user. Its
  thread says so, without a ping. The orchestrator may `retry` it **once** (`pipeline.OrchQARetry`:
  one more QA run, `not_on` a runner allowed, no park), narrow its `resources`, file a process
  ticket, or `escalate` saying why. The retry sets the attempts to `MaxQAAttempts`, so its run is
  numbered past it: a failure there goes to the user (`qa_user = attempts`), pinged with the error.
- **Unclaimed is a process issue.** A claimable qa item no QA run took in 6 hours goes to the
  orchestrator (trigger `qa_unclaimed`, with why: no runner offers the qa stage, or none seen lately
  offers its resources), whether or not a QA runner was ever seen (the merge line no longer pings,
  so this is the only way it surfaces). The orchestrator's skill lists it under "ready but
  unclaimed" (a process ticket) and may retry once; unclaimed again after that retry is the user's
  (`qa_user = unclaimed`), pinged with the reason.
- **Bound.** One orchestrator retry per item; a second is refused (the item no longer waits for the
  orchestrator). If the orchestrator does nothing, the stall watchdog (`unmoved`, 2 h) gives it one
  more look: a qa item waiting for the orchestrator is not "awaiting a person" for the watchdog, and
  the escalation after that look is not rate limited.
- The orchestrator's snapshot carries each item's `qa_user` and `qa_attempts`.
- **The board agrees.** A qa item the QA agent can still take is grouped "waiting for the QA agent"
  (with the looks it checks first), one waiting for the orchestrator "waiting for the
  orchestrator"; "needs you" only once `qa_user` is a category, `attempts` or `unclaimed`, with why
  (`pipeline.QAStanding`). The stall watchdog leaves the QA agent's items to their own 6 h timer.
- **Rollout.** loopd now refuses a proof with an uncategorised `manual` look (ParseProof in
  ApplyAdvance), so a runner still on an older build can have its `ready_for_pr` refused until it
  updates; update the runners with loopd.

## Not done here

- The emulator path from the agent sandbox (#38) is separate: a mobile item whose QA runs fail on it
  now reaches the orchestrator, which retries once or escalates with that cause.
- The user's `/loop qa N` still marks an item for qa; the QA agent checks it like any other.
- Proofs already stored with an uncategorised `manual` look stay as they are (ParseProof runs only
  when a proof is written); their looks reach the QA agent like any other.
