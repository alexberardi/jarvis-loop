# Every run has a memory cap (2026-12-23)

**Asked (#58):** #35's QA run ran jarvis-node-setup's pytest from its own Bash; it grew to 17 GB of
the dev box's 30 GB, Claude Code reaped background shells and the user's browser crashed. The dev
box is the user's desktop: a run must never be able to do that.

## Decision

- **What is capped:** each agent session (claude, and qwen's OpenCode) and each fenced command
  (setup, prepare, cleanup, verify steps and their pytest and pipeline rounds, proofs, the overnight
  regression, the harness's fences), each with its own limit. The 17 GB came from a grandchild of
  claude, so capping only the fence would have missed it.
- **Superseded defaults (2026-12-24, [decision](2026-12-24-runner-self-care.md)):** both caps are
  now sized from the machine's RAM when runner.json names none; the 25% and 16G below were the
  first defaults.
- **How much:** `memory_max` in runner.json: a size (`"8G"`), a percentage of RAM (`"25%"`) or
  `"off"`. Default 25% of RAM. It is read per command, so a reload applies it. The limit is **per
  command**, as the ask words it: a QA session and the harness fences under it are separate scopes,
  and slots run in parallel, so a runner's total can pass 25%. Lower `memory_max` on a box that runs
  several slots.
- **A second, larger cap for app builds (#95):** `harness_memory_max` (same forms, default 16G, the user's pick,
  never below `memory_max`, off when `memory_max` is off; set to `off` itself, it leaves those
  commands with no cap at all even while `memory_max` is on) caps the harness's fences and the verify
  steps, the commands that build apps. An Android JS bundle plus Gradle (its daemon, the Kotlin
  daemon, Metro, aapt2) peaked past 25% of the dev box's 30 GB four times, even with lower Gradle
  and Metro heaps, so no single heap flag fits it under `memory_max`. Agent sessions, proofs, the
  regression and the second opinions stay at `memory_max`. The caps are still per command: a slot
  building Android at 16 GiB beside another at 25% is ~24 GiB of the dev box's 30.
- **Linux:** `systemd-run --user --scope -p MemoryMax=<n> -p MemorySwapMax=0 -p OOMPolicy=continue`
  around the command: the kernel kills inside the scope at the limit, the biggest process first,
  and `continue` keeps the rest (claude above a killed pytest, and the wrapper shell that writes
  the scope's `oom_kill` and `memory.peak` for the runner). The runner probes `systemd-run --user`
  once.
- **No systemd user manager (macOS, CI, a sandbox):** a shell watchdog around the command samples
  its process tree's RSS every second and kills its biggest process past the limit. It is not a
  hard cap (an allocation faster than the sample overshoots); `ulimit -v` was rejected because Go
  and V8 reserve far more address space than they use. The runner does not refuse to run without
  systemd: a watchdog is far better than nothing, and the start log says which one is active.
- **A kill is a harness error, never a verdict:** the error says `out of memory: <step> peaked at
  <peak> (limit <n>)`.
  - Verify step or round: the step's `Err`, the existing verify-harness-error path (the build is
    told, and the orchestrator's verify re-run is once per head). It is not compared with the base.
  - Agent session (or a harness command under it): the run fails with that error **whatever
    result.json says** (a QA agent whose pytest was killed may still write `reopen`). A QA run's
    failure retries once and then goes to the orchestrator before the user, as any QA run failure;
    a work stage's is a transient failure (`pipeline.ClassOOM`) that loopd retries once by itself.
- Proofs, setup and the regression run are capped too, but a kill there reads as the command's own
  failure (exit 137).

- agy's review calls are capped fenced or not (`gemini.fence: false`).

## Why #35's pytest grew

Not the verify step's rounds (`--continue-on-collection-errors`, the deselect re-run): one test
never ends. jarvis-node-setup's
`tests/test_track1_reliability.py::TestMQTTReconnect::test_start_mqtt_listener_gives_up_after_max_retries`
expects `start_mqtt_listener` to give up after 5 refused connects, but `scripts/mqtt_tts_listener.py`
now retries until shutdown; with `time.sleep` mocked the loop spins, and the `MagicMock` records
every call. Measured at jarvis-node-setup `3c40d4e` under the runner's watchdog: the whole suite
(round 1, the verify's exact flags) stalls at that test (88%) and grows ~15 MB/s until the cap
kills it (8 GiB cap: peak 8.6 GB after 12.5 min); the test alone reaches a 2 GiB cap in 40 s. So
the verify step needs no change: the cap now ends such a run as a harness error that names the
round (`<step> round <n>`), and the test (or the retry loop) is jarvis-node-setup's to fix, as its
own loop item.
