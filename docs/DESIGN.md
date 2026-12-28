# Jarvis Loop — agent pipeline design

2026-10-14 · Living version, with the two drawings: [Jarvis Loop — agent pipeline design](https://claude.ai/code/artifact/6763c138-bca4-4056-adc0-48a53771919c) (comment there; this file follows it).

Jarvis Loop turns the hand-run agent work of 2026-10-13/14 (jarvis-server PRs #127–#135, jarvis-node-mobile #103) into a pipeline: work enters, is reproduced, built, reviewed by a second agent and landed under the merge rule, with the user in the loop only for questions and held merges, through Slack. A small server, `loopd`, holds the state on the prod box; runners on the machines with the GPU, emulator or Mac do the work.

## At a glance

*(Drawing in the living doc: you ↔ Slack ↔ loopd on the prod server (pipeline state, stage rules, evidence store); runners on the dev box and later the Mac claim work from loopd and push to GitHub.)*

`loopd` never touches GitHub: runners push and merge with their own credentials, so the server holding the state cannot change code.

## The pipeline

*(Drawing in the living doc: intake → triage → ready → build → review → land → done, with the two human gates on the side: needs-you, fed by triage questions and by review after 2 bounces; held, fed by land for hold-list PRs. Since 2026-10-15 an opt-in third one after land: qa, for merged items only the user can check.)*

Work moves one stage at a time and cannot skip one; only the two gates wait on the user, both through Slack.

| Stage | Owner | Leaves when | Limit |
| --- | --- | --- | --- |
| Intake | the user, harness findings, nightly runs | it has an ask, a source and a priority; it then moves on by itself, no approval needed | none |
| Triage | an agent | reproduced on `main` with evidence, checked against open and recently merged work, sized, risk and resources set; or closed as not reproducible, with the evidence | 1 at a time |
| Ready | the queue | a runner with the right resources claims it, highest priority first, then oldest | per resource (Runners) |
| Build | a worker agent in its own worktree | a test-first fix, harness before/after attached, `scripts/check` green, PR open | the active-agents number |
| Review | a different agent from the builder | it re-ran the evidence and reviewed the code: approve, fix small mechanical points itself (`fixed`: the runner commits and pushes the edit, and another review checks only that delta before land), or bounce to build with notes (after 2 bounces → needs-you; past that, a bounce must ask the user one question with a `decision_kind`, [decision](decisions/2026-12-24-review-finishes.md)). With the runner's `gemini` block, an approval also gets a Gemini second opinion, each finding judged by Claude: advisory, or with `blocking` an agreed high finding bounces it, once per head ([decision](decisions/2026-10-18-gemini-second-opinion.md)) | 2 at a time |
| Land | a script | merged with `main` green, or held; red CI goes back to build as a counted bounce, and a rebuild that leaves the red head unchanged goes to needs-you ([decision](decisions/2026-10-15-ci-red-unchanged-head.md)) | 1 at a time |
| Waiting | loopd | *since 2026-10-22:* parked by the user (`loop wait`, `/loop wait`, a "wait on #…" reply), the orchestrator or a build or review agent until the items and PRs it names are merged; loopd moves it back to build, review or land by itself, and a dropped one (or a PR closed unmerged) sends it to needs-you ([decision](decisions/2026-10-22-waiting-stage.md)) | none |
| Needs-you | the user, in the item's thread | answered; it returns to the stage that asked | none |
| Held | the user, button or reply | approved (merge, then done), kept holding, or sent back to build: by the user's reply that is not an approval (a note for the builder), or on its own when the held PR turns conflicting ([decision](decisions/2026-10-16-held-back-to-build.md)); *since 2026-10-18* a conflict git can merge (clean, or docs only) goes to review instead ([decision](decisions/2026-10-18-approval-carry.md)) | none |
| QA | the user, after merge (opt-in) | **Verified** → done, or **Reopen** with words → done, and a new P2 item with those words. Only items marked needs_qa (by triage, review, `/loop qa <id>` before land, or the repo's `qa: true`) come here instead of done; nothing claims it ([decision](decisions/2026-10-15-qa.md)). For the loop's own repo (`qa_after_deploy: true`) the check is asked for once a loop build containing the merge is running — since 2026-10-23 both halves, loopd's own build (`GET /version`) and the runner's, which are deployed separately ([decision](decisions/2026-10-16-qa-after-deploy.md), [decision](decisions/2026-10-23-loopd-on-fly.md)). Since 2026-10-18 an item in qa carries a **proof** (usage, command, pi, e2e and manual checks; the build states it, the proof sweep writes one for an item without): the loop verifies it when every automatic check passes and reopens it when a command fails twice or a regression run fails one of its E2E tests (an app item's e2e checks name the specs and flows jarvis-server's `e2e/coverage.json` maps to the pages and screens it changed), and only manual checks wait for the user ([decision](decisions/2026-10-18-qa-proofs.md)); since 2026-12-23 an independent QA agent checks every qa item first, manual looks included (`manual` only for what an agent cannot replicate, its look starting with why), a QA that gave up or went unclaimed goes to the orchestrator before the user, and no qa line pings the user before an agent tried ([decision](decisions/2026-12-23-qa-agent-first.md)); a command check runs after the repo's setup, and one whose setup or environment failed is recorded as an error that never reopens ([decision](decisions/2026-10-19-proof-setup.md)), with the setup's `.venv` on its PATH and its environment (writable dirs, no `/tmp`, no credentials) spelled out in the orchestrator's skill ([decision](decisions/2026-10-22-proof-env.md)). A done item has a **verification status** separate from its stage (unproven, proving, verified, failed, needs-you, waiting): the done sweep has the orchestrator write a proof for each unproven one, ten at a time, lowest risk first; a failure files a P1 item and the item stays done, back to unproven (and asked for a new proof) if triage closes that item not reproducible, other than as a duplicate ([decision](decisions/2026-10-21-reopen-not-reproducible.md)); the 09:00 standup reports the counts, the failures and the user's short list ([decision](decisions/2026-10-18-done-proofs.md)) | none |

## Priority

Every item has a priority, and the ready queue is worked strictly by it: all P1s before any P2, oldest first within a tier. It is required, so an item never waits without one.

| Tier | Say in Slack | Meaning |
| --- | --- | --- |
| P1 | "highest", "urgent" | drop everything: a broken `main`, a regression in the house |
| P2 | "high" | next up |
| P3 | "medium", or nothing said | the default |
| P4 | "low" | when nothing more important waits |
| P5 | "lowest", "someday" | only on an otherwise idle queue |

Set in words when adding ("this is a high priority feature") or with the dropdown on the item's first message in `#loop`, which also changes it later. Work the loop files itself (a finding, a nightly failure) starts at P3, a red `main` at P1, an accepted scout suggestion at P4.

## Planning, before the loop

New features start in `#plan`, not in the loop: two planning stages turn an idea into loop-sized items that each carry a blueprint, so build agents implement a plan instead of guessing one (decided 2026-10-14).

| Stage | Who | Produces | Leaves when |
| --- | --- | --- | --- |
| **P1 Product** | a product-persona agent, in conversation with the user in the feature's `#plan` thread | a **feature brief**: who it is for, the problem, what they would actually want, success criteria, out of scope | the user approves the brief (button or reply, as for held merges) |
| **P2 Engineering** | an engineering-persona agent that reads the brief and the real code | a **feasibility note and blueprint**: approach, affected modules, interfaces, test plan, a harness verification plan (which scenarios and shots prove it), risks, and a split into loop-sized pieces | the user approves the blueprint; not feasible or much bigger than expected → back to P1 in the thread |
| **Hand-off** | `loopd` | one loop item per piece, at the feature's priority, each with its section of the blueprint and **dependencies** (piece 2 waits until piece 1 is merged) | the items are in intake |

**Where briefs and blueprints live:** as pages (like the living design doc) while they are written, so the user can read and comment from a phone; a final copy is committed to the target repo (`docs/plans/<feature>.md`) when the first item starts, so agents read it in their worktree. Every item, thread and PR links back to its plan.

**Features (2026-10-18):** an item may carry a **feature** tag, the name that groups the small items one feature is built from: set at filing (`loop add --feature`), from the plan's title for a plan's pieces, and changed with `loop feature <id> <name|none>`. It shows in `loop show` and on the board card. The claim order by feature, triage splitting anything above size M, and the board grouped by feature follow in later pieces ([decision](decisions/2026-10-18-feature-tags.md)).

**What the loop gains:** item dependencies; a plan link on items; and conversational stages, where the runner starts a short agent per message in a `#plan` thread with the thread as context, instead of one agent per stage. Triage checks that the blueprint still matches the code; review and the harness gate check the work against the blueprint's own verification plan.

## loopd

One Go binary with SQLite and a small embedded web page, in this repo. It owns the pipeline's state and enforces its rules: stage order, limits, the review-by-another-agent rule and the bounce limit. Agents and the user only ask it to move things.

**Data model**

| Table | Holds |
| --- | --- |
| items | one unit of work: title, ask, source (user, finding, nightly, scout), repo, stage, area, size, risk (`hold` or not), resources it needs, priority, bounce count, PR, branch |
| events | every change to an item, append-only: stage moves, questions and answers, approvals (who, words, commit), CI results. The item's history and its Slack thread are both built from it |
| evidence | files attached to an item: screenshots, scenario logs, `llm.jsonl` slices, diffs. Stored on the server's disk, served behind a LAN link |
| runners | each machine that does work: name, capabilities (`gpu`, `voice`, `emulator`, `macos`), the repos it has checked out, last heartbeat |
| leases | which runner and agent hold which item at which stage, with an expiry kept alive by heartbeats. An expired lease returns the item to its queue |
| control | the active-agents number (0–6), stop, the per-run time cap, the usage budgets |

**API** (JSON over HTTP, a bearer token per runner and one for the user; a `board` token reads the web board only and is refused by every API route; an `orchestrator` token reads and acts only through `/orchestrator/…` within its limits, [decision](decisions/2026-10-16-orchestrator-token.md))

| Call | Does |
| --- | --- |
| `POST /items` | add an item (from Slack, the CLI, a finding) |
| `GET /items`, `GET /items/{id}` | the board and one item with its history |
| `PATCH /items/{id}` | change priority or title |
| `POST /claim` | a runner asks for work matching its capabilities and its repos (an item's resources ⊆ the capabilities and its repo among the runner's, [decision](decisions/2026-10-22-claim-by-runner-repos.md)); returns an item, its stage brief and a lease, or nothing |
| `POST /leases/{id}/heartbeat` | keep a lease alive, with an optional `activity` (what the agent is doing, for the board's "Working now"; [decision](decisions/2026-10-16-working-now.md)); the answer says whether to stop |
| `POST /items/{id}/advance` | finish a stage with its result and evidence; the server checks the exit criteria and picks the next stage |
| `POST /items/{id}/evidence` | upload a file |
| `POST /items/{id}/ask`, `/answer` | put an item in needs-you with a question; record the answer |
| `POST /items/{id}/approve`, `/hold`, `/rebuild` | the decision on a held merge; `/rebuild` (the user, or a runner for a held PR that turned conflicting) sends it back to build with notes; `/held-merge` (a runner) records its merge of main into a held PR, which goes to review; *since 2026-10-17* the user's also takes a needs-you item whose question came after triage ([decision](decisions/2026-10-17-needs-you-rebuild.md)) |
| `POST /items/{id}/drop` | the user closes an item they won't land, from any open stage; the runner then closes its PR |
| `POST /items/{id}/edit`, `/link`, `/unlink`, `/resources` | *since 2026-10-18*, the user's corrections to a filed item, each an event with what it replaced: the title and ask before build starts, the items it waits for, the resources after triage ([decision](decisions/2026-10-18-item-corrections.md)) |
| `POST /items/{id}/qa`, `/verified`, `/reopen` | the QA lane: mark an item for the user's check before it lands; the check passed (qa → done) or failed (qa → done, and a new P2 item with the words) |
| `GET`, `PUT /control` | the active-agents number, stop and resume, the usage budgets |
| `GET /healthz` | **the one route with no token**: `ok` and nothing else, for fly.io's health check ([decision](decisions/2026-10-23-loopd-on-fly.md)) |
| `GET /version` | the build loopd itself is running, which the runner reads to tell which qa items are deployed ([decision](decisions/2026-10-23-loopd-on-fly.md)) |
| `GET /usage` | claude's 5h window and week against their budgets, the pace, the forecast, the last days, the costliest items |
| `GET /board`, `/board/items/{id}`, `/board/items/{id}/evidence/{n}` | the swim-lane web board (HTML, read-only), on the same port as everything else since loopd moved to fly.io ([decision](decisions/2026-10-15-board.md), [decision](decisions/2026-10-23-loopd-on-fly.md)) |

The `loop` CLI wraps the same API: `loop add` (`--json` or `-q` for scripts), `loop status`, `loop show`, `loop answer`, `loop edit`, `loop link`/`unlink`, `loop resources`, `loop feature`, `loop rebuild`, `loop agents <n>`; its flags go anywhere on the line.

## Runners

A runner is a small daemon on a machine that can do the work. It polls `loopd` continuously, claims what matches its capabilities, and starts one headless `claude -p` per claimed item, in a fresh worktree, with that stage's brief. The dev box runs the first runner (`gpu`, `voice`, `emulator`); the Mac can join later (`macos`, `ios-sim`).

**Limits**, set in `loopd` so they can change without a redeploy:

| Resource | Limit | Why |
| --- | --- | --- |
| agents in total | the active-agents number (0–6, default 4); land runs no agent and takes no slot | the user's throttle (Usage control) |
| land | 3 at a time, in each runner's `land_slots` lanes (default 3) | land mostly waits on CI; one at a time drained the queue one CI run at a time ([2026-10-18](decisions/2026-10-18-land-never-waits.md)) |
| `gpu` (the shared live model) | 2 per runner, 2 in total (`gpu_total`) | the installed engine has one slot; the house comes first |
| `voice` (CPU whisper) | 1 per runner | about 2.4 s of CPU per utterance at 8 threads |
| `emulator` | none (a lock per harness command) | each machine has one; a run holds it only while a harness command or a verify step uses it, so several emulator items run on one runner ([decision](decisions/2026-12-24-emulator-lock-per-command.md), #145) |
| `qwen` (qwen builds, across runners) | 1 | prod's background label, which the household's background jobs share; a build with no builder set that finds it busy builds with claude, or, if size M, waits under a claude pace ([2026-10-19](decisions/2026-10-19-qwen-routing.md)) |

A resource's limit is each runner's own capacity (2026-12-24, [decision](decisions/2026-12-24-runner-self-care.md)): two runners with an emulator each run an emulator item at once. `<resource>_total` (`emulator_total`), when set, caps a resource across all runners; `gpu_total` defaults to 2, since the live model is the house's one, not each machine's (#132).

A runner that takes only some resources (a Mac's `only_resources: [macos]`) gets the last free agent slot held for it while it has polled lately and one of its items can run now; otherwise the last slot goes to whoever asks ([2026-10-18](decisions/2026-10-18-slot-hold.md)).

An item's resources gate its agent stages (triage, build, review) only: land (CI, merge, hold) needs none of them, so any runner that takes land lands it, past the resource limits ([2026-10-18](decisions/2026-10-18-land-needs-no-resources.md)).

**The brief every agent gets** (one skill per stage in this repo, sharing a preamble) carries the rules 2026-10-13/14 taught:

- Work only in your own worktree and sandbox name; never touch the user's checkouts, the user's emulator (`emulator-5554`) or processes you did not start.
- Fetch the sherpa libs for every OS before `scripts/check` in a fresh jarvis-server worktree; put Go's temp dir under `~/.cache` when `/tmp` is short.
- Evidence over claims: before/after from the harness, attached to the item; say what was *not* verified.
- Never `gh pr merge --auto` (no required checks in jarvis-server, so it merges at once); landing is the land stage's job, not the builder's.

**As built (phase 6b, 2026-10-15): every active repo.** The runner's config lists each repo with a
`group` (server, loop, mobile, docs, installer, package), `aliases`, `setup` commands (dependencies
installed by the runner before the agent) and `verify` steps. An item with no repo is **routed
first**: a triage run with no checkouts reads `repos.md` (group, aliases, description, recent PR
titles) and returns `routed`; the next triage run has that one repo checked out. After a build, the
runner itself runs the repo's **verify steps** outside the agent's sandbox but inside a bubblewrap
fence (credentials masked, no tokens, no pushing; fail closed), one at a time per machine, from its
own config only: the logs and files they write are the item's evidence and are
listed apart in the PR's Verification footer; a failure sends the build back (counted like a
bounce) with nothing pushed. With a repo harness, verify uses its own sandbox name
(`loop-<item>-verify`), purges the agent's and its own with the harness `down` before each step,
and retries a step once after a purge when it fails on its environment (exit 3: the harness did not
come up; `docs/decisions/2026-10-20-verify-sandbox.md`). jarvis-server's pipeline scenarios (a small real model, flaky) are a `pipeline` step the runner judges itself: it fails only on a scenario that passes every run on the base and none on the change, twice over (3 runs a side, then 5 more for each suspect), and names the suspects that did not confirm as flaky (`docs/decisions/2026-10-21-pipeline-verify-flakes.md`). A step gets the change's paths in a file (`$LOOP_CHANGED`); the mobile app's Maestro steps play only the flows of the changed screens plus a smoke flow (`loop-runner maestro-filter`), and the regression run plays them all (`docs/decisions/2026-12-25-verify-runs-changed-flows.md`). A change to a file the runner trusts (`deny_write`) is not verified
until the approver OKs that exact commit (Trust button or `loop trust`); verify then runs it (the OK holds for that commit until verify reaches a verdict on it: the PR, or a real regression;
a later head whose trusted files' diff against the merge base is byte-identical carries the OK)
and land holds the PR. Details: `docs/decisions/2026-10-15-all-repos.md`,
`docs/decisions/2026-10-16-trusted-files.md`, `docs/decisions/2026-10-19-trust-carries-an-unchanged-diff.md`. GitHub text reaches an agent only from **trusted authors** (the repo's owner and the runner's `trusted_authors`): other people's PR comments are counted, never quoted, and a PR a stranger opened has its title and body left out (`docs/decisions/2026-10-19-trusted-comment-authors.md`). While a build or review agent works,
a repo with a `harness` lets it use the harness through the runner too: `loop-harness up | run | down`
asks the runner, through a spool in the agent's own worktree (checked by the run's token and its guard), to run the command in the
same fence, next to a keeper fence that holds the running sandbox until the agent ends. A harness
whose scripts are in another repo (`harness.repo`: jarvis-server's `scripts/e2e` for a
jarvis-node-mobile agent) runs its commands in a fresh checkout of that repo, with the agent's
worktree writable beside it (`$LOOP_WORKTREE`). That, and the runner's verify steps, are the only
ways to the emulator: no agent sandbox has `/dev/kvm` or the Android tooling, so an item whose
`resources` include `emulator` is told which of them its run has, and a build with neither fails
before the agent starts. Details: `docs/decisions/2026-10-16-harness-broker.md`,
`docs/decisions/2026-10-23-emulator-claims.md`.

**Config and updates without lost work (2026-10-18):** SIGHUP (`loop-runner reload`) reloads the
runner's config for the next claim while live runs keep theirs; a bad file is refused. A binary
update drains first (`loop-runner drain`): no new claims, the board shows the runner draining, and it
exits (status 75) once its runs end for its service to restart it, logging every 30 s what it
still waits on. loopd reloads `--repos-file` on SIGHUP.
Details: `docs/decisions/2026-10-18-runner-reload-drain.md`.

**Cleanup** is the runner's, not the agent's: when a lease ends for any reason it removes that item's worktree, takes down its sandbox and stops its emulator. It never touches anything it did not start, so a stray process from another session is reported, not killed.

## Slack

Slack is the user's whole interface: add work, answer questions and approve merges there, and only get pinged for those. The bot is `jarvis-loop` in jarvisautomationdev, on Socket Mode, so `loopd` needs no public URL. Posting, mentions and thread replies were tested end to end on 2026-10-14; buttons and `/loop` arrive with `loopd`.

| The user does | In Slack |
| --- | --- |
| add work | `/loop add <what>`, or mention `@jarvis-loop` anywhere; name the repo with `[mobile] …`, `nest: …` or `… in docs` (aliases, phase 6b), or leave it to triage |
| follow an item | its one thread in `#loop`: every stage change, the PR, CI, the merge |
| answer a question | reply in the item's thread; the bot @mentions the user when it asks. The orchestrator's escalations come with **Accept** (its recommendation as the answer); one whose recommendation needs the user's hand first (its `step`) holds on Accept, in needs-you, until **Done — re-queue** confirms the step and says what the loop saw of it ([decision](decisions/2026-10-23-accept-step.md)); a step that is a loop command (`step_action`: resources, link, add) is done by Accept itself, as the user, with the answer ([decision](decisions/2026-12-23-accept-step-action.md)) |
| decide a held merge | **Approve merge** / **Keep holding** buttons, or a plain reply (Landing) |
| drop an item | **Drop** on a held or needs-you message, or `/loop drop <id> [why]` (`loop drop <id>` on the CLI); its PR is closed, the branch stays |
| check a merged change yourself | `/loop qa <id>` before it lands (or a repo's `qa: true`); then **Verified** / **Reopen** on the item's qa message (the QA agent checks it first), or `/loop verified <id>`, `/loop reopen <id> <what is wrong>` |
| set priority | words when adding, or the dropdown on the item's first message |
| see the board | `/loop status`; `/loop show <id>` for one item; on the LAN, the web board at `/board` (a "Working now" card per running agent, refreshed every 5 s; columns per stage, read-only, refreshes every 30 s) |
| turn spending up or down | the pinned **Active agents** message, `/loop agents <n>`, `/loop stop` |
| let it keep going overnight | `loop night auto` (or `on`), `@orchestrator night` / `morning`: the night shift acts on the orchestrator's low-risk recommendations after 15 minutes and lists each in the standup with its undo ([decision](decisions/2026-10-20-night-shift.md)) |
| catch up | a standup at 09:00 in `#loop-digest` (the orchestrator's: what the night shift did, merged, in flight, waiting and on what, needs you, what it did, its spend); a digest every 4 hours with the counts, main's CI and estimated spend |

**What never goes to Slack** (a third party): full logs, model-call transcripts, sandbox credentials, tokens, and host names from `HOSTS.local.md`. The bot posts summaries, PR links and small evidence (a cropped screenshot, one failing scenario line); everything else is a link to `loopd` that works only on the LAN, or through the tunnel later.

## Usage control

Claude Code gives a runner no reading of plan usage (`/usage` is interactive only; `claude -p` reports tokens and a cost estimate, not limits; checked against the docs 2026-10-14), so the loop does not guess the plan's numbers: it learns from what it sees (its own runs, and the limits they hit and their resets). The user sets the throttle and the budgets.

**Active agents:** one number, 0 to 6, is the most agents the loop may run at once; 0 is paused. Turning it down lets running agents finish their current stage; no new claims start above the new number.

| Where | Control |
| --- | --- |
| Slack | a pinned **Active agents** message in `#loop-digest` with a 0–6 dropdown and − / + buttons (Slack has no slider), and `/loop agents <n>` |
| loopd's page (LAN) | a slider |

**Stop:** running agents stop at their next heartbeat (within a minute), their work is saved as a WIP branch, and each item returns to its queue; a Claude build resumes its session on the next claim on the same runner ([decision](decisions/2026-10-18-build-resume.md)). **Resume** clears it.

**Usage awareness** (2026-10-18, [decision](decisions/2026-10-18-usage-awareness.md)): every run's usage goes into a ledger (model, tokens, cache, cost; qwen's tokens and requests), per item, stage and day. A usage or rate limit a run hits is recorded with its window (5h or week), the reset the CLI reported, and the window's burn at that moment, which is the learned limit. The user sets budgets per window (`loop budget claude --per-5h 2M --per-week 80%`: weighted tokens, or a percent of what got us limited last time, the default 100%). **Pacing happens at claim, never in a run:** from 85% of a budget (or the CLI's `allowed_warning`), claude runs at once drop by one, and by one more each further step to the budget; claude takes only P1 and size S items, triage and P1 plan turns. At any pace (since 2026-10-19, [decision](decisions/2026-10-19-qwen-routing.md)) a build with no builder set goes to qwen for that run when the runner has it and the qwen limit has room: P3–P5 of size S or M, and P2 of size S that triage calls docs or tests only (`change_kind`); `loop builder <id> qwen|claude|auto` (or triage's `builder`, or a plan's piece) sets it either way, and one review bounce of a qwen PR or two failed qwen builds turn the item to claude. Every PR still gets a claude review. At a budget or a limit, claude claims pause until the reset (qwen builds and landing go on) with a note in `#loop-digest`, and resume on their own at the reset. A run that hits a limit goes back to its queue, not to the user. The active-agents number stays the user's throughout. The board's Usage panel and `loop usage` show the windows, the forecast ("at this rate the 5h window runs out at 03:10"), the days, the costliest items, and qwen's week (its builds, an estimate of the Claude spend they replaced, its first-review approvals). The loop only sees its own usage, not interactive sessions. Pacing slows claims, never starves them (2026-10-20, [decision](decisions/2026-10-20-pacing-never-starves.md)): with nothing P1, size S or triage ready, a slow pace still takes the first item, at most max(1, agents/3) claude runs at once; `loop budget claude --warnings ignore` stops the CLI's `allowed_warning` from pacing; `loop pace normal --until <time|reset>` lifts pacing until a time or the next limit hit (a hit still pauses and ends the lift).

**A run that ends with no result** (exit 0, no `.loop/result.json`, as one waiting on a background command does) resumes its session once in the same claim, with a short note; the briefs say to run every check in the foreground ([decision](decisions/2026-10-18-no-result-resume.md)).

**Advisory:** every digest also shows the window's builds per builder and the last `/loop usage 42%` the user posted from `/usage`.

**Prompt caching** (user, 2026-10-14: a previous agent setup burned usage far faster than terminal use). Every agent run for a stage starts from a byte-identical system prompt, tool set and settings; the item's brief is the first user message, never the system prompt; no MCP servers in agent runs; nothing dynamic at the start. Conversational stages (the `#plan` threads) resume one Claude session per thread instead of replaying the thread. Every run records cache-read and cache-write tokens; the digest shows the loop's cache hit rate and flags runs below 50%.

**Per run:** 45 minutes at most (`max_run_minutes`); then the item goes to needs-you with what it had so far. A build whose item needs the emulator or a Mac gets twice that (`pipeline.MaxRunFor`, #150): the APK build, the emulator boot and the Maestro loops eat most of a plain cap. A QA run on such an item gets twice the cap too (#177): its walk of every screen on the emulator or simulator does as well. The runner's kill, its verify deadline and loopd's sweep all go by the same number, so the runner stops and saves its work first. A runner-local session resume (`MaxBuildResumes`) stays runner-local: the session lives on the machine, so a retry on another runner starts over.

**Scout, when there is room:** if the queue is empty and the number allows another agent, a scout agent looks for work (open STATUS items, harness findings, flaky tests, gaps in scenario coverage) and posts up to three suggestions in `#loop` with **Accept** buttons. Accepted ones enter at P4; nothing starts that the user did not accept.

## Landing

A PR merges when it passes three gates, in every repo (the user's rule, 2026-10-14). Landing is a script that checks them.

| Gate | Passes when | Proof in the PR |
| --- | --- | --- |
| **Agent review** | a different agent from the builder approves, having judged that the tests cover the change *meaningfully* (the new behaviour and its failure cases), not just that tests exist | the review, posted as a PR review |
| **Harness verification** | the item's harness runs pass: the scenarios it touches, before and after screenshots for UI, the desktop or mobile shots where relevant | screenshots and scenario results in the PR description, plus the full logs on `loopd` |
| **CI** | every check on the PR's current head has passed (never `gh pr merge --auto`) | the checks |

The script then:

1. If `main` moved and the PR no longer merges, merges `main` in, pushes, and waits for all three gates again. A conflict outside `docs/` sends the item back to build.
2. Squash-merges, and watches `main`'s CI on the merge commit. Red files a P1 item linked to this one and @mentions the user. Red (still red after one re-run of the failed jobs) also freezes the repo until `main` is green: nothing else in it moves stages, runs already going finish and their results wait, and the P1 goes first ([decision](decisions/2026-10-18-main-red-freeze.md)).

**As built (phase 6, 2026-10-15):** the script is the runner's `land` stage, plain code with no agent: it holds the GitHub login, loopd still holds none. Every pass re-derives the gates from GitHub and git (the PR, review approval for its current head, the changed paths, CI, the harness evidence, the hold list, mergeability); it merges only with `--match-head-commit` (never `--auto` or `--admin`), checks the hold rules itself before merging, resolves conflicts only under `docs/` (git's union merge) and sends any new head back to review. Hold rules are per repo: jarvis-loop's own list holds changes to who may approve or merge, API auth, token handling, the hold rules, the guard and the landing gates, so the loop never lands such a change to itself without the user. *Since 2026-10-18 (#204)* it names those files rather than whole packages: a reviewed, green loop PR to the rest of `internal/pipeline`, `internal/api`, `internal/store` or `cmd/loopd` lands on its own ([decision](decisions/2026-10-18-narrow-loop-holds.md)). *Since 2026-10-19 (#278)* CI that is still pending (not failed) after a run's `land_ci_wait` puts the item back in the land queue for 10 minutes instead of asking the user; the user is asked only when no check ever reported, or after `land_ci_give_up` (3 h) of pending CI on one head ([decision](decisions/2026-10-19-ci-pending-requeue.md)). *Since 2026-10-20 (#353)* a PR that says "part N of M" (N<M) goes back to build until the remaining parts are filed as items after it, and review lists the ask's steps: one not done and not filed is a bounce ([decision](decisions/2026-10-20-partial-prs.md)). *Since 2026-10-24 (#588)* a PR whose base requires an approving GitHub review it lacks (`reviewDecision` REVIEW_REQUIRED) is not merged into GitHub's refusal: the item waits in land, rechecked every 10 minutes with no give-up, and its thread gets the PR link once for the user to approve on GitHub ([decision](decisions/2026-10-24-land-waits-for-github-review.md)). *Since 2026-12-18* that wait is gone: the loop opens PRs as the user, who cannot approve their own, so once every other gate passed land merges with `--admin` ([decision](decisions/2026-12-18-land-bypasses-required-review.md)). Details: `docs/decisions/2026-10-15-land.md`.

*Since 2026-10-20 (#349)* the runner, outside the agent's sandbox, merges the base into a build's branch before the agent starts when the branch is behind and the base changed a sandbox-protected path (`.claude/`, read-only for the agent): conflicts there take the base's side, any other conflict is left in progress for the agent to resolve, and the brief and the PR footer say so ([decision](decisions/2026-10-20-runner-merges-protected-paths.md)).

**Hold list (it stays):** jarvis-server's `CLAUDE.md` also holds PRs that change auth or access, update signing or the helper, or prod, that weaken a test or CI check, or that are marked "needs review". They still need the three gates, and then the user's approval, by button or in plain words in the item's thread ("yea, removing that old test is fine"):

- Only the user's member ID (`U0C9AFPAMD4`), in that item's own thread, counts.
- The bot decides whether the reply approves; anything unclear is a question, answered in the thread while the item stays held. *Since 2026-10-16:* a reply that is neither an approval nor a question, a "wait" or a "no" ("rebuild", "rebase and fix X") is a note for the builder: the item goes back to build with it, on the same PR. *Since 2026-10-17:* a needs-you reply that opens with rebuild, rebase or fix does the same instead of answering, and needs-you and held messages have a Rebuild… button with a note form ([decision](decisions/2026-10-17-needs-you-rebuild.md)).
- It posts what it understood ("Approved by you: '…', merging #142") with a **Cancel** button, and merges after 2 minutes.
- An approval is for the PR's head commit when given; new commits after it expire it, and the bot asks again. *Since 2026-10-18 (#217):* when the only change is merges of main (each git's own merge outside its conflict hunks, no conflict in a file on the hold list) and review approves the new head, the approval carries to it (`approval_carried`, the delta attached as `approval-delta.md`); while held, a PR that turns conflicting gets main merged in by the runner when git can (clean, or docs only) and goes back to review ([decision](decisions/2026-10-18-approval-carry.md)).
- The item's history records who, the words, and the commit.
- *Since 2026-12-22,* with the runner's `independent_hold_review` on, a held item's review is an **independent review** (no builder summary or PR body) whose approval is recorded for that head in the user's place, so it merges without them ([decision](decisions/2026-12-22-independent-review-approves-holds.md)). *Since 2026-12-25* that review is a **security review** with a written checklist (authn/authz and IDOR, secrets, outside input, SSRF, permissions, tests on the risky paths, code it cannot run), and review has three approval outcomes: plain; `security_review` for content risks a path rule cannot see (auth, tokens, secrets, new hosts, permissions, what a merge ships), which holds the item as "content: …" and sends it to that independent review instead of the user; and `needs_review` only for what no review can settle (a product or design choice the user owns, or proof no agent can obtain), which still waits for the user. With `independent_hold_review` off, `security_review` holds for the user as `needs_review` does ([decision](decisions/2026-12-25-security-review-approves-content-holds.md)).

**Screenshots in public PRs:** jarvis-server is public, so PR screenshots come only from sandboxes with the seeded demo data, never from the real install.

**Repos:** the same rule for jarvis-server and jarvis-node-mobile. A mobile merge also builds and submits to TestFlight and the Play internal track, so the rule goes into that repo's `CLAUDE.md` before the loop works there. *As built (phase 6b):* the same gates for every active repo (both mobile apps, the docs, the installer, the 31 command and device packages, and since 2026-10-23 jarvis-node-setup and jarvis-command-sdk: [decision](decisions/2026-10-23-node-setup-hold-rules.md), and since 2026-12-27 jarvis-relay, the Fly sign-in relay: its fly.toml, Dockerfile, CI, `app/auth.py` and `app/config.py` and deleted tests are held, the rest of `app/` lands on review and CI, and deploying it stays the user's; and since 2026-12-27 jarvis-pantry, the package store: its deploy config, CI, auth and admin key, secrets, migrations and the submission security gate are held, and deploying it and Pantry submissions stay the user's); loopd's built-in hold rules cover each one's release and deploy config, native code, auth and pairing, secrets and install scripts, CI and deleted tests (a rule's repo may end in `*`: `alexberardi/jarvis-cmd-*`), and the review agent holds what a path cannot show (`security_review`, settled by the independent security review; `needs_review` for the user's own decisions). Every rule names a repo, so a repo no rule names has no hold rules at all; a new repo is configured with its rules in the same PR. Mobile still ships every merge to the testers (the user, 2026-10-15); package tags and Pantry submissions stay human.

## Security

- **Network:** `loopd` listens on the LAN only. A Cloudflare Tunnel can come later for remote access, with Cloudflare Access (the user's login) in front of it, so the evidence links never become public URLs. **Changed 2026-10-23 (#550):** `loopd` runs on fly.io instead, behind fly's TLS on one port, and the tunnel is not being built. So the status page and the evidence links are reachable from the internet, guarded by basic auth over TLS (and bearer tokens for the API) and nothing in front of them; every token now travels over TLS, where the LAN's remote-runner listener sent it in clear. The one unauthenticated route is `GET /healthz`, which says `ok` and nothing else ([decision](decisions/2026-10-23-loopd-on-fly.md)).
- **On the prod box:** its own system user, data directory and port, a systemd unit, nothing shared with jarvisd. It reads nothing of jarvisd's and writes nothing outside its own directory. Nightly copy of the SQLite file and the evidence folder. **Since 2026-10-23 (#550)** the box runs only the runner; the nightly copy is a pull of `GET /backup` (a `VACUUM INTO` snapshot plus the evidence and regression files) by a timer there, so the fly machine holds no credential that can write anywhere else, and a volume snapshot is not relied on as a database backup.
- **Tokens:** the Slack bot and app tokens, one bearer token per runner and one for the user, all in `loopd`'s env file (0600). Runners keep their own GitHub credentials; `loopd` never holds a GitHub token, so a compromised server cannot push or merge.
- **Who can approve:** only Slack member `U0C9AFPAMD4`. A press or reply from anyone else is refused and recorded.
- **What agents may do** is unchanged: the permission settings of the machine they run on, plus the merge rule. `loopd` adds limits; it grants nothing.

## Rollout

Each phase is usable on its own and proves one thing before the next builds on it.

1. **Repo and design.** This repo with this doc; jarvis-server's `CLAUDE.md` and harness docs point to it. *Proves:* the agreement.
2. **loopd core on the dev box.** Items, events, the stage rules, priority, the active-agents number, the API and the `loop` CLI, with stages moved by hand. *Proves:* the state machine and limits, with no agents involved.
3. **Slack.** Item threads, `/loop`, questions and answers, the buttons and reply approvals, the digest, the active-agents control. *Proves:* the pipeline runs from a phone.
4. **Runner and the build stage.** One runner on the dev box claims items and runs the build brief; landing still by hand. *Proves:* an unattended agent produces a PR with evidence.
   Then **4b, the loop's own harness** (`scripts/loop-sandbox`: real loopd, runner and bot code against a fake Slack, a fake claude and a fake GitHub, with scenario files and Slack transcripts), so the loop's own PRs meet the three gates. Then **the planning stages** in `#plan`: product and engineering personas, briefs and blueprints as pages, item dependencies. *Proves:* an idea becomes loop-ready items without hand-written specs.
5. **Triage and review.** The two agent stages around build; bounce and needs-you. *Proves:* bad fixes and stale reports get caught before the user sees them.
6. **Land.** The landing script, held merges through Slack. *Proves:* end to end without a human in the middle.
7. **Move to the prod box.** `loopd` runs there as its own service; the dev box becomes just a runner. *Proves:* the split, and survives the dev box rebooting.
8. **Nightly regressions, at 01:00 America/New_York (`regression_at`).** The scenarios, admin, desktop and mobile shots on `main`, with failures filed as items. *Proves:* the loop finds work on its own. The manual trigger comes first: `@jarvis-loop regression [web|mobile|all]` or the board's button runs jarvis-server's `scripts/e2e` on a runner and reports it in `#loop`, a failure filed with one press ([decision](decisions/2026-10-18-regression-trigger.md)). The overnight run (since 2026-10-19): `@jarvis-loop regression tonight`, the board's toggle, or every night with the control's `regression_nightly`, runs `scripts/e2e all`, the voice lane and the pipeline scenarios (the real model in those two), each failure once more (a pass then is flaky, listed apart); it starts at `regression_at` (default 01:00, not 19:00) or once the queue has been quiet for 10 minutes, whichever is later, holds every claim but land's while it runs, and its report comes to `#loop` at 08:30 ([decision](decisions/2026-10-19-overnight-regression.md)). Work claude's pace holds back leaves the queue quiet, and a run still not started at 07:00 gets a note in `#loop` saying why ([decision](decisions/2026-10-20-overnight-while-paced.md)), every night it misses ([decision](decisions/2026-10-21-overnight-missed-nights.md)). **Dropped 2026-10-22** (#416, #505): per-PR verify runs the pipeline scenarios, so the overnight run is opt-in only (`regression_nightly` off by default), the nightly scheduler schedules nothing while no runner seen can take the run, and a run no runner can take expires at 07:00 with no note ([decision](decisions/2026-10-22-drop-overnight-regression.md)). Since 2026-12-28 the `staging-journey` suite (jarvis-server's `scripts/e2e journey`, a fresh install's first hour against real Google) is queued by loopd after merges touching setup, add-ons, sign-ins or settings; a covered qa item's ping to the user waits for a green run after its merge, a red run is filed as one item, and the user is asked once for `loop google-consent` ([decision](decisions/2026-12-28-staging-journey-suite.md)).
   Then **6b, every active repo** (2026-10-15): routing triage, the runner's verify step, setup commands, repo aliases in Slack and the hold rules for the mobile apps, docs, installer and packages, and (2026-10-23) for jarvis-node-setup and jarvis-command-sdk, which were configured without any. *Proves:* an item about any of them goes from a Slack message to a merged PR with the same gates.
9. **Multi-user.** First piece (2026-10-23, #550): `loopd` moves off the prod box to **fly.io** — one machine, one volume at `/data`, one TLS port, secrets as `fly secrets` the entrypoint writes at 0600, a nightly backup pulled to the dev box, and the data moved with the queue stopped. It replaces the Cloudflare Tunnel for `loopd`; the runners stay where the GPU, the emulator and the Macs are, so `loopd` and the runners are no longer deployed together and a `qa_after_deploy` item needs both builds to contain its merge ([decision](decisions/2026-10-23-loopd-on-fly.md), [runbook](runbooks/loopd-on-fly.md)). *Proves:* the loop survives the dev box being off, and is reachable from a phone without the LAN.
10. **Later:** the Mac runners' remaining setup.
11. **Goals, proven in the product, run from a Claude window** (decided 2026-12-18,
    [phase 10](phases/10-goals.md)). The user sets goals with acceptance scenarios in an orchestrator
    chat (Claude Code via Remote Control) instead of Slack threads. An independent verify agent plays
    each scenario in the product before land, records an MP4 and keeps the scenario as a permanent
    test. Transient failures are retried in code, and lessons live in a private git repo,
    consolidated nightly. A non-technical collaborator files requests and follows progress on a
    site behind Cloudflare Access. *Proves:* a night of loop work ends in a few goal reports, not
    dozens of items to verify by hand.

## Decisions (2026-10-14)

- LAN only, a tunnel later; this private repo, documented from jarvis-server; the review stage stays; runners work continuously.
- Work the loop files itself starts on its own and is worked by priority; priority is required, P1–P5.
- A digest every 4 hours; the nightly run at 01:00 America/New_York by default (`regression_at`; 19:00 until 2026-10-19).
- Merge rule, every repo: an external agent's review (judging test coverage), harness verification with screenshots in the PR, and CI. The hold list stays on top; approval by button or a plain reply.
- New features go through planning first: `#plan`, a product persona (brief) then an engineering persona (feasibility, blueprint, loop-sized pieces), each approved by the user; briefs and blueprints are pages, with a final copy in the target repo.
- Plan usage is not readable by a runner: the user sets the active-agents number (0–6); the loop records its own usage, learns the limits from the ones it hits, and paces claims against the user's budgets (decision 2026-10-18). 45 minutes per run.
