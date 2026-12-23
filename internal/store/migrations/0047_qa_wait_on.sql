-- QA retry (#53): the item whose landing (done) puts a qa item back in the QA queue once, after
-- its QA failed on the setup that item fixes (0: none).
ALTER TABLE items ADD COLUMN qa_wait_on INTEGER NOT NULL DEFAULT 0;
