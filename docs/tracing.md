# Run traces

A run's modal links to its traces in your own trace UI. dagweave stores no traces. It builds links from the run's namespace, name and node id, and your backend answers them. Two things must be set up, and the run modal says only that traces are off or not set up, so this page is where the rest lives.

## 1. Make Argo's workflow controller export traces

Argo ships with tracing off. Set the standard OpenTelemetry variable on the workflow controller to your collector's OTLP endpoint:

```yaml
env:
  - name: OTEL_EXPORTER_OTLP_TRACES_ENDPOINT
    value: http://otel-collector.monitoring:4318/v1/traces
```

The shared `OTEL_EXPORTER_OTLP_ENDPOINT` works too. There is no tracing key in `workflow-controller-configmap`. The connector reads whether finished workflows carry a trace id and reports that to the server. A cluster whose workflows carry none shows "Traces are turned off for this cluster" on each run.

## 2. Tell dagweave which trace UI to link to

Set the backend on the connector's `argoConnection.extraSpec` in the Helm values, then upgrade the chart:

```yaml
connector:
  argoConnection:
    extraSpec:
      traceBackend: jaeger          # or tempo
      traceBackendURL: https://jaeger.example.com
```

| Key | Meaning |
| --- | --- |
| `traceBackend` | `jaeger` or `tempo`. Leave it out for no links. The UI decides the query shape, so dagweave cannot guess it from the URL. |
| `traceBackendURL` | The root of the UI. For Jaeger, the Jaeger UI root. For Tempo, the root of the Grafana that reads it. |
| `traceBackendDatasource` | Tempo only: the uid of the Grafana datasource that holds the traces. Without it dagweave builds no Tempo links, because Grafana Explore would run the query against the organisation's default datasource. |

Jaeger links open its search page. Tempo links open Grafana Explore with a TraceQL query. A run whose connector reported the workflow's trace id opens that trace directly. Every other run, and every per-node link, is a search over the span attributes Argo sets (`name`, `namespace` and `node_id`).

To point links at another backend, write the templates yourself under the same `extraSpec`. `traceURLTemplate` links a node and may use `{namespace}`, `{name}` and `{nodeId}`. `workflowTraceURLTemplate` links the whole run and takes `{namespace}` and `{name}` only. A template you write wins over one derived from `traceBackend`. The connector chart's README has the full examples.

## Checking it

Run a workflow after both steps. The run modal shows no trace note once links exist. If it still says traces are turned off, the controller's variable is not set or the collector refuses the export. If it says traces are not set up, the connection names no backend, or a Tempo connection has no `traceBackendDatasource`.
