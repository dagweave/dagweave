-- sources.secret_ref held a k8s Secret name and nothing ever resolved it. The
-- connector finds a source's Secret by the operator-applied label
-- sources.connector.dagweave.io/id, requiring exactly one match, and dagweave only
-- ever sends it a SourceRef of source id + type — there is no field on the wire to
-- carry a name. This one is worse than the config 0060 took. That was inert and
-- looked it; a Secret name sitting on a source reads as the choice of which
-- credential gets used, and dagweave can neither verify it nor notice when the
-- operator labels a different Secret.
ALTER TABLE sources DROP COLUMN secret_ref;
