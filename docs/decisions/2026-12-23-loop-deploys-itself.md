# The loop deploys itself after every green main

2026-12-23, item #52.

## Context

A jarvis-loop merge reached nobody until Claude deployed it by hand, so every qa_after_deploy item
sat in qa as awaiting_deploy (13 of 16 qa items on 12-23). Deployed reports already work once both
loopd and the runner run a build that contains the merge (`ReportDeployed`); the missing piece was
the deploy itself.

## Decision

1. **loopd**: `.github/workflows/loop-deploy.yml` runs after `ci` succeeds on a push to main. If
   the commit is still main's head, it runs `flyctl deploy --app jarvis-loopd --strategy immediate
   --remote-only` (once more after 30 s if the first fails), then polls `/healthz` for 5 minutes.
   One deploy at a time, never cancelled. The checkout keeps no token (`persist-credentials:
   false`) because the image carries `.git` for the vcs stamp.
2. **Runners follow loopd**, not GitHub: loopd's `GET /version` (polled every `poll_seconds`) is the
   deployed main. When it is a strict descendant of the runner's own build in its mirror of
   jarvis-loop, and the runner is idle (no live run or lease; it claims nothing while it builds
   and swaps), it:
   - clones the mirror at that revision and runs `CGO_ENABLED=0 go build` for each shipped binary
     next to `loop-runner` (`loop-runner`, `loop`, `loop-guard`, `loop-harness`, `loop-sandbox`, as present);
   - smoke-tests it: the new `loop-runner version` must print `loop-runner <revision>`;
   - renames each old binary to `<name>.prev` and the new one in (one directory, so a rename);
   - records the upgrade in `loop-runner.upgrade.json` next to the binaries and drains (the
     `loop-runner drain` path: the service manager starts the new build once the live runs end).

   It never downgrades nor follows a side branch. Building locally needs no release pipeline;
   both boxes have Go.
3. **Rollback.** The new build confirms the upgrade at its first successful call to loopd. A build
   that starts a third time unconfirmed (it crashes, or its config no longer loads) renames the
   `.prev` binaries back before loading its config and exits 75, so the old build starts. The
   smoke test catches a binary that cannot run at all before the swap.
4. **Only a second failure reaches the user**, as one line in #loop (`POST
   /runners/self/loop-failed`, event `loop_failed`, with the failing step). For an upgrade: the
   second failed build, smoke test or swap of one revision, or a rollback; that revision is then
   skipped. For a deploy: the landing runner reads the newest `loop-deploy` run (`gh run list`) and
   reports a failed one once. The run has already tried the deploy twice. The workflow holds no
   Slack token.
5. `loop-deploy` runs on main's merge commit, so main's CI watch (`MainResult`) leaves it out. A
   failed deploy is not a red main and freezes nothing.

## Not chosen

- A wrapper in the service's `ExecStart` that restores `.prev` for a binary that cannot even exec.
  The smoke test runs that same binary first, and the wrapper would be a service-file change on
  both boxes. Add it if a build ever passes `version` and then fails in a way that never restarts.
- A Slack webhook secret for the workflow: a second setup step, and the runner already sees the
  run.
- Downloading release binaries: that needs a release pipeline, and building from the mirror is
  enough.

## One-time setup

`fly tokens create deploy --app jarvis-loopd --expiry 8760h`, stored as the repo secret
`FLY_API_TOKEN` (GitHub → alexberardi/jarvis-loop → Settings → Secrets and variables → Actions,
or pipe it to `gh secret set FLY_API_TOKEN -R alexberardi/jarvis-loop`). Renew it yearly. Each
runner's service needs `go` on its PATH, and its binaries' directory must be writable by the
runner.
