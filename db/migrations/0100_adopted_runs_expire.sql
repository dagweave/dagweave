-- Adopted runs are deleted once past retention (store.AdoptedRunPruner): successful
-- ones after 7 days, failed ones after 30. The sweep asks by age across every
-- owner, and idx_runs_adopted leads with owner_id, so it gets an index of its own
-- rather than a scan of the whole table every hour.
CREATE INDEX idx_runs_adopted_created
    ON runs (created_at)
    WHERE adopted;
