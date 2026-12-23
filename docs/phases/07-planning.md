# Phase 7: the planning stages

Goal (DESIGN.md, "Planning, before the loop" and the Rollout): a new feature starts as an idea in
`#plan` and leaves as loop items that each carry their part of an approved blueprint, so build
agents implement a plan instead of guessing one. **Proves:** an idea becomes loop-ready items
without a hand-written spec, with the user approving twice (the brief and the blueprint) and
otherwise only talking.

Decisions this phase makes are in `docs/decisions/2026-10-15-planning.md`. The one that departs
from DESIGN.md: briefs and blueprints are **pages on loopd's board**, not Claude Docs pages (why
there).

## The flow

```
#plan top-level message (or /loop plan "idea" [in repo])
  → plan #N, stage brief:      product agent ⇄ user in the thread  → [Approve brief]
                               (loopd files the spec docs item in the plan's first repo)
  → stage blueprint:           engineering agent ⇄ user            → [Approve blueprint]
  → stage split:               loopd files one item per piece, with dependencies
  → items in triage; plan done when its last item is done (dropped items don't count)
```

- **Any stage → `brief`** when the engineering agent finds the brief infeasible or much bigger
  than expected (its result says `back_to_brief` with why); the product session resumes with that.
- **Drop** works on a plan as on an item (`/loop drop P<n>`, the Drop button on the plan's first
  message): plan → `dropped`; items already filed are untouched.
- Only the approver's Slack ID starts plans, talks in plan threads and approves; other people's
  messages in `#plan` are ignored (logged, no reply), the same rule as `#loop`.

## loopd

### Item dependencies and the plan link (the first piece, useful on its own)

- `items.depends_on` (a list of item ids) and `items.plan_id`, `items.plan_piece` (migration
  `0007_deps_plans.sql`).
- **Claim skips an item whose dependencies are not all `done`** (`qa` counts as not done: the
  piece it depends on isn't verified yet). Pure function in `pipeline.Choose`, table-tested.
- A dependency that is `dropped` or `closed` → the dependent item goes to `needs-you` with
  "#N it depends on was dropped: keep, change or drop this one?". Checked when the dependency
  closes (not on every claim).
- `loop add --after 12,13` and `/loop add … after #12` set dependencies by hand. Cycles and
  unknown ids are refused (400).
- `loop show` and the thread header say "waiting on #12" while blocked; the board shows it on
  the card.

**As built (piece 1, 2026-10-15):** migration `0007_deps_plans.sql` (`depends_on` is a
comma-separated id list like `resources`; `plan_id`, `plan_piece` default 0, no `plans` table yet);
`pipeline.WaitingOn`, `Choose(c, items, deps, live, req)` with the dependencies' stages (unknown
counts as not done), `DependencyCycle`, `ApplyDependencyClosed`. On a dependency's drop or
`not_reproducible` close, in the same transaction, loopd (actor `loopd`, kind `dependency_closed`)
**removes that id from the dependent's `depends_on`** (it can never be done, so "keep" would
otherwise wait forever) and moves an open dependent to `needs_you` with the spec's question; one
already in `needs_you` keeps its own question, and qa/done/closed ones are left alone. Ids are
checked after the insert in the add's transaction: an unknown id, or the new item's own id, is
refused as `no item #N`, and a **closed** id as `#N is closed` (it would wait forever; done and qa
ones are allowed), all `invalid_field` (400); a cycle is refused too; repeats are dropped. `GET /items/{id}` has `waiting_on`; `loop show` prints
`blocked:  waiting on #12`, `/loop show` and the thread header `· waiting on #12` / `· Waiting on
#12`, the board card a `waiting on #12` label. The header updates on the dependent's own next event
(its claim), not when the dependency finishes. Harness: `scenarios/36-deps.json` (`add` takes
`after`).

### Plans

