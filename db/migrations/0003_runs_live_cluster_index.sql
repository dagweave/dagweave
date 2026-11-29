-- The cluster picker asks two questions per served instance every time it opens,
-- CountRunsOnCluster and the unschedulable count behind
-- docs/adr/0011-how-busy-a-cluster-is.md, and both are over live runs only.
-- Partial on the phase predicate they share, so neither sweeps the finished runs,
-- which are nearly all of them and grow for ever.
--
-- No IF NOT EXISTS: 0001 was the last migration allowed one. See ADR 0009.
CREATE INDEX idx_runs_live_cluster
    ON runs (connector_id, argo_instance_id)
    WHERE upper(phase) NOT IN ('SUCCEEDED', 'FAILED', 'ERROR', 'QUEUED');
