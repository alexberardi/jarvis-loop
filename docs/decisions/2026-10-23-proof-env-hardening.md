# A proof waits for the merge on main, builds a python venv, and knows a broken toolchain

2026-10-23 · item #532. Five spurious reopens in ~26h, each closed not reproducible: #504 (the
proof ran a minute after the merge against a view of main without it), #515, #527 (`python -m
pytest` collected nothing on the devbox — 8 import errors in 0.05s — right after a merge the review
had green at the same head), #510 (`mise exec go@1.27 -- go test -c` toolchain trouble), and the
mbp's `go: no such tool "vet"` reopens of #292/#443/#444. All three causes are the runner's
environment, not the change's. Extends [2026-10-19-proof-setup.md](2026-10-19-proof-setup.md) and
[2026-10-22-proof-env.md](2026-10-22-proof-env.md). Enforced by `TestProofWaitsForTheMergeSHA`,
`TestProofBuildsAVenvForAPythonCommand` and `TestEnvFailure` (`internal/runner/proof_test.go`) and
the `proof-toolchain-error` scenario.

- **A command check runs only once the fetched main has the item's merge commit** (`git merge-base
  --is-ancestor` in the mirror after the fetch, as deploy's `buildContains`). Until then the check
  is not run and not reported — it stays pending, exactly as for a missing fence, and the next
  pass (`ProofEvery`) retries. Chosen over reporting an error so a short replication lag leaves no
  noise on the item.
- **The runner builds a `.venv` for a python command when the repo's setup made none**: when the
  command names `python`/`pytest`/`pip`, the checkout has no `.venv/bin` after setup, and the repo
  has something to install (`pyproject.toml`, editable with its `dev` extra, else
  `requirements*.txt`). Appended to the check's `setup.log`; a failure is a setup failure
  (`CheckError`, never a strike). This reverses 2026-10-22's "the runner does not build venvs
  itself": proof commands written by the orchestrator kept assuming an environment the device
  repos' setups do not make, and each miss cost a reopen.
- **`envFailure` knows a broken toolchain and a collection failure**: besides exit 127 and
  `[setup failed]`, now `no such tool`, `cannot find GOROOT`, `mise ERROR`, pytest's `ImportError
  while importing test module` and `error(s) during collection`, and an errors-only pytest summary
  (`N errors in …`, nothing passed or failed) from a run under one second. All are `CheckError`:
  recorded on the item, never counted toward the reopen. **`[build failed]` still strikes**, and so
  does any fast failure without one of these signatures: the merged change may be exactly what the
  command tests for (2026-10-19 stands).

## Addendum 2026-10-24: a runner checks its own Go (#591)

`envFailure` keeps a broken toolchain from striking, but the mbp still ran every due Go proof,
overwrote its evidence with "could not run: go: no such tool" each pass, and errored any Go verify
it claimed. Now the runner checks its Go (`internal/runner/toolchain.go`): `go tool vet -h`
(`go test` runs vet), fenced in the agent's environment as proofs run, judged by `envFailure`
(exit 127, `no such tool`, no GOROOT, `mise ERROR`; vet's own usage exit is a working Go). It
checks lazily, on the first proof pass or claim and again at most every `GoToolchainEvery` (an
hour), and warns once when Go breaks. While it is broken:

- **`CheckProofs` skips a command check that runs go** (`runsGo`: `go <word>` at a command
  boundary, whatever the repo): not run, not reported, so it stays pending for a healthy runner,
  like the missing-fence path. Its other checks run.
- **A claim outside land names no Go repo** (`claimRepos`): one whose base has a `go.mod` in the
  runner's mirror, or whose prepare, setup or verify commands run go. Filtering the claim's repos
  (#467's `repos`) is the least invasive way: loopd gives the work to another runner, and builds,
  reviews and triage (which run go too) are covered with verify. A land claim is unfiltered (it
  runs no go). With no repo left, the runner claims only plan and orchestrate turns.

Not chosen: retrying on another runner (a `CheckError` already leaves the check pending, and a
healthy runner passes it), or marking the runner unhealthy in loopd (a server change for what the
runner can decide alone). Reporting the runner's build revision in `loop runners` was left out:
it touches loopd's runner table and the board, more than this item.
Enforced by `TestGoBrokenRunnerLeavesGoProofs`, `TestGoBrokenRunnerClaimsNoGoRepoWork`,
`TestProbeGo` and the `proof-go-broken` scenario.

**#239 (2026-12-28): a jarvis package's deps.** jarvis-cmd-* packages have no pyproject or
requirements: their deps live in `jarvis_package.yaml` (or `jarvis_command.yaml`), so the proof
venv was never built and `python -m pytest` ran on mise's python (`No module named httpx`). Such a
checkout now gets the venv (when setup made none), then what the packages' own CLAUDE.md test setup
installs (pytest, jarvis-command-sdk, jarvis-developer-toolkit), then the manifest's `packages` by
jdt's `_install_manifest_deps` rules, read with the toolkit's pyyaml. That runs even in a venv the
repo's setup made (pip installs are idempotent), and a pip failure is a setup failure (jdt's own
swallows it). Not chosen: calling `jdt test --install-deps` (it runs the tests too and hides pip
errors), or a YAML parser in Go (a new dependency for one list). Enforced by
`TestProofInstallsAJarvisPackagesManifestDeps`.

**#271 (2026-12-28): Node deps.** A command proof `cd web/admin && npx vitest run …` ran in a fresh
checkout with no `node_modules`, so vite could not load its config and vitest exited 1 in 0s (false
reopen #270). A proof command that names npm, npx, vitest or jest now gets `npm ci` (`npm install`
without a lockfile) first, in the checkout root and in each relative `cd` target inside the checkout
that has a `package.json` and no `node_modules`, under the mise node the repo's setup runs npm under
when it has one; logged to setup.log, and a failure is a setup failure. As a backstop, a run whose
output says vite `failed to load config from` with `Cannot find package '` is an environment
failure (errors, never strikes); a bare `Cannot find module` is not one (a test's own import can
print it). Not chosen: a per-repo proof setup list in runner.json (more config for the one case the
cd rule covers). Not followed: subshells and `npm --prefix`. Enforced by
`TestProofInstallsNodeDepsForANodeCommand`, `TestNodeProofDirs` and `TestEnvFailure`.