- Table `plans`: id, title, stage (`brief`, `blueprint`, `split`, `done`, `dropped`), priority,
  repos (one or more slugs, set by the user's words or by the product agent), Slack channel and
  thread ts, the product and engineering session ids, created/updated.
- Table `plan_docs`: plan id, kind (`brief`, `blueprint`, and since #191 `critique`: Gemini's
  critique of a blueprint with engineering's answers, never approved), version, markdown, sha256,
  created. Append-only: each agent turn that changes a document adds a version.
- Table `plan_turns`: plan id, the user messages batched into the turn, status (`queued`,
  `running`, `done`, `failed`), lease, result summary. At most one queued or running turn per plan;
  a message that arrives while a turn runs joins the next queued turn.
- **Approvals bind to the document's sha256** (as a merge approval binds to the head sha): an
  Approve button carries the version it was posted for, and a newer version makes it stale
  ("the brief changed; approve v3 instead"). Echo, Cancel and the 2-minute grace as for merges.
- Approving the blueprint runs the **hand-off** in one transaction: one item per piece
  (`source=plan`, the plan's priority, `plan_id`, `plan_piece`, `depends_on` mapped from piece
  indices to the new item ids, plus the existing items a piece names as `#N`, refused as a whole
  when one does not exist or is closed; the piece's section of the blueprint as the ask's tail), plan →
  `split`. Items are posted to `#loop` as usual, each linking back to the plan thread and page.

### API

- `POST /plans` (user), `GET /plans`, `GET /plans/{id}` (both), `GET /plans/{id}/docs/{kind}`
  (both; latest, or `?v=`).
- Runner: `POST /claim` gains a turn kind: a claim may return a plan turn instead of an item
  (`ClaimRequest.Kinds` includes `plan` when the runner's config `stages` has `plan`). Plan turns
  share the active-agents limit with items; priority = the plan's, and a waiting user beats a
  queued item of the same priority (the user is in the conversation).
- Runner: `POST /plans/{id}/turns/{turn}/result` with the agent's result (below) and evidence.
- User: `POST /plans/{id}/approve` (kind, sha256), `POST /plans/{id}/drop`.

**As built (piece 2, 2026-10-16):** migration `0008_plans.sql`: `plans` (repos comma-separated
like `resources`; `brief_approved`/`blueprint_approved` hold the approved versions), `plan_docs`
(append-only by trigger, primary key plan + kind + version; loopd computes the sha256),
`plan_turns` and **`plan_leases`** (a turn's lease: `leases.item_id` must name an item; lease ids
are one namespace, so `POST /leases/{id}/heartbeat` finds either), and `events.plan_id` (a plan's
history: `plan_created`, `plan_turn_queued`, `plan_turn_claimed`, `plan_doc`, `plan_turn_done`,
`plan_turn_failed`, `plan_turn_expired`, `plan_turn_stopped`, `back_to_brief`, `plan_approved`,
`split`, `plan_dropped`, `plan_done`, `refused`). Partial unique indexes allow one queued and one
running turn per plan; a queued turn is claimable only while none of its plan's runs, and the
persona is set at claim from the plan's stage (brief → product, blueprint → engineering).
Rules in `pipeline/plans.go`: `ApplyPlanApprove` (stale sha → `sha_mismatch`, "the brief
changed; approve v3 instead"), `ApplyPlanDrop`, `ApplyTurnResult`, `ParseBlueprint`,
`PlanItems`, `PlanSettled`, and `ChooseWork` in `claim.go`. **Blueprint format:** a heading
named `Pieces`; under it one sub-heading per piece, `N. Title`, numbered from 1 in order, with
optional `repo:`, `size:` (S/M/L), `builder:` (`qwen`/`claude`, stored on the item; `claude` when
missing: `docs/decisions/2026-10-16-qwen-builder-plans.md`) and `depends on:` (piece numbers, `#N`
for an existing loop item the piece waits for, or `none`) lines; the piece's section (its heading to the next, numbered steps since that decision)
is the item's ask after "Piece N of plan P<id> (<title>).". A piece without a repo gets the plan's
when it has exactly one. **A turn's result** is checked by
loopd too: content the agent got wrong (no reply, a reply over 3,000 characters, a blueprint
that does not parse, loops or names an unconfigured repo, `ready` with no document, product
writing a blueprint or sending the plan back, engineering writing the brief or setting repos)
**fails the turn** with that reason and keeps the session id, rather than refusing the call; a
result for a persona the plan has moved past (approved or dropped mid-turn) keeps only the
reply. Approving the brief queues engineering's first turn (no message); `back_to_brief` moves
the plan to brief and queues a product turn carrying the reason. Leases: an expired turn waits
again (merged into a turn queued meanwhile), an overtime one fails, Stop puts it back in the
queue; dropping a plan ends its lease and fails its turns. The hand-off inserts the items
dependencies first, so each `created` event names its dependencies. Approving the blueprint is
not refused while a message waits: the queued turn fails in the same transaction ("the plan was
split before this turn ran", a `plan_turn_failed` event), since turns run only at brief and
blueprint; a running turn keeps its lease (its result is ignored), and if that lease expires or
is stopped the turn fails rather than waiting again. A split plan becomes `done`
when an item of it reaches done or closed and all of them are settled with at least one done.
API as above plus **`POST /plans/{id}/messages`** (user, `{text}`: joins the queued turn) and
`GET /plans?open=1`; `POST /plans` takes `title`, `priority`, `repos`, `text` (the first
message; default the title), `slack_channel`, `slack_ts` and queues the first product turn;
plan ids in paths may be `3` or `P3`. `POST /claim` takes `kinds` (`item`, `plan`; empty means
items only, so runners that predate plans never get a turn) and answers a turn as `{kind: plan,
plan, turn, lease}` (items now carry `kind: item` too). **Not in this piece:** the echo, Cancel and
2-minute grace of a plan approval are the Slack side's, as for merges (`slack/approve.go`), and
come with the `#plan` buttons (piece 4): loopd applies an approval at once, bound to the sha256;
evidence uploads for plan turns (the evidence table is per item). Harness: the `plan*` steps
and `plans`/`depends_on` expectations (04b), `scenarios/37-plan-stale-approve.json` (4),
`38-plan-cycle.json` (8), `39-plan-handoff.json` (the hand-off half of 2),
`54-plan-waits-on-item.json` (a piece waiting on an existing item).

## Runner: conversational turns

- A plan turn runs **one short agent** in a stable directory `<work_root>/plan-<id>/`, so
  `claude -p --resume <session>` finds the session (sessions are stored per working directory).
  The first turn of each persona starts a session; loopd stores its id; later turns resume it,
  so the conversation is never replayed (DESIGN.md, prompt caching).
- The directory holds read-only worktrees of the plan's repos at `origin/main`, refreshed before
  each turn (fetch + reset; the agent cannot write them: the guard's read-only rule from review,
  `deny_write` for the whole tree except `out/`). No verify steps, no harness, no GitHub.
- The turn's prompt is the batched Slack messages, verbatim; when the engineering agent sent the
  plan back, its reason comes before the messages in the product turn's prompt. The first turn of each persona also
  gets the plan's documents and the configured repos list under `.loop/context/`.
- **Personas** are skills, like triage/build/review: `skills/product/SKILL.md`,
  `skills/engineering/SKILL.md`. Each has a byte-identical system prompt and tool set across plans
  (a per-persona prefix golden, as phase 5 did per stage).
  - Product: asks what the user wants, who it's for, success criteria, out of scope; writes the
    brief to `out/brief.md`, revises it on request, and says when it thinks it's ready to approve.
    Since item #27 (2026-12-22) it specs the way the user does in the window: one numbered question
    per reply (S1, M1…: context, its recommendation first, the alternatives a line each), after
    checking what the product already has (source, `docs/STATUS.md`, specs, decisions); a running
    Decisions table in the brief (`# | Question | Decision`, the user's words; "you decide" records
    its recommendation, marked as its call) ([decision](../decisions/2026-12-22-plan-specs-like-the-window.md)).
  - Engineering: starts after the brief is approved, in its own session, from the brief and the
    code. Writes `out/blueprint.md`: approach, affected modules, interfaces, test plan, harness
    verification plan (scenarios, shots), risks, and the pieces. Each piece: title, repo, size,
    depends on (piece numbers, `#N` for existing items), its blueprint section, how it's verified. Pieces are loop-sized: one
    PR each, a few hours of agent work at most; the agent splits further rather than make a big one.
- **Result** (`out/result.json`): `reply` (the Slack message, ≤ 3000 chars, no logs or
  transcripts), optional `brief` or `blueprint` (path in `out/`), optional `ready: true` (post the
  Approve button), optional `back_to_brief` (engineering only, with why), optional `repos` (product
  only, configured slugs). The runner validates it (unknown repo, a blueprint whose pieces don't
  parse or whose dependencies loop → the turn fails with that reason and the reply says so).
- Limits: `plan_turn_minutes` (config, default 15), same overtime handling as items. A failed turn
  posts "that turn failed: <reason>; reply to try again" and keeps the session.

**As built (piece 3, 2026-10-16):** `internal/runner/plan.go`. A runner takes plan turns when its
config `stages` names `plan` (never by default); the client then sends `kinds` (`[item, plan]`, or
`[plan]` alone with no item stages) and `plan` is not sent as a stage. The plan's directory is
`<work_root>/plan-<id>/`: `repos/<key>/` (a fresh detached worktree per repo at
`origin/<base>` after a fetch, every turn; a repo the plan no longer has is removed), `.loop/context/`
(rewritten every turn: `repos.md`, the latest `brief.md` and `blueprint.md` from
`GET /plans/{id}/docs/{kind}`), `.loop/scratch/` and `out/` (both emptied before every turn). The
guard's write roots are `out/` and the scratch dir (its `worktree` is `out/`), read-only (no
commits); the settings are the read-only ones, one file per persona (`settings/plan-<persona>.json`),
the same bytes for every plan. Run logs are `work/runs/P<id>-<persona>-<time>/` (prompt as
`brief.md`, `argv.json`, the stream). **The prompt:** a persona's first turn (loopd has no session
for it) is its static brief (the skill and the result contract; goldens
`internal/runner/testdata/brief_product.golden.md` and `brief_engineering.golden.md`) followed by
`## This turn` (plan, persona, turn, the checkouts, the context files, the messages verbatim as
quotes, engineering's reason first after a hand-back); a resumed turn (`--resume <session>`, the
only argv difference) gets the `## This turn` part alone. The session id comes from the stream's
`init` event and goes with every result, failed or not. **The result** `out/result.json` is
`{reply, brief, blueprint, ready, back_to_brief, repos}` (no other fields; documents are plain
files in `out/`, at most 256 KB); the runner checks what loopd checks that it can (reply length,
persona fields, `repos` and pieces' repos against its configured slugs, `pipeline.ParseBlueprint`)
and posts the documents' markdown. Any failure (those checks, no result, the time cap at
`plan_turn_minutes` or loopd's `max_run_minutes`, whichever is lower, the usage limit, a boundary
check) posts `error` with reply "That turn failed: <why>; reply to try again." and the session id;
a stopped or shut-down turn posts nothing (loopd requeues it). **Not in this piece:** a usage limit
on a plan turn fails the turn but does not set active agents to 0 as an item's does (loopd's turn
result has no such outcome); guard refusals stay in the run's log (loopd's events API is per item);
plan directories are not removed when a plan is split or dropped. A session claude no longer has
(`--resume` exits with "No conversation found") is replaced in the same turn: the runner starts a
new session with the persona's whole brief, whose id loopd then stores. Harness: `scripts/loop-sandbox` with `stages` including `plan` (the `runner`, `script`,
`agent_running`, `release` steps and `run_files`/`same_prefix` for plans, 04b), the fake claude's
plan plays and per-directory sessions, `scenarios/40-plan-runner.json` (2, end to end),
`41-plan-reply-joins.json` (3), `42-plan-back-to-brief.json` (5), `43-plan-resume.json` (7).

