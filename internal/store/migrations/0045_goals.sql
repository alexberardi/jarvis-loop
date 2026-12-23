-- Goals (docs/decisions/2026-12-23-goals-and-scenarios.md): a feature plus its acceptance
-- scenarios, drafted by the planning agents and approved by the user. scenarios is the ordered
-- list as JSON (pipeline.Scenario); it is rewritten whole on each change. user_edited: the user
-- changed the list by hand, so agents' drafts no longer replace it.
CREATE TABLE goals (
    feature     TEXT    PRIMARY KEY,
    title       TEXT    NOT NULL,
    status      TEXT    NOT NULL,
    plan_id     INTEGER NOT NULL DEFAULT 0,
    scenarios   TEXT    NOT NULL DEFAULT '[]',
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    approved_at INTEGER,
    approved_by TEXT    NOT NULL DEFAULT '',
    user_edited INTEGER NOT NULL DEFAULT 0
);
