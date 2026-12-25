# Runner and config failures go to the operator, not the user (2026-12-24)

Item #112. On the night of 2026-12-23 the user was asked about #69 (the devbox's node had no npm,
so setup failed), #95/#70/#92 (the memory cap killed Android builds), #84/#109 (the runner.json
"admin UI screenshots" step failed at once because `.sandbox/` did not exist) and #95 again (a
review was of a head the PR had already left). None was a decision about the item: each was the
runner, its toolchain or its config. "This is getting a bit ridiculous."

Transient failures (network, git locks, the first OOM kill) already retry in code
([10-goals.md section 7](../phases/10-goals.md)); everything else that ended a run without a result
went to needs_you, then the orchestrator, then a ping.

## Decision

- **Infra failures are classified in code** (`pipeline.InfraClass`), on the runner's own text
  only (cut at `Last output:`, as `TransientClass`), after the transient retries:
  - `setup`: `the runner could not prepare the run: …` (prepare, setup, the fence, a missing
    harness route) and `the runner's verify did not run: …`. That includes #546's `item #N needs
    the emulator …` on a repo with no route to one: the fix is the runner's config (a harness or
    a verify step), so it is the operator's (`scenarios/97-emulator-claim.json`).
  - `verify_config`: a runner.json verify step that failed **within 10 s with exit 126/127, or
    with the shell's own complaint that its command or a path it `cd`s to or lists is missing**
    (`bash: npx: command not found`, `script: line 4: cd: .sandbox/x: No such file or directory`,
    `ls: cannot access '…'`) (`runner.VerifyConfigReason`, prefix `runner config: `). Only a
    missing command that is the step's own (the first word of its `run`), a `cd` or an `ls`
    counts. A test's or program's missing file (`open testdata/x.json: no such file or
    directory`, `FileNotFoundError`, `ENOENT`, `cat: testdata/x.txt: …`, or a repo script that the
    step's script calls) is the change's and still bounces to build. Also
    the existing verify_mask refusal. The runner reports these as `failed`, not `verify_failed`:
    a bounce would only fail again. A slow failure, or one with confirmed regressions, stays the
    change's.
  - `cap`: an OOM kill once its one retry is spent.
  - `stale_head`: `PR #N is OPEN at X, but the review is of Y; not posted`. Since #97 a review
    of a moved PR goes `back_to_review` at the new head on its own (the #95 replay is
    `scenarios/114-review-head-moved.json`: no needs_you, no DM, no infra item). This class is
    only the rest: the runner could not read the new head's diff.
  - Not infra: a network or git-lock failure past its retries (as before), and `… have diverged;
    reconcile them by hand` (someone else's commit on the branch is the user's call).
- **The item never goes to needs_you for one.** loopd files a **P1 infra item** (`source` infra,
  in the loop's repo), one per cause: its title is the signature `infra: <class> on runner
  <runner>: <cause>` (the cause normalised as the orchestrator's failure signatures, a stale head
  as one fixed cause), reused while open, with an `infra_seen` event per item it blocks. The item
  goes back to its stage with the infra item in its `DependsOn` and is parked in waiting
  (`ApplyWait`, so it returns to the stage it left); a triage item, which cannot wait, stays in
  triage, which waits for its dependencies anyway.
- **The infra item is the operator's**, created straight in needs_you with the hand step
  (reinstall the toolchain, fix the runner.json step, raise the cap) and `ReturnStage` build.
  The operator either
  - does the step and **drops** the infra item: an infra item's close is "the cause is handled",
    so the items waiting on it are unlinked and released to their stage (`store.infraClosed`), not
    asked about as for a dropped dependency. If the cause is not gone, their next run fails again
    onto a new infra item (the old one is closed, so the signature files afresh). This is "retry
    once the cause is gone".
  - or **answers** it with a code fix: it goes to build like any item, and its merge releases what
    it blocks the usual way.
- **A new audience, `operator`** (`pipeline.Operator`: the infra items). The orchestrator snapshot
  marks them (`audience`), `loop brief` lists them under **OPERATOR** with what they block and the
  two commands, never under NEEDS YOU (not even as a runway unblocker). An escalation about one
  carries `audience: operator`: the Slack apps do not post it and it does not use up the user's
  escalation rate limit. The bot posts no ping and no buttons for them (their thread says "for the
  operator"), and no "P1, filed by the loop" mention. The user sees them only as one count line in
  the daily standup; the 4-hourly digest neither lists nor counts them.
- **Pings to the user are for product decisions, goal approvals and steps only the user can do**
  (their accounts, a check by eye or ear, prod writes): written into the orchestrator's skill.

## Not done

- A sandbox limit killing a harness command has no stable runner text yet, so it is not
  classified; it still reaches the user as a run failure.
- A stale head is #97's (#201) `back_to_review`; `stale_head` only routes what is left (the new
  head's diff could not be read).
- An infra item is not released on its own when a later run on the same runner succeeds: the
  operator closes it.
