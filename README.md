# jarvis-loop

**An autonomous agent pipeline that takes a one-line request in Slack and turns it into a reviewed,
tested, merged pull request, with a human involved only for real decisions.**

I built it to run development across the Jarvis repos (a Go server, two mobile apps, docs, an
installer and about 30 plugin packages). You describe the work; agents triage it, build it, review
each other's work, and a landing script merges it once every gate passes.

## How it works

```mermaid
flowchart LR
    U([You, in Slack]) -->|"/loop add ..."| I[Intake]
    I --> T[Triage<br/><i>agent</i>]
    T --> R[Ready queue]
    R --> B[Build<br/><i>agent</i>]
    B --> V[Review<br/><i>a different agent</i>]
    V -->|bounce with notes| B
    V --> L[Land<br/><i>script, no agent</i>]
    L --> D([Merged])
    T -.question.-> N{{Needs you}}
    V -.after 2 bounces.-> N
    L -.sensitive change.-> H{{Held for approval}}
    N -.answer.-> T
    H -.approve.-> D
```

| Stage | Who | What happens |
| --- | --- | --- |
| **Triage** | agent | Reproduces the issue on `main` with evidence, checks for duplicates, picks the repo, sizes it and sets risk. Closes it if it can't be reproduced. |
| **Build** | agent | Test-first fix in its own isolated worktree, before/after evidence from the test harness, checks green, PR opened. |
| **Review** | a *different* agent | Re-runs the evidence and reviews the code. Approves, or bounces back to build with notes. Two bounces escalate to a human. |
| **Land** | plain code | Merges only when all three gates pass: agent review, harness verification and CI on the exact head commit. Then it watches `main`'s CI after the merge. |

Every item has a priority (P1–P5) and the queue is worked strictly in that order.

### Planning, before the loop

