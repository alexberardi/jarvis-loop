# The runner's Python preflight (2026-12-19)

Item #6.

**Seen:** on the devbox, the setup of jarvis-device-reolink (#5),
`/home/alex/.local/share/mise/installs/python/3.11.16/bin/python3.11 -m venv .venv && ...`, failed
with `No module named venv`: that mise install lacks `lib/python3.11/venv`. Every Python package repo
the devbox serves would fail its item in setup the same way.

## Decision

- Each interpreter that a repo's prepare or setup lines make a venv with (`<python> -m venv`,
  `venvPythons`, `internal/runner/toolchain.go`) gets its own health, probed like Go's (`recheck`):
  `<python> -c 'import venv, ensurepip'` through the setup fence, at most once an hour. The runner
  logs one WARN when it breaks (`python toolchain broken (<python>)`) and one INFO when it is mended.
  `ensurepip` is in the probe because a Debian-style python without it fails `-m venv` as well.
- While a python is broken, a claim outside land names none of the repos that use it, the same
  rule as Go. With no repo left, the runner takes only plan and orchestrate turns. Other repos are
  unaffected.
- A probe exits non-zero: the problem is the last line of its output. Anything else (the fence
  missing, for example) counts as working, as for Go.
- Out of scope: `uv venv` and other venv tools, and the proofs' bare `python3 -m venv`
  (`buildProofVenv`), whose failure envFailure already keeps from striking. The report goes only to
  the runner's log, as for #3.

## Tests

`TestVenvPythons`, `TestPythonBrokenRunnerClaimsNoRepoUsingIt` (drops only the repo using it; land
unaffected; one probe and one WARN an hour; comes back once mended), `TestProbePython` (real probe
under the fence), scenario `100-python-broken`.
