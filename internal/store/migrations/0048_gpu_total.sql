-- gpu is the house's one live model, not each runner's own (#132,
-- docs/decisions/2026-12-24-runner-self-care.md): a control row with no gpu_total gets the default
-- of 2, so a second GPU runner does not double the load on it. A gpu_total already set stays.
UPDATE control SET limits = json_set(limits, '$.gpu_total', 2)
WHERE json_extract(limits, '$.gpu_total') IS NULL;
