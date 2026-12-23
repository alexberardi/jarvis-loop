# A step the loop can do is done by Accept; Done says what it saw (2026-12-23)

Item #40. Amends [the two-press Accept](2026-10-23-accept-step.md). Twice on 12-22 the user
pressed Accept, then 'Done — re-queue', on an escalation whose step they had not done (away from a
terminal): #31 (file the verify-fix ticket; the build came back twice asking for its id) and #38
(`loop resources 38 none`; it failed again with the emulator resource still set). Both steps
were loop commands, which the loop could have run itself on the user's yes.

## Decision

- **`step_action` on the escalation.** `POST /orchestrator/escalations` takes an optional
  structured step in place of `step` (both is `invalid_field`; it needs a recommendation):
  `{"kind": "resources", "item_id", "resources"}`, `{"kind": "link", "item_id", "after": [ids]}`
  or `{"kind": "add", "title", "ask", "repo", "priority"}`; `item_id` defaults to the escalation's.
  It is checked when the escalation is made and stored as `data.step_action`, with
  `data.step_does` (what it does, in words) for the message and the night shift.
- **One Accept runs it, as the approver, with the answer, in one transaction**
  (`store.AcceptRecommendation`): the same store paths as `loop resources`, `loop link` and
  `loop add` (`SetResources`, `Link`, `AddItem`), so the events read as the user's. An add's number
  goes into the answer: `{item}` in the recommendation becomes `#N`, or `(filed as #N)` is
  appended, so the build is not asked for it again. If the action fails (a cycle, a bad resource,
  an item in triage), the lot is refused: nothing applied, the item stays in needs_you, and the
  press says why. No pending accept, no second press.
- **The night shift never acts on one** (`step_does` counts as a step for `DecideNight`):
  running a command as the user is the user's yes, not the night shift's.
- **Done says what the loop can see** for a free-text step (`store.StepSeen`): since the
  escalation, an item filed, the item's resources or links changed. The settled message says
  "Re-queued by you. Since I asked: …" or "I could not check the step: no item filed, its
  resources and links unchanged since I asked." Done still re-queues: a free-text step is real
  hand work (runner.json, a terminal) the loop cannot check, and the user said they did it.
- **The skill** says: a fix the orchestrator may do itself (narrow resources, link) is done in the
  turn, not escalated; one that needs the user's yes is a `step_action`; a free-text `step` only for
  real hand work.

Rejected: parsing the free-text step for `loop …` commands (a parser for prose, and the
orchestrator writes the command anyway); Done refusing when nothing changed (it would block the
hand steps it cannot see); going through the on-behalf route (`for_user`) on Accept (that route
names a message of the user's, not a button press; the store call is the same path with less).

Tests: `TestAcceptStepAction` (store), `TestRecommendationAcceptStepAction` and the Done text in
`TestRecommendationAcceptStep` (slack), and the sandbox scenario
`96-orchestrator-accept-step-action.json` (the #38 case).
