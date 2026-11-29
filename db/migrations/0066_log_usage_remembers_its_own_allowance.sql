-- The allowance a closed month was billed against used to be read at sweep time,
-- off the plan as it stands when the biller runs rather than as it stood during
-- the month being priced. This column records it while the month is still open,
-- so the row carries both halves of its own arithmetic. Whole decimal GB, the
-- unit the catalog and the invoice both use; -1 is the uncapped sentinel and is a
-- real value, which is why absence is NULL rather than a number. Nullable because
-- a row written before this column has none to give, and the biller reads the
-- engine for those. See docs/adr/0224-the-allowance-that-outlived-its-month.md.
ALTER TABLE log_usage ADD COLUMN IF NOT EXISTS included_gb INT;
