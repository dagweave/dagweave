# Upstream example corpus

The `*.yaml` files in this directory are vendored verbatim from the
[argoproj/argo-workflows](https://github.com/argoproj/argo-workflows) project's
`examples/` directory.

- Source: https://github.com/argoproj/argo-workflows
- Tag: `v3.7.15`
- Commit: `358cc3968c8f06f1be0967e41df191088db0b662`
- License: Apache License 2.0 (see the upstream `LICENSE`)

They back the decompile/compile round-trip test corpus for dagweave
(see `../../decompiler/upstream_corpus_test.go`) and are also served as canvas
examples by the API's `GET /api/examples`. Two upstream examples are
excluded because they are not Argo workflow manifests:

- `testvolume.yaml` (a `PersistentVolumeClaim`)
- `workflow-count-resourcequota.yaml` (a `ResourceQuota`)

## Examples subdirectories

The upstream `examples/` subdirectories are also vendored here, at the same
commit. Because `corpus.go` globs `*.yaml` flat, each
subdir file is prefixed with its subdir name to avoid collisions with the
top-level files (e.g. `workflow-template/dag.yaml` to `workflow-template-dag.yaml`).
Vendored subdirs and their file counts:

- `cluster-workflow-template/`: 5 files
- `container-set-template/`: 5 files
- `workflow-template/`: 8 files
- `workflow-event-binding/`: 2 files (only the `WorkflowTemplate` manifests)

Excluded from the subdirectories because they are not Argo workflow manifests:

- `configmaps/simple-parameters-configmap.yaml` (a `ConfigMap`)
- `example-golang/main.go` (Go source, not YAML)
- `workflow-event-binding/event-consumer-workfloweventbinding.yaml` (a `WorkflowEventBinding`)
- `workflow-event-binding/github-path-filter-workfloweventbinding.yaml` (a `WorkflowEventBinding`)

## Five files from a later tag

These five come from `v4.1.0` instead of `v3.7.15`, because nothing at the older
tag uses the fields Argo 4.1 added:

- `pod-resources.yaml`: `spec.podResources`
- `pod-resources-template-override.yaml`: a template-level `podResources`
- `workflow-level-executor-plugin.yaml`: `spec.executorPlugins`
- `resource-claims.yaml`: `spec.resourceClaims`
- `resource-claims-template-override.yaml`: a template-level `resourceClaims`

go.mod pins `argo-workflows/v4` at v4.1.0, so a plain decode holds all
five, but the compiler rebuilds the manifest from the IR. `podResources` and
`resourceClaims` are modelled there and re-emitted from it; `executorPlugins`
is not, and rides the verbatim rescue in `decompiler/extras.go`.

Copyright the Argo Project authors. Licensed under Apache-2.0.
