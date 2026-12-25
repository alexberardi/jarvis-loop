# Verify plays the changed screens' Maestro flows; regression plays them all

2026-12-25, #186.

**Problem.** The mbp's iOS verify step played every Maestro flow (34-35) on each mobile build. On
#173 (one app.json string and a notice) it ran into the run's time cap twice, before and after #177
doubled the cap for emulator/macOS items; each time an operator infra item was filed and the item
parked.

**Decision.** Verify steps get the change's paths in a file, `$LOOP_CHANGED` (one per line, a
rename's old path too). `loop-runner maestro-filter` turns them and the mobile repo's
`.maestro/COVERAGE.md` into a `scripts/e2e --filter`: the flows of the changed screens'
`flow` rows, the top-level flows the change edits, and a smoke flow (`nav-tabs`). Only docs
(`*.md`, `docs/`), assets (`assets/`, `screenshots/`, root `*.png`), notices, `app.json` and tests
get smoke only. Any other change outside the mapped screens and the top-level flows makes it print
nothing, so the whole suite runs: a `src/` file outside `src/screens/<Dir>/<Screen>`, a screen no
row names, a subflow, `.maestro/COVERAGE.md` itself, the app root (`App.tsx`, `index.ts`,
`metro.config.js`), native code and config plugins (`modules/`, `native/`, `plugins/`,
`targets/`), `package.json`, or an unreadable file. The step line is the runner's config
(`docs/runbooks/mac-runner.md`); the regression run keeps the whole suite.

**Not chosen: a verify budget apart from the build's.** The runner's kill, verify's deadline and
loopd's sweep go by one number; a second budget would move the overrun into loopd's sweep.

**Risk.** A flow that exercises a screen its COVERAGE.md row does not name is missed by verify
until the regression run; keeping COVERAGE.md current (the coverage gate, #148) is what keeps the
filter honest.