Bigger features start in a `#plan` Slack thread instead. A **product-persona agent** works with me
on a feature brief (who it's for, the problem, success criteria). An **engineering-persona agent**
then reads the real code and writes a blueprint: approach, interfaces, test plan, risks, and a split
into loop-sized pieces with dependencies. Once I approve it, each piece becomes a loop item, so build
agents implement a plan instead of guessing one.

### The orchestrator

A separate agent acts like a scrum master. It watches the whole board, unsticks what it's allowed
to, asks me only for real decisions (each with a recommendation and one tap to accept it), and files
tickets against the loop itself when it sees the same trouble twice.

## Design principles

- **Humans decide; agents do the rest.** I'm pinged only for questions, held merges and optional
  post-merge QA, all from my phone through Slack. Everything else moves on its own.
- **No agent grades its own work.** Review is always a different agent from the builder, and landing
  is deterministic code, not a model.
- **Evidence over claims.** Every PR carries harness results and screenshots. Agents must say what
  they did *not* verify.
- **Sensitive changes always wait for a person.** Hold rules cover auth, tokens, signing, CI,
  release config, deleted tests and the loop's own merge rules. Approvals are tied to a specific
  commit: a new push expires them. Changing the hold rules is itself held.
- **The control plane can't change code.** `loopd` holds the state but no GitHub credentials. Only
  the runners can push or merge, so a compromised server can't ship anything.
- **Defence in depth for agents.** Each run gets its own worktree, Claude Code's OS sandbox, deny
  rules, a guard hook and a per-run time limit. Verification steps run outside the agent, in a
  credential-masked bubblewrap fence.
- **Spend is under my control.** One "active agents" dial (0–6) caps concurrency. A usage-limit
  error pauses everything automatically. Prompts are kept byte-identical across runs so prompt
  caching works, and the digest reports the cache hit rate and estimated spend.
- **A broken `main` stops the line.** A red `main` after a merge files a P1 and freezes that repo
  until it's green again.

## Architecture

```mermaid
flowchart LR
    S[Slack<br/>#loop · #plan · digest] <--> LD[loopd on fly.io<br/>state · rules · evidence]
    LD <-->|claim / heartbeat / advance| R1[runner: Linux dev box<br/>GPU · voice · emulator]
    LD <--> R2[runner: Mac<br/>macOS · iOS sim]
    R1 -->|push, merge| GH[(GitHub)]
    R2 -->|push, merge| GH
```

| Component | What it is |
| --- | --- |
| `loopd` | The control plane: one Go binary with SQLite, a JSON API, the Slack bot and a read-only web board. It enforces the stage order, limits, leases and the review-by-another-agent rule. |
| `loop-runner` | A daemon on each worker machine. It claims items that match its capabilities (GPU, emulator, macOS…), starts one headless `claude -p` per item with that stage's brief, runs verification and cleans up afterwards. |
| `loop` | A CLI over the same API. |
| `loop-guard` | A Claude Code hook that blocks agents from actions outside their brief. |
| `loop-harness` | Lets build and review agents run a repo's test harness through the runner's fence. |
| `loop-sandbox` | The loop's own test harness (see below). |

Leases with heartbeats mean a crashed runner or agent never loses an item: it goes back to the queue.
Runners reload their config and drain before an upgrade without dropping live work.

### Testing the loop itself

`scripts/loop-sandbox run` plays 170+ scenario files (`scenarios/*.json`) against the real `loopd`,
runner, Slack bot and guard, with a fake Slack, a fake Claude and a fake GitHub on a fake clock.
Each scenario writes a transcript of the Slack threads as
a user would have seen them, so a wording change shows up as a before/after diff. CI runs the same
scenarios.

About 100k lines of Go, roughly 40% of them tests.

## Status

Built and in daily use: `loopd`, Slack, runners and build (phases 1–4), the loop's own harness (4b),
triage and review (5), autonomous landing (6), all active repos (6b), planning (7) and the
orchestrator (8). `loopd` now runs on fly.io so runners on any machine reach one shared state. Next:
a second person working the same board from their own machine and subscription.

Full design: [docs/DESIGN.md](docs/DESIGN.md). Every non-obvious choice has a short decision record
in [docs/decisions/](docs/decisions/).

---

## Operating it

Reference for running the pieces. The per-phase specs in [docs/phases/](docs/phases/) have the
details.

**Slack.** `loopd --slack-env ~/.config/jarvis-harness/slack.env` (the file must be 0600) turns on
item threads in `#loop`, `/loop`, answers and approvals by reply or button, the active-agents control
and the 4-hourly digest in `#loop-digest` ([03-slack](docs/phases/03-slack.md)), and plan threads in
`#plan` (`/loop plans`, [07-planning](docs/phases/07-planning.md)). The ⏳/✅ reactions need the
app's `reactions:write` scope; without it they are skipped and logged. The `@orchestrator` app
([manifest](docs/slack/orchestrator-manifest.yml), [08-orchestrator](docs/phases/08-orchestrator.md))
runs beside it on its own socket when `orchestrator-slack.env` (0600, the same two keys with the
second app's tokens) sits next to the `--slack-env` file, or when `--orchestrator-slack-env FILE`
names one (`off` turns it off).

**Repos.** `loopd --repos alexberardi/jarvis-loop,alexberardi/jarvis-server` names the repos the loop
works on. Triage may give an item without a repo only one of these, and `/loop add` recognises them
by name ("in jarvis-loop", "jarvis-loop:", "[jarvis-loop]"). loopd reads `--repos-file` again on
SIGHUP.

**Board.** `loopd --slack-workspace https://<team>.slack.com` serves the read-only swim-lane board
at `GET /board`, on the same port as everything else. Add a `board` token to the tokens file
(`token<TAB>board<TAB>phone`; the API refuses it on every other route) and open
`https://<host>/board?t=<token>` once: the page keeps the token in an HttpOnly cookie and drops it
from the address ([decision](docs/decisions/2026-10-15-board.md)).

**Hosting.** loopd runs on fly.io: one machine, one volume at `/data`, one TLS port
([Dockerfile](Dockerfile), [fly.toml](fly.toml), [runbook](docs/runbooks/loopd-on-fly.md),
[decision](docs/decisions/2026-10-23-loopd-on-fly.md)). Clients point at it with
`LOOP_URL=https://<app>.fly.dev` (`loop`) or `loopd_url` (a runner's config); without either, `loop`
talks to a loopd on this machine. `GET /healthz` is the only route with no token. Nightly backup:
`scripts/loopd-backup`.

**Runner** ([04-runner-build](docs/phases/04-runner-build.md),
[05-triage-review](docs/phases/05-triage-review.md)).
`loop-runner --config ~/.config/jarvis-loop/runner.json` (0600) claims the stages listed under
`stages` and runs one `claude -p` per item. Each runs in a working directory made from the runner's
own bare mirrors under `~/.cache/jarvis-loop/work`, under deny rules, the auto-mode classifier, the
`loop-guard` hook and Claude Code's OS sandbox. `--once` works one item; `--dry-run` skips the GitHub
PR check, for runs with `tools/fakeclaude`
([decision](docs/decisions/2026-10-15-runner-choices.md)).

- **Harness:** a repo with a `harness` (`{"up", "down", "timeout", "repo"}`) lets its build and
  review agents run it through the runner with `loop-harness up | run '<cmd>' | down | status`.
  Install `loop-harness` next to `loop-runner`, or set `loop_harness`. With `"repo"` (another repo's
  config key) the session's commands run in a fresh checkout of that repo instead of the agent's
  worktree, which stays writable beside it as `$LOOP_WORKTREE`: jarvis-server's `scripts/e2e mobile`
  for a jarvis-node-mobile agent. That and the repo's `verify` steps are the only ways to the
  emulator, so an item whose `resources` include `emulator` needs one of them on its repo
  ([decision](docs/decisions/2026-10-16-harness-broker.md),
  [emulator claims](docs/decisions/2026-10-23-emulator-claims.md)).
- **`land`:** lands approved items with no agent. It checks the gates from GitHub and git, runs
  `gh pr merge --squash --match-head-commit`, then waits for main's CI on the merge (`land_ci_wait`,
  `land_main_wait`, default `"30m"`; a main run still queued or in progress then is watched up
  to `land_main_give_up`, default `"3h"`). Land has lanes of its own, `land_slots` (default 3) next to the
  `slots` agent runs, so an approved item never waits for a build or for another item's CI
  ([06-land](docs/phases/06-land.md), [decision](docs/decisions/2026-10-15-land.md),
  [lane](docs/decisions/2026-10-16-land-lane.md),
  [never waits](docs/decisions/2026-10-18-land-never-waits.md)).
- **`plan`:** takes plans' turns, one short agent per turn in `<work_root>/plan-<id>/`, resuming the
  persona's session (`plan_turn_minutes`, default 15; [07-planning](docs/phases/07-planning.md)).
- **`orchestrate`:** with loopd's orchestrator token in `orchestrator_token`, it takes the
  orchestrator's turns: one short read-only agent per turn in `<work_root>/orchestrator/`, resuming
  the day's session, whose actions the runner sends to loopd with that token
  ([decision](docs/decisions/2026-10-17-orchestrate-turns.md)).
- **Qwen builder:** with a `qwen` block (`base_url`, `credentials_file`, `model`, `max_minutes`,
  `opencode`), build runs whose plan piece says `builder: qwen` run OpenCode in the verify fence
  against jarvisd, through a runner proxy that adds the app credentials. A second bounce hands the
  item to Claude ([decision](docs/decisions/2026-10-16-qwen-builder.md)).
- **Free-disk floor:** before each claim the runner checks the free disk under `work_root`; below
  `min_free_gb` (default 20) it deletes `<work_root>/fence-cache/go-build`, and if still below,
  claims only land and logs one `disk low` warning until space is back (#199).
- **Reload and drain:** `loop-runner reload` (SIGHUP) reads `runner.json` again for the next claim;
  live runs keep their config, and a bad file is refused with a log line. To update the binary,
  `loop-runner drain` (SIGUSR1) claims nothing new, shows as draining on the board (and logs what
  it still waits on every 30 s) and exits 75 once its runs end, so a service that restarts on
  failure (systemd `Restart=on-failure` or `always`, launchd `KeepAlive`) starts the new binary
  ([decision](docs/decisions/2026-10-18-runner-reload-drain.md)). Both find the runner by
  `loop-runner.pid` in the work root; a second runner on the same work root refuses to start while
  that file names a live loop-runner. `loop-runner version` prints the commit the binary was built
  from; any other subcommand is an error.

**Harness** ([04b-loop-harness](docs/phases/04b-loop-harness.md)). `scripts/loop-sandbox run` plays
`scenarios/*.json` against the real loopd wiring, runner, bot and `loop-guard`, with a fake Slack,
Claude and GitHub, and writes each scenario's Slack transcript.
