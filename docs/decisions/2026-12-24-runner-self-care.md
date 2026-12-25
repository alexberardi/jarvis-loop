# Runners size their own caps, share no emulator, upgrade while busy (2026-12-24)

**Asked:** "this is not a software factory at all. it's far too manual." Measured on the runners
that night: 21 Android harness builds on the 16 GiB Mac mini were killed by a 4 GiB memory cap;
only one emulator item ran at a time across the dev box and the mini, though each has its own
emulator; the dev box (8 slots, always busy) stayed on its 02:21 build until 20:00 while loopd and
the mini ran newer ones; runs ended "run exceeded 45 minutes; last note: waiting for the verify
lock" and went to the user.

## Decision

- **Memory caps sized from the machine** (`runner.DefaultMemoryCaps`, used when runner.json names
  no `memory_max` / `harness_memory_max`; an explicit value still wins, and the harness cap is
  still never below `memory_max`):
  - a reserve of max(4 GiB, 20% of RAM) stays for the user and the OS;
  - harness and verify commands (the app builds) get RAM − reserve, at least half the RAM;
  - an agent session gets 25% of RAM but at least 8 GiB (an Android build an agent runs itself
    peaked at 4.6–7.6 GiB), never above the harness cap.
  - 16 GiB mini: agent 8 GiB, harness 12 GiB (was 4 and 16). 30 GiB dev box: 8 and 24 GiB (was
    7.5 and 16). Unknown RAM: `memory_max` must be a size, as before; the harness default stays 16G.
  - The caps are still per command: parallel slots can together pass RAM − reserve.
- **Resource limits are each runner's own.** `limits.gpu`, `voice`, `emulator`, `macos` are a
  runner's capacity: a runner runs at most that many items needing the resource. The stored
  `emulator: 1` therefore means one per machine, with no migration. A loop-wide cap is
  `limits.<resource>_total` (unset: none). A lease with no runner counts against every runner
  (conservative). The flow panel, which has no asking runner, reads a resource as full when its
  live runs fill every runner seen offering it. Stage limits and `qwen` stay loop-wide.
  `gpu` is the exception in effect (#132): it is the house's one live model, not each machine's,
  so `gpu_total` defaults to 2 (migration 0048 sets it on a control row without one): a second GPU
  runner shares those 2 rather than doubling the model's load. This supersedes "Limits stay
  global" in [2026-10-17-mac-runners](2026-10-17-mac-runners.md) for the resource limits.
- **A busy runner upgrades within one poll.** Why the dev box never upgraded: `Upgrade` built only
  when `runMu` was free and no run was live, and an 8-slot runner always has one. Now, at the first
  check that loopd runs a newer build, the runner builds and smoke-tests it next to the old one
  while its runs go on, then claims nothing new (land included), swaps once the live runs and
  their cleanup end, and drains (systemd restarts it). The wait is at most the longest live run.
  If loopd moves off that build first (a revert), the build is dropped and claims resume.
- **Lock waits.** #119 already took the verify-lock wait (up to 30 min) out of the cap. On top:
  the wait for the item's earlier run to end counts as a lock wait too, and a run that still goes
  over its cap, but would be inside it without its whole lock wait, goes back to its stage's queue
  (`run_requeued`, "back in the <stage> queue" in its thread) instead of to the user. At most
  twice per stage (#132, `pipeline.MaxLockRequeues`): the third parks the item on the runner's
  `lock_wait` infra item for the operator, so one item cannot cycle all night.
- **The upgrade hold is a runner state** (#132): a runner holding its claims for a built upgrade
  reports `upgrading` (as `draining`), so the board, the flow panel and `loop brief` show it.
  A swap that fails twice tells loopd as a build failure does, and stale `.upgrade-*` build dirs
  are swept at the first upgrade check and whenever a prepared build is dropped.

## Not done

- The runner's own verify deadline still adds at most 30 minutes of lock wait (as #119 set it):
  past that, the run fails as the runner's own error before loopd's sweep could requeue it.
- The upgrade hold is not reported to loopd as a runner state; the runner just claims nothing.