**Gemini's critique of a blueprint (#191, [decision](../decisions/2026-10-19-gemini-plan-critique.md)):**
with the runner config's `gemini` block, an engineering turn that says `ready` has its blueprint
critiqued by Gemini (agy, `runner/plancritique.go`) against the approved brief before the result
is posted; with points, the runner resumes the engineering session in the same turn to answer
each (agree and revise the blueprint, or disagree and why). The result carries `critique` (the
markdown), the revised blueprint and a reply that opens with the summary line ("Gemini raised 7
points: 4 taken, 3 answered."). Gemini unavailable (quota, timeout, bad output) or the answers
unusable: the blueprint is posted as the persona left it, and the reply's first line says so.
Advisory: nothing waits on or is refused for Gemini. Scenarios `75-plan-gemini-critique.json`
and `76-plan-gemini-unavailable.json`.

## Slack

- The bot joins `#plan` (`C0C8Y132YRM`; already a member). A top-level message there from the
  approver starts a plan (title = first line, priority words and `in <repo>` as in `#loop`); the
  bot answers in the thread with the plan number and queues the first product turn.
- Replies in a plan thread queue a turn. While a turn runs, the bot adds a ⏳ reaction to the
  message; ✅ when the reply is posted.
- When a turn says `ready`, the reply ends with **Approve brief v2** / **Approve blueprint v1**
  buttons and a link to the document page (and to Gemini's critique, when the turn wrote one).
  Approving the blueprint lists the filed items in the thread.
- `/loop plans` lists open plans; `/loop drop P<n>` drops one.

**As built (piece 4, 2026-10-16):** the bot may post in `#plan` (`slack.ChannelPlan`, added to its
allowed channels). Only the approver counts: anyone else's message in `#plan`, top-level or in a
plan's thread, is logged and otherwise ignored (no plan, no reply, nothing queued); their button
presses are refused like `#loop`'s (an ephemeral and a `refused` event on the plan). A mention in
`#plan` is the message's, never an `add`. A top-level message starts the plan (`startPlan`): priority
and repo words read from the whole text as `/loop add` reads them, the title is the first line
without them, the whole message is the first turn's prompt. **Migration `0009_plan_slack.sql`:**
`plan_turns.slack_ts` (the ts of the Slack messages a turn carries, merged with its messages when a
turn requeues) and `plans.slack_header` (the bot's header message), plus `PlanByThread`,
`SetPlanSlack` and `PlanSlackMessage` (`PlanMessage` with the ts) in the store. The **header** is
the bot's first reply under the user's message (or the thread's parent, which the bot posts, for a
plan started by `/loop plan <idea>` or the API): `P3 title`, stage, priority, repos, whose turn,
the filed items, a link to the plan page when loopd has a `--link-base`, and the **Drop** button
(Slack's confirm dialog) while the plan is open; it is edited when it changes. Reactions: ⏳ on the
turn's messages at `plan_turn_claimed`, ⏳ off and ✅ on at `plan_turn_done`, ⏳ off when it fails,
expires or is stopped; a failed reaction (no `reactions:write` scope) is logged and nothing else
(`docs/decisions/2026-10-16-plan-in-slack.md`). The agent's reply is posted escaped and clipped
to 1,800 characters; a `ready` reply ends with "Ready for your approval: brief v2 (`sha`)", the
document named as a link to the plan page (or its `GET /plans/P3/docs/brief?v=2` path) and an
**Approve brief v2** / **Approve blueprint v1** button whose value carries the plan, kind, version
and sha256 (the version this turn wrote, else the latest). A press echoes in the thread with
Cancel and applies after the 2-minute window (`ApprovalDelay`, as a reply approval of a merge),
bound to that sha256: a newer version leaves the echo "Not applied: the brief changed; approve
v3 instead (that was v2)" and loopd's `refused` event says it in the thread. Also posted:
failed turns ("That turn failed: …. Reply to try again." while the plan talks), back to brief,
approvals, the hand-off's items ("Filed 3 items …: • #12 title (after #11)"), drops, done and
refusals. `/loop plans` (open plans with stage and whose turn), `/loop plan <idea>`, `/loop drop
P<n> [why]` (a bare number is still an item). The approver-gated parts (who may start or talk to a
plan, the buttons, applying an approval) are in `internal/slack/approve_plan.go`, under the
`slack-approver` hold rule. Harness: `plan_post`, `plan_reply`, `press` with `plan` (and `text` to
pick an older message), messages by `plan` thread and `reactions`, channel `plan`;
`scenarios/44-plan-not-the-approver.json` (6), `45-plan-in-slack.json` (the Slack half of 2),
`46-plan-slack-stale-and-drop.json` (4 in Slack, Drop, `/loop plan`, `/loop drop P<n>`). Plans
from the API now get a `#plan` thread too (37–39's transcripts show it).

## The board

- The **Planning** column shows open plans (stage, last activity, whose turn it is: "you" or
  "agent").
- `GET /board/plans/{id}`: the plan's documents (brief, blueprint, Gemini critique) rendered as
  HTML (latest, with older versions linked), its turns, and its items with their stages. Markdown
  is rendered server-side with an allow-list (headings, lists, tables, code, links; no raw HTML), so the CSP stays as it is.
- Cards of items from a plan show the plan's number, linking to this page.

## Into the repo

The first item of a plan to reach build gets `.loop/context/plan.md` (brief + blueprint) and the
build skill tells it to commit it as `docs/plans/<plan-slug>.md` in its PR; later items get the
same file and a note that it is already committed. Review checks the piece against the blueprint's
section and its verification plan; triage checks the blueprint still matches the code (a mismatch
→ `question` on the item, not a silent rewrite).

As built (item #90, 2026-10-17): triage, build and review of an item with a `plan_id` get the
plan's **approved** blueprint and brief (the versions named by `blueprint_approved` and
`brief_approved`, fetched with `?v=N` and checked against their sha256, never a later draft) as
`.loop/context/blueprint.md` and `brief.md`, and the brief says the piece is in the ask and the
whole blueprint is there for the sections it points at, so the agent reads them instead of asking
(item #78 had asked the user to paste a section). A fetch that fails is a "Not available this run"
line; the run goes on. Scenario `58-plan-item-context`.

Since item #27 (2026-12-22), approving a brief files the **spec docs item** in the plan's first
repo in the same transaction (`pipeline.SpecDocsItem`: source plan, piece 0, the plan's priority
and feature, by loopd): its build adds the approved brief as the repo's spec doc and its Decisions
table as `docs/decisions/<the user's local date>-<slug>.md`, through the normal review and land;
the blueprint does not wait on it. The thread names it ("Filed #N to add the spec and its decisions
to <repo> …"); the split message lists the pieces only, each linked to its board page. A plan with
no repo files none. Scenario `107-plan-one-question`.

The item is filed once per plan. When engineering sends the plan back and the user approves the
brief again, a spec item still in triage is kept (its build reads the latest approved brief; the
thread says "#N, still in triage, adds the spec … from this version"); one already past triage or
merged gets an **"Update spec and decisions"** item (after the earlier one, if that has not merged
yet); a dropped one, a new one. Scenario `42-plan-back-to-brief`. Dropping a plan before its split
drops its spec item too unless it has merged (the thread says so): no spec lands for a feature the
user dropped. A split plan's items, the spec item included, stay. Scenario `108-plan-drop-drops-spec`.

## Harness (loop-sandbox scenarios, test-first)

1. Dependencies: B depends on A → B not claimed until A is merged (qa or done; docs/decisions/2026-10-18-deps-at-merge.md), and flagged if A is reopened; A dropped → B to needs-you.
2. `#plan` message → plan, product turn (fake claude writes a brief, `ready`) → Approve brief →
   engineering turn (blueprint with 3 pieces, 2 depending on 1) → Approve → 3 items with the right
   dependencies; only piece 1 is claimable.
3. A reply arriving while a turn runs joins the next turn (one turn, both messages).
4. A stale Approve (brief changed after the button was posted) is refused with the newer version.
5. `back_to_brief` → the product session resumes with the reason; the blueprint stage restarts
   after the next approval.
6. Not the approver: a message in `#plan` from another user starts nothing.
7. Resume: the second turn of a persona passes `--resume <id>` and the prefix golden holds.
8. A blueprint with a dependency cycle → the turn fails, nothing is filed.

## Pieces (filed as loop items, in this order)

1. **Item dependencies and plan link** (loopd, CLI, Slack `after #N`, board "waiting on").
2. **Plans in loopd** (tables, API, approvals bound to sha256, hand-off), depends on 1.
3. **Plan turns in the runner + the two persona skills**, depends on 2.
4. **`#plan` in Slack** (threads, buttons, reactions, `/loop plans`), depends on 2.
5. **Board: Planning column and plan pages**, depends on 2.

All five change loopd's pipeline, store, API or the Slack approver check, so each is held for the
user at land.

## Real run

After the five land and the runner's config has stage `plan`: the user posts one small real
feature idea in `#plan` and takes it through brief, blueprint and hand-off; its first item goes
through the loop as usual.
