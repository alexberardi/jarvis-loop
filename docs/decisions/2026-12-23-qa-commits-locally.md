# QA may commit locally; Maestro may write ~/.maestro in the fence

2026-12-23, item #38.

## Problem

Automated QA of mobile items (#14, #28) never reached a verdict:

1. jarvis-server's `scripts/e2e mobile` plays only the Maestro flows committed at `--mobile-repo`'s
   HEAD (`git archive "$sha" .maestro`). The QA brief told the agent to commit a QA flow, but QA ran
   read-only (`ReadOnly: stage != build`), so the guard and the settings refused `git commit`.
2. The runner's fence made only `~/.cache/jarvis-harness` and `~/.android` writable under HOME.
   Maestro writes its logs and driver state to `~/.maestro`, so it failed inside `loop-harness run`.

## Decision

- **QA may commit, locally.** `readOnlyStage` (runner.go) is true for every stage but build and QA.
  QA's worktree is detached at the merge commit and removed after the run; the guard and the deny
  rules refuse every `git push` in every stage, and the runner pushes nothing for QA. A commit there
  only makes a flow the lane can play. The alternative (a `--flow FILE` option on jarvis-server's
  `scripts/e2e`) needs a second PR in another repo, on its harness.
- **`~/.maestro` is writable in the fence** (`DefaultVerifyWritable`), with Maestro's install
  (`~/.maestro/bin`, `~/.maestro/lib`) read-only again (`installReadOnly`), as fenced code must not
  plant what the user runs unfenced. Parallel runs share it, as they share `~/.android`.
- **The QA video comes from the lane** (`--record "$LOOP_EVIDENCE_DIR/rec"`: adb screenrecord per
  flow, outside the agent's sandbox, kept on pass or fail) instead of the flow's own
  `startRecording`, which needs Maestro's helper app to work.

## Accepted

The guard is weaker for one stage: a QA agent can now make commits (and, as review already could,
move a local branch ref with `git branch -f`). None of it leaves the box. This is a hold
(guard/sandbox), so an independent review or the user approves the merge.

## Not done here

Maestro's helper-app crash on the emulator (seen once with a workaround for the read-only
`~/.maestro`) was not reproduced: no emulator in the build sandbox. The proof is the next mobile QA
run (#14 or #28) reaching verified or reopen with an MP4; if the crash persists, its cause gets its
own item.
