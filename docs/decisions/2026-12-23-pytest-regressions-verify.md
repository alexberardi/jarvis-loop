# Pytest verify: the runner judges regressions, not a comm script (2026-12-23)

Item #35. jarvis-node-setup's verify step `pytest (regressions only: main has ~190 failing tests)`
was a bash line in runner.json: run the suite, re-run the failures on the PR and on main, and `comm`
the lists. #31 (one `show_when` line) failed it twice with 7 "regressions" it did not cause:

- 6 in `tests/test_ha_training_data.py` fail on main too. `comm` got unsorted lists (`comm: file 1
  is not in sorted order`), so its set difference was wrong.
- `test_voice_listener_filters::test_asterisk_sad_noises` is order-dependent: it errors in the PR's
  runs and passed in main's subset run.
- main's run of the 241 failures (171 failed, 1 passed, 41 errors, 213 tests) looked collapsed, but
  it ran only the tests that had failed on the PR, so most failing is expected. 28 ids were not run
  on main: new tests, or ones main does not have.

## Decision

- **A `pytest` step kind** (`VerifyStep.Pytest`, `"pytest": {}`, `internal/runner/pytestverify.go`),
  built the way the pipeline step is (`2026-10-21-pipeline-verify-flakes.md`). The step's `run` is
  the pytest command (default `python3 -m pytest`, e.g. `.venv/bin/pytest`). The runner adds
  `-p no:cacheprovider -q -rfEp --continue-on-collection-errors`, and reads the short test summary
  (`PASSED`/`FAILED`/`ERROR` lines) into Go sets. No `comm`, so no sort order or locale to get
  wrong. **A round over some ids never passes them as arguments** (#55): it collects the whole
  suite, as round 1 does, and a small plugin the runner embeds (`loop_pytest_select.py`, loaded
  with `-p loop_pytest_select` from a temp dir put first on `PYTHONPATH`) deselects everything not
  in the ids file `LOOP_PYTEST_IDS` names (a test id, or its file). Ids as arguments broke #31's
  round 2 on jarvis-node-setup with exit 4 in two ways: a directory id from a conftest that fails
  to import makes pytest load that conftest at startup, and a subset of files changes the import
  order some test modules depend on, so pytest "found no collectors" for them. Whole-suite
  collection costs a few seconds per round. A round whose ids are all absent (pytest's exit 5 after
  deselecting) is an empty outcome. The rounds:
  1. the change, the whole suite: the **candidates** failed or errored;
  2. the change, the candidates: one that passes now is **flaky**;
  3. the base (a fresh checkout, as the pipeline step's), the rest. An id the base does not have
     is simply not selected. One failing on the base (or in a file that fails to collect there) is
     **known**. One passing there, or that the base does not have (a new test), is a **suspect**;
  4. each suspect **alone**, on the change and then on the base. One that passes alone on the
     change is order-dependent (flaky). One that fails alone on the base is known. The rest are
     **regressions**. With more than 20 suspects, none is re-run alone, and they all count.
- **A harness error is the step's error, not a baseline.** Any round where pytest exits other than
  0 or 1 (2 interrupted, 3 internal error, 4 usage error, 5 no tests, except a deselecting round's)
  fails the step with `failed
  (pytest exited 4 on the base's round 3 (usage error), so it is no result)`. So does a round that
  exits 1 and lists no failed test. Nothing is counted as a regression then. The ask's "a base run
  that barely passes" is not the test: main's re-run fails mostly *by design*, because it runs only
  the PR's failures. A wholesale collapse (conftest import error, bad flags) shows as one of those
  exits, and an id main does not have is a new test, not a pass.
- The step skips basecheck (`verify.go`), as the pipeline step does: it compares with the base
  itself.

## For the user

Switch jarvis-node-setup's step in runner.json, after this deploys, to:

```json
{"name": "pytest (regressions only)", "pytest": {}, "run": ".venv/bin/pytest", "timeout": "40m"}
```

(the `run` is whatever the old script called pytest with, minus its own flags). Then re-run #31's
verify: expect no regressions, or only `test_asterisk_sad_noises` if it really fails alone on main.
Until then, the stopgap in the old script is `LC_ALL=C sort -u` on both lists before `comm`.
