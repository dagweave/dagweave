-- sources.config held host/port/database/tables/bucket/prefix/region, and nothing
-- ever read them: the connector takes the whole connection out of the k8s Secret
-- sources.secret_ref names, and dagweave only ever sends it a SourceRef of source
-- id + type. A copy nobody reads is a copy that drifts, and this one already had —
-- the connector wants a single 'table' and this offered a 'tables' list.
ALTER TABLE sources DROP COLUMN config;
