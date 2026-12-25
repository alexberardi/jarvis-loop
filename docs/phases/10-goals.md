# Phase 10: goals, proven in the product, run from a Claude window

Goal: the user sets **goals** with an orchestrator in a Claude Code window, approves each goal's
acceptance scenarios once, and gets the goal back **proven in the real product**: screenshots and
recordings of every scenario, each scenario kept as a permanent e2e test. Between those two points
nothing waits for the user except held merges and the few checks only a human can do. **Proves:** a
night of loop work ends in a few goal reports, not dozens of items to verify by hand.

Status: **decided** (2026-12-18; D1–D13 at the end). Not built. Decisions are at the end; there are no open questions
there with recommendations. Nothing is built yet.

## Why

**The loop shipped code, but the user still had to check it.** Up to 70 items a night reached the
QA lane. The design explains why:

- **Proof came after merge.** QA sat between land and done
  ([2026-10-15-qa](../decisions/2026-10-15-qa.md)), so no step drove the product before it merged.
- **The builder picked its own proof**, and could always pick `manual`
  ([2026-10-18-qa-proofs](../decisions/2026-10-18-qa-proofs.md)). The agent that built the change
  decided how it would be checked.
- **`e2e` proofs waited for a regression run that was dropped**
  ([2026-10-22](../decisions/2026-10-22-drop-overnight-regression.md)), so they never resolved.
- **`pi` proofs were never checked** by anything. They just waited.

**Slack was a guessing game.** Item threads, buttons, two-press accepts and the digest did not tell
the user what to do next. When an item was stuck, the user still had to ask Claude what was going
on. Phase 8 aimed for "never a separate chat with Claude". This phase reverses that: **the chat with
Claude is the interface.**

**What worked (2026-12-13 to 12-16, boards and always-on Jarvis, built hands-on).** These runs had
dozens of PRs and needed little of the user. The pattern was:

1. Decisions came first. A spec was written with questions Q1…Qn, decided one at a time with the
   user. The user reviewed decisions, not tickets.
