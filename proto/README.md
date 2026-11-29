# Connector contract protos (vendored copy)

The `.proto` files under `dagweave/connector/v1/` define the ConnectRPC contract
between the in-cluster **connector** and this **dagweave** backend. The connector
is always the client: it dials dagweave outbound, and dagweave hosts the server
side.

**Canonical source:** the connector repo owns these files, at
`dagweave/connector` under `proto/dagweave/connector/v1/`. The copies here are
verbatim. The Go bindings dagweave serves come from the connector module itself,
because the server can run the connector in-process and two copies of the same
generated files would both register `dagweave/connector/v1/*.proto` and panic at
start. When the contract changes, edit it in the connector repo first, then re-copy
here, move the `github.com/dagweave/connector` require in `go.mod` to that commit,
and move `CONNECTOR_REF` in the Makefile to it, all in one commit.

`make proto-drift` diffs this copy against the connector's protos at the commit
`CONNECTOR_REF` names and fails on any difference. It reads that commit out of a
connector clone's history, so the clone's working tree does not matter. The clone is
the `connector` directory beside this repo's main checkout by default, or
`CONNECTOR_DIR=<path>`, and the script fetches the commit when the clone has not
seen it yet. A missing clone is an error, not a skip. If your connector edits are
not committed yet, which is the middle of the copy-back above,
`PROTO_DRIFT_ALLOW_DIRTY=1 make proto-drift` diffs against the working tree instead.

`make check` and the workflows in `.github/workflows` do not run it. The connector's
CI has a checkout of both repos, so the gate lives there: its `build.yml` runs
`make proto-drift` against a clone of this repo. Setting
`PROTO_DRIFT_GATED_BY_CONNECTOR_CI=1` makes the target print where the gate is
instead of diffing.

That job reads this repo's `main`, so a coordinated proto change merges here first and
in the connector second. Merging the connector's half first turns its run red until
this side lands.

The Go messages are imported from `github.com/dagweave/connector/gen/dagweave/connector/v1`
and the handlers from its `connectorv1connect` package.
