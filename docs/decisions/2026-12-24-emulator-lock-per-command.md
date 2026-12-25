# The emulator is locked per harness command, not per run (#145)

**Measured 2026-12-25 ~01:40 ET:** six phone items (tagged `emulator`) and a review waited while
only two ran, one per emulator machine, with six free slots on the dev box. A run held its
runner's emulator (the per-runner `emulator: 1` limit, #205) for its whole 30–60 minutes, though
the agent drives the emulator only for a few minutes of harness flows (`scripts/e2e mobile`,
`scripts/mobile-shot`, each of which boots a disposable AVD and kills it on exit).

## Decision

- **Claim:** emulator items are claimed whenever a slot is free. `DefaultControl` has no
  `emulator` limit, and migration 0049 removes a stored `emulator: 1` (the old default); another
  value the user set stays and still works as a per-runner cap, and so does `emulator_total`. The
  runner still needs the `emulator` capability.
- **Lock:** each runner has one emulator lock file, beside its verify lock
  (`emulator.lock` in the verify lock's directory, so a sandbox's runner has its own). In an
  emulator item's harness session, every `run` and `up` takes it for the length of that command
  (`holdEmulator`); `up` releases it once up's own command ends (the keeper it leaves is the stack,
  not the emulator). There is no command matching: a `run` of only Jest through the harness queues
  as well. That is the simple rule; agents are told to keep emulator work in the harness and the
  rest (Jest, typecheck) in their own sandbox.
- **Verify and regression** take it too, after the verify lock, when the item (or the suite:
  `SuiteResources`) needs the emulator. A harness command takes only the emulator lock, so the order
  verify lock → emulator lock has no cycle.
- **Waits** count as lock wait (`lockWaiting`, `Activity.LockWaitS`), which loopd adds to the
  run's cap (#119, capped by `MaxLockWaitAllowance`). A withdrawn client or a session that ends
  gives up the wait.
- **Shown:** while a harness command waits, the agent heartbeat's note and activity step say
  "waiting for the emulator"; verify's wait says it the same way.
- **Untouched:** the user's emulator (`user_emulator`) stays in the guard's words and `adb` stays
  denied; nothing here names a serial.

## Not covered

`mobile-shot --keep` leaves an emulator running after the lock is released; the brief tells
agents not to use it. Several mobile runs on one machine now overlap their Jest and typecheck;
the memory caps (#205) bound that.
