# The Android emulator does not boot in the agent sandbox on a Mac

2026-12-23 · item #36, after jarvis-server #20 could not boot any AVD on the mini.

## What happens

qemu (`qemu-system-aarch64-headless`, which `emulator` starts) sets its cache line sizes in a
static initializer, `init_cache_info` in `util/cacheinfo.c`, before `main`. On macOS it asks
`sysctlbyname("hw.cachelinesize")` first and reads the `ctr_el0` register only when that fails.
XNU traps an EL0 read of `ctr_el0`, so qemu dies with SIGILL (`mrs x9, ctr_el0`, `0xd53b0029`)
whatever `-gpu` or `-accel` is set to.

Claude Code's macOS seatbelt profile, built into the `claude` binary, denies `sysctl-read` except
for a list of names. That list has `hw.cachelinesize_compat` but not `hw.cachelinesize`. So every
Bash command the agent runs on a Mac makes the sysctl fail, and qemu falls through to the trap.

Checked on the mini under Claude Code 2.1.292, in a build agent's Bash (`agent-sandbox-sysctl.txt`
on the PR): `sysctlbyname("hw.cachelinesize")` returns -1, `hw.cachelinesize_compat` returns 128, and
a three-line C program that only runs `mrs x, ctr_el0` exits with 132 (SIGILL). Outside the
sandbox the same AVD boots (#20's own evidence).

## What we do

- **We do not loosen the agent sandbox.** Claude Code's sandbox settings have no sysctl setting;
  the only escape is `excludedCommands`, which `2026-10-15-runner-choices.md` rules out. Nobody
  should add `emulator` or `qemu-*` to it to make this go away.
- **The emulator boots through the runner on a Mac too**, by the routes of
  `2026-10-23-emulator-claims.md`: `loop-harness` (route A) or a runner verify step (route B). The
  runner's macOS fence (`fence_sbpl.go`) is `(allow default)` with no sysctl rule, so qemu's
  sysctl succeeds there; `TestSBPLProfileAllowsSysctl` keeps it that way.
- **The brief says so.** On a Mac runner, an item that needs `emulator` or `macos` is told not to
  boot the emulator in its own Bash, and why (#20 was a `macos` item, so the emulator note, which
  only `emulator` items get, never reached it).
- **`loop-guard` refuses `emulator` and `qemu-system-*`**, as it refuses `adb`, with the reason:
  a direct launch fails in the agent's Bash on every runner (no `/dev/kvm` on Linux, this SIGILL
  on a Mac). The broker applies the same guard to `loop-harness run`, so a direct launch is refused
  there too; the emulator boots from the repo's harness scripts (`loop-harness up`, or
  `loop-harness run '<harness script>'`), which start it inside the fence, or from a verify step.
  The refusal says so instead of leaving the agent with a crash dump.

## Not done here

- Booting an AVD through `loop-harness` or a verify step on the mini: that needs jarvis-server's
  harness or verify step in the mini's `runner.json`, which is the user's config.
- Telling Claude Code upstream that `hw.cachelinesize` is missing from its allow list (the user's
  call).
