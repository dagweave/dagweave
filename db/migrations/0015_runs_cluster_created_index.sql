-- ClusterPodWait asks how long pods waited on one cluster among runs created
-- since a cutoff, and unlike the two questions 0003 indexed it must see FINISHED
-- runs: a wait can only be measured after the container started, and excluding
-- terminal runs would leave an idle cluster with no answer at all, which is the
-- gap ADR 0011 section 6 recorded and ADR 0034 closes. idx_runs_live_cluster is
-- partial on live runs, so it cannot serve this one at all.
--
-- created_at trails the cluster columns because the cutoff is a range and the two
-- before it are equality. No IF NOT EXISTS: 0001 was the last migration allowed
-- one. See ADR 0009, which also rules out CONCURRENTLY here.
CREATE INDEX idx_runs_cluster_created
    ON runs (connector_id, argo_instance_id, created_at);
