-- The orchestrator's retry on another runner (docs/decisions/2026-12-18-orchestrator-tools.md): the
-- runner the item's next claim skips, until its next advance.
ALTER TABLE items ADD COLUMN avoid_runner TEXT NOT NULL DEFAULT '';
