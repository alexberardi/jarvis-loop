# The pytest verify's re-run rounds load this with -p (docs/decisions/2026-12-23-pytest-regressions-verify.md):
# the whole suite is collected as in round 1 and deselected down to the ids in LOOP_PYTEST_IDS, since
# ids given as arguments change the collection and import order, and an id pytest cannot collect is
# a usage error (exit 4) for the whole run (#55).
import os


def pytest_collection_modifyitems(config, items):
    path = os.environ.get("LOOP_PYTEST_IDS")
    if not path:
        return
    with open(path) as f:
        want = set(f.read().split("\n")) - {""}
    keep, drop = [], []
    for it in items:
        ids = (it.nodeid, config.cwd_relative_nodeid(it.nodeid))
        (keep if any(i in want or i.split("::", 1)[0] in want for i in ids) else drop).append(it)
    if drop:
        config.hook.pytest_deselected(items=drop)
    items[:] = keep