2. Each PR proved itself in the product before merge. It brought up a sandbox with a real model,
   real Chromium and Playwright, and ran multi-user scenarios written as a story ("Carl turns the
   browser on… Sam runs an errand…"). It used the emulator for mobile, and captured phone and
   desktop in light and dark, plus a design audit (#841, #879, #887).
3. Each proof became a permanent test: the scenario was added to `e2e/web` or `.maestro`.
4. PRs were admin-merged once proven. The user was not the checker.

This phase turns that pattern into the loop's pipeline.

## What changes

### 1. The front door is a Claude Code window

- **`orchestrator/`** in this repo holds a `CLAUDE.md` and a skill. The user runs `claude` in that
  directory. The session reads and acts on loopd through the `loop` CLI: it can show, answer,
  approve, reopen, set priority, and wait or unwait an item.
- **`loop brief`** is a new CLI command that does the board-reading in one call. It renders
  `GET /orchestrator/snapshot`, the board the headless orchestrator's turns already see, so the
  user and the orchestrator never disagree about what is waiting. It needs no new route. It
  returns:
  1. what needs the user, in order: each item's question with the agent's recommendation and the
     exact command that accepts it;
  2. what is blocked, and on what, in plain words (dependency, runner offline, CI red on main…);
  3. each goal's progress: scenarios proven, scenarios left.

  The window starts each session with it. Questions follow the user's standing rule: one at a time,
  with context and a recommendation.
- **The user reaches the window from anywhere** through Claude Code's Remote Control: the Claude
  app on the phone, or claude.ai/code. The session runs on the dev box. There is no chat to build or
  secure.
- **Slack carries only pings.** *(Reversed 2026-12-22: the loop bot's threads, buttons and
  notifications are back, see D2.)* Item threads, buttons, the two-press accept and the digest are
  retired. The existing bot sends the user a one-line DM ("Goal *x* done: 9/9 proven", "#N needs
  you") with a link to the page it is about. All conversation happens in the window.
- **A view-only site.** loopd's `/board`, the goal reports (galleries) and the scenario lists for
  approval are pages next to it. They are reached through the prod Cloudflare tunnel, behind
  Cloudflare Access, which only the user can sign in to. Nothing on the site acts on the loop.
  Approving a scenario list happens in the window.
- **The headless orchestrator** still unblocks routine things on its own (retries, re-runs,
  standing answers). It reports to the brief instead of to Slack threads.

### 2. Goals above items

- **A goal is a feature plus acceptance scenarios.** Items already carry `feature`; a goal adds
  what "done" means: a list of scenarios in the boards style. Each one is a short story with
  actors, steps and what must be seen. Each scenario has a surface: `web`, `mobile`, `node`,
  `voice` or `manual`.
- **Who writes them.** The planning agents draft the scenarios together with the blueprint, and
  the user approves the list in the window. **After approval no agent can change the list.** Only
  the user can edit it. This is the talk's "outcome": the measurable end state is fixed before
  building starts, and the builder does not write it.
- **`manual` exists only by the user's choice at approval.** A builder or verifier can never turn a
  scenario into a manual one.

### 3. A UI-verify stage before land

**The new pipeline is triage → build → review → verify → land.**

- **Verify is its own agent.** It is neither the builder nor the reviewer, and it starts with a
  fresh context. It gets the item's scenarios and the PR, not the builder's notes.
- **It brings up the repo's harness and plays each scenario.** That means a sandbox with the dev
  model, Playwright for web, Maestro on the emulator for mobile, and node-sim for a node. It
  captures screenshots at phone and desktop in light and dark, plus a short recording for flows.
- **Every scenario is recorded as an MP4** of the whole run, start to finish, at real speed with
  on-screen captions naming each step ("Sam opens Alarms", "taps Repeat"…).
  - **Web:** Playwright's video, converted with ffmpeg.
  - **Mobile:** `adb screenrecord` on the emulator, around the Maestro flow.
  - **Voice:** the request and Jarvis's reply as the audio track, over the node's state and a
    transcript.
  - **Multi-user scenarios** show each person's screen side by side.

  The videos are attached to the item, embedded in the PR and on the item's page on the site, and
  collected in the goal report. That is how the user, or the collaborator, sees that a feature is
  done and does what was expected. **A scenario with no video has not passed.**
- **It adds each scenario as a permanent test** in the repo's suite: `e2e/web/*.spec.ts`,
  `.maestro/*.yaml`, or the voice lane below. The test goes on the PR branch, so CI runs it from
  then on, and coverage only grows.
- **The result is `verified` or `bounced`.** A bounce sends the item back to build with the failed
  step, its screenshot and the log, and counts toward the existing two-bounce limit.
- **Land gets a fourth gate:** verify passed on the exact head commit. Hold rules stay as they are.
- **The QA lane stays only for `manual` scenarios.** Proof kinds `manual` (chosen by the builder),
  `pi` and the nightly-bound `e2e` go away, because verify runs the tests itself. `usage` and
  `command` proofs stay for the loop's own repo.

### 4. The goal check

- **When every item of a goal has merged**, a goal verifier plays all of its scenarios against
  **staging** (main already deploys there), not a sandbox of one branch. This catches pieces that
  each pass alone but don't work together.
- **On a pass**, the goal is done and the user gets one goal report: a page served by loopd next to
  `/board` with one MP4 per scenario recorded on staging, plus one line in the brief and a ping.
- **On a failure**, the verifier files an item to the goal with the evidence and does not ask the
  user.

### 5. Voice scenarios

- **The node takes a spoken request from a file.** `jarvis-agent run` gets a test-only flag that
  reads mic input from a WAV file instead of the microphone. It also writes Jarvis's spoken reply
  to a file instead of the speaker. This is jarvis-server work.
- **The voice lane** generates the request with the local TTS and plays it in. It transcribes the
  reply with the local STT and checks it against the scenario. It also checks the server state the
  scenario expects, such as "the alarm exists".
- **It runs on node-sim, and on the Pi 4 lab node for `node` scenarios**, at low volume (standing
  rule: no loud sound tests).
- **Left manual:** wake-word pickup across a real room, volume, echo and how it sounds. A scenario
  needs `manual` for these.

### 6. Memory with dreaming

- **The source of truth is a private git repo, `alexberardi/jarvis-loop-memory`.** It holds one
  markdown file per repo (`jarvis-server.md`, …) and `all.md` for lessons that apply everywhere. It
  is kept apart from the product repos, so lessons never clutter their PRs. It is apart from
  jarvis-loop too, so nightly commits trigger no CI or deploys. It is private because lessons may
  name hosts and setup details, and the Jarvis repos are public.
- **In-band.** During a run an agent may note a lesson, such as "after `sandbox up` re-check the
  model, it resets live to none". The note goes into a queue in loopd, never straight into the
  repo. The queue is scratch: losing loopd's database loses at most a day of unconsolidated notes.
- **Out-of-band.** A nightly dream run (one agent, read-only on code) reads the queue against that
  day's run transcripts and git. It merges duplicates, fixes wrong lessons, deletes stale ones, and
  makes **one commit per night** whose message says why each lesson changed. A wrong lesson can
  block every run that reads it (the talk's Pokémon trap door), so only the dream run, or the user,
  changes the repo.
- **Fixing a bad lesson** means editing the file on GitHub, or `git revert` of that night's
  commit. Runners read `main` and put the relevant files in each brief, so a fix applies to the
  next run. Moving loopd to another server moves nothing here.

### 7. Unsticking: plumbing in code, judgment in the orchestrator

**Evidence** (loopd's database as of 2026-10-26: 600 items over 12 days). Items stopped for the user
**474 times**, and only about **70 (15%)** of those were a real question or product decision:

| Why it stopped | Count |
|---|---|
| Runner or environment failure (could not prepare, git lock, push, `gh` exit codes, sandbox) | 181 |
| Land: CI red, or the branch behind or unmergeable | 107 |
| The change touches a trusted file (verify scripts, scenario fixtures) | 62 |
| The agent exited without a result | 22 |
| Runner verify failed, or the harness or emulator was unavailable | 29 |
| A real question or product decision | ~70 |

On top of that, there were 398 held merges and 220 QA waits (median 21 h each). The orchestrator
moved 148 items out of needs_you; the user moved about 310 by button or command.

**What changes:**

- **Transient failures never reach the user.** Runner and environment errors are classified in code
  (a table of known stderr patterns, each with a test) and retried with backoff on the same or
  another runner. Only the third failure of the same class goes to the orchestrator, never straight
  to the user. A `gh` warning on stderr with exit 0 is not a failure: the GraphQL "Projects
  (classic)" deprecation made `gh pr edit` look failed. *2026-12-24 (#112): a failure of the
  runner, its toolchain or its config (setup, a runner.json step failing at once, the cap, a stale
  review head) waits on one infra item per cause for the operator, never the user
  ([decision](../decisions/2026-12-24-infra-failures-to-operator.md)).*
- **Land handles CI itself.** It updates a branch that is behind, then re-runs a failed job once.
  A job that also fails on main's head is not this PR's fault: land merges, and the red job goes to
  the existing broken-main P1. Only a failure this PR causes bounces back to build, with the log.
- **Trusted files get a second check, not the user.** A change to a verify script or fixture is
  re-checked by the review agent, with the old and new versions run side by side in the fence.
  Only CI, auth, and the loop's own merge rules stay with the user.
- **The orchestrator gets more tools.** It can move an item to another runner, rebuild with notes,
  split a cross-repo item into one item per repo (triage today asks the user, as #431 did), and
  park an item on a missing resource until it is back. It can also answer a build agent from the
  plan, the spec and earlier answers, citing which one it used.
- **A stuck detector.** Any item with no progress past its stage's normal time (from the table
  above: build p90 under 1 h, review 0.3 h, land 0.2 h) gets an orchestrator turn. One stuck past
  twice that time is in the brief with its age, the last error, and what has been tried.
- **The user gets only decisions.** Everything that reaches the brief is a choice with a
  recommendation. "It failed, what now?" is the orchestrator's to work out.

## What does not change

- Leases, worktrees, the guard, the sandbox and the verify fence all stay.
- loopd still holds no GitHub credentials, and runners push and merge.
- Hold rules and who may approve stay as they are.
- Priority order and the active-agents dial stay as they are.

## Pieces, in order

Each piece is usable on its own.

0. **Done 2026-12-18:** loopd recreated on fly (`iad`, fresh database, nightly backup with a
   restore tested), and the memory repo created. Still to do: point the dev box and Mac mini
   runners at it.
1. **`loop brief` + the orchestrator window** (`orchestrator/CLAUDE.md`; built 2026-12-18). Usable
   at once with today's pipeline. *2026-12-22: Slack is back on next to the window (D2 amended,
   [decision](../decisions/2026-12-22-slack-back-next-to-the-window.md)).*
2. **Unsticking (section 7).** *2026-12-18: land merges with `--admin` past a GitHub review the loop
   cannot give ([decision](../decisions/2026-12-18-land-bypasses-required-review.md)); transient
   failures retry in code ([decision](../decisions/2026-12-18-transient-failures-retry-in-code.md)).
   The stuck detector, with stuck items in `loop brief` ([decision](../decisions/2026-12-18-stuck-detector.md)).
   The orchestrator's new tools: retry `not_on` a runner, park, answers from the plan, splits
   ([decision](../decisions/2026-12-18-orchestrator-tools.md)).
   Trusted files' second check: verify runs the base's harness first, and review checks the change
   ([decision](../decisions/2026-12-18-trusted-files-second-check.md)).
   Most of land's CI handling (update a behind branch, re-run failed jobs once, a red main freezes
   the repo) and the `gh` Projects warning (#274) were already built in October.* Transient-failure retries and the land CI rules come first, because
   they remove about 290 of the 474 stops; then the orchestrator's new tools and the stuck detector.
3. **Goals and scenarios.** Store, API, CLI, planning agents that draft scenarios, and approval in
   the window.
   *2026-12-23: built: goals per feature with ordered scenarios, drafted in plan turns, approved
   with `loop goal <feature> --approve [--manual N]`, locked against agents after approval, in the
   brief, the snapshot, the board, item pages, build/review briefs and #loop
   ([decision](../decisions/2026-12-23-goals-and-scenarios.md)).*
4. **The verify stage, its videos, and the fourth land gate.** Its brief, a skill per surface (web,
   mobile, node), the MP4 per scenario, and the scenario-to-test requirement. *2026-12-23: the
   post-merge half is built first: a QA run (stage `qa`) of every merged qa item by its own agent,
   with an MP4 of the check on the item, verified / reopen / needs_user (five categories), on the
   dev-box sandbox or staging ([decision](../decisions/2026-12-23-automated-qa.md)). Pre-merge
   verify reuses its skill, recording and evidence path.*
5. **Proof cleanup.** Remove builder-chosen `manual`, `pi` and nightly `e2e`; the QA lane serves
   only `manual` scenarios. *2026-12-23: with automated QA the user's QA lane already narrows to the
   QA agent's `needs_user` items and runs that gave up; the proofs still run beside it.*
6. **The site:** Cloudflare Access sign-in, the goal-report pages, and the collaborator's Requests
   and Progress pages. *2026-12-22: the code is built: loopd verifies the Access sign-in
   (`--access-team/--access-aud/--access-people`, then `--access-required`), and the Requests and
   Progress pages, `loop requests` / `loop request` and the brief's REQUESTS section exist
   ([decision](../decisions/2026-12-22-site-access-and-requests.md)). Pending: the Cloudflare setup
   ([runbook](../runbooks/loopd-on-fly.md#10-cloudflare-access-the-site)); the goal-report pages and
   a done request's screenshots and recordings come with piece 4.*
7. **The goal check on staging.**
8. **Voice:** the agent's file mic and speaker (jarvis-server), then the voice lane.
9. **Memory and dreaming** (the queue, the nightly dream run, lessons in briefs).

## Decisions (2026-12-18)

- **D1. Build on jarvis-loop, not a new system.** The pipeline, gates and fences are sound. What
  failed was verification and the interface.
- **D2. The front door is a Claude Code window, and Slack threads are retired.** The user left the
  Slack-versus-window call to the agent. The window wins because questions, "why is this stuck"
  and "what do I do" are conversation, which buttons don't handle well. *Amended 2026-12-22 by the
  user: the window stays the place to talk, and the loop's Slack bot is back for its threads,
  buttons and notifications. The @orchestrator Slack app stayed off
  ([decision](../decisions/2026-12-22-slack-back-next-to-the-window.md)) until later that day, when
  the user turned it back on for two-way DMs and mentions
  ([decision](../decisions/2026-12-22-orchestrator-slack-on.md)).*
- **D6. The chat runs in the Claude app, and the site doesn't act on the loop (Q2).** (D8 later gave the site one
  write: filing a request, which only lands in the user's inbox.) The user proposed a public
  site with an orchestrator chat in it. A public chat that controls agents able to push and merge
  would need login, streaming and a turn queue to a runner, and would be the most exposed thing the
  user runs. Remote Control already gives the user a chat from anywhere. So: chat through Remote
  Control, a site behind the tunnel and Access for viewing, and Slack for pings, which the user is
  fine with. A chat on the site can come later if the app proves awkward.
- **D3. Agents do heavy UI verification before merge, independent of the builder.** The goal is
  that most items never need the user's eyes.
- **D4. Voice is tested as far as files allow.** Only the acoustic and physical parts are manual.
- **D5. The user's checkpoints are the goal's two ends (Q1).** The user approves the scenarios at
  the start and glances at the goal report at the end. Merges on held paths (auth, signing, prod,
  CI, the loop's own rules) still wait for the user's approval. Nothing else waits for the user.

- **D7. loopd runs on fly again, with a fresh database (Q3).** The Dockerfile, `fly.toml`, the
  runbook and the backup script already exist. A public service that someone else signs in to stays
  off the prod box, which holds household data. The October snapshots are two months stale, so the
  database starts clean, and the nightly `scripts/loopd-backup` timer runs from the start. The Mac
  mini comes back as a runner (`docs/runbooks/mac-runner.md`).
- **D8. A non-technical collaborator files requests and follows progress.** He has no runner, no
  Claude subscription and no GitHub account. This parks phase 9's runner and builder parts until
  there is a technical collaborator. People sign in through Cloudflare Access with an emailed
  one-time code; an invite is his email on the allow-list. loopd gets a hostname on the user's
  Cloudflare domain that points at fly. Browser routes require Cloudflare's signed header, which
  loopd verifies, so the bare `fly.dev` address gets a person nowhere. Runners keep using bearer
  tokens on the API. The site gains two pages for him:
  - **Requests**, a plain "What would you like Jarvis to do?" box. A request lands in the user's
    inbox, shown in the brief, and never in the build queue. Only the user, in the orchestrator
    chat, turns it into a goal. So nothing he types can cause code to be written or merged without
    the user.
  - **Progress**, his requests in plain words (heard, being planned, being built, done), with the
    goal report's screenshots and recordings once done. It shows no item numbers, PRs or stages.

  The board and every approval stay the user's alone.

- **D9. Done is shown, not claimed.** Each ticket carries an MP4 of every scenario run end to end,
  and the goal report carries them recorded on staging. The user asked for this on 2026-12-18.

- **D10. The background orchestrator stays and gets stronger (Q4).** It keeps working while the
  window is closed and reports to the brief. The user saw items stall even with it, and the data
  bears that out (section 7): transient failures move into code, and the orchestrator gets the
  tools to take the rest.

- **D11. Lessons live in git, not in loopd's database (Q5).** The user pointed out that a database
  row has no history, no diff and no revert, and doesn't survive a lost server or a corrupt
  database. Lessons steer every run, so they get what code gets. The repo is
  `alexberardi/jarvis-loop-memory` (private, created 2026-12-18), loopd holds only the day's queue,
  and the dream run makes one commit per night.

- **D12. Videos live on loopd's disk for 20 days (Q7).** They go in loopd's evidence store on
  the fly volume, deleted 20 days after they are recorded. Iteration is fast, so old proof loses
  value quickly. A goal report re-records every scenario on staging, so its videos are always fresh
  even when an item's are gone. The nightly backup already pulls `evidence/`, so a lost volume
  loses at most a day of videos. PRs and item pages link to the videos rather than embedding them,
  and nothing goes into git.

- **D13. Verify runs on Opus, the same model as build (Q6).** Verify's judgment is what makes the
  videos trustworthy.
