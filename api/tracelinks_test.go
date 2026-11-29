package api

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"connectrpc.com/connect"
	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// fillTrace finishes a template the way the two real callers do: runTraceLinks
// query-escapes the namespace and name when it serves the run, and the browser
// query-escapes the node id per row.
func fillTrace(tmpl, namespace, name, nodeID string) string {
	return strings.NewReplacer(
		"{namespace}", url.QueryEscape(namespace),
		"{name}", url.QueryEscape(name),
		"{nodeId}", url.QueryEscape(nodeID),
	).Replace(tmpl)
}

// jaegerTags pulls the tag filter back out of a finished Jaeger search URL and
// parses it, which checks the whole encoding chain at once: if any of it is
// wrong the JSON does not come back.
func jaegerTags(t *testing.T, raw string) map[string]string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("finished URL does not parse: %v\n%s", err, raw)
	}
	var tags map[string]string
	if err := json.Unmarshal([]byte(u.Query().Get("tags")), &tags); err != nil {
		t.Fatalf("Jaeger's tags parameter is not the JSON object Jaeger expects: %v\n%s", err, u.Query().Get("tags"))
	}
	return tags
}

// traceQLOf pulls the TraceQL back out of a finished Grafana Explore URL,
// through the panes parameter and the query object inside it.
func traceQLOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("finished URL does not parse: %v\n%s", err, raw)
	}
	var panes map[string]struct {
		Datasource string `json:"datasource"`
		Queries    []struct {
			Query     string `json:"query"`
			QueryType string `json:"queryType"`
		} `json:"queries"`
	}
	if err := json.Unmarshal([]byte(u.Query().Get("panes")), &panes); err != nil {
		t.Fatalf("Grafana's panes parameter is not JSON: %v\n%s", err, u.Query().Get("panes"))
	}
	pane, ok := panes["argo"]
	if !ok || len(pane.Queries) != 1 {
		t.Fatalf("panes does not hold one query: %+v", panes)
	}
	if pane.Queries[0].QueryType != "traceql" {
		t.Fatalf("queryType = %q, want traceql", pane.Queries[0].QueryType)
	}
	return pane.Queries[0].Query
}

// TestTraceLinksJaegerShape pins the Jaeger search dagweave writes from a named
// backend. The attribute names are Argo's: node_id, name and
// namespace, as v4.1.0 stamps them. Spell one differently and the link
// still opens, still looks fine, and returns nothing.
func TestTraceLinksJaegerShape(t *testing.T) {
	node, run := traceQueryTemplates(store.ServedInstance{
		TraceBackendURL: "https://jaeger.example.com/",
		TraceBackend:    store.TraceBackendJaeger,
	})
	if node == "" || run == "" {
		t.Fatalf("a named Jaeger backend built no links: node=%q run=%q", node, run)
	}

	for _, tmpl := range []string{node, run} {
		u, err := url.Parse(tmpl)
		if err != nil {
			t.Fatalf("template does not parse: %v", err)
		}
		if u.Host != "jaeger.example.com" || u.Path != "/search" {
			t.Errorf("Jaeger search is at %s%s, want jaeger.example.com/search", u.Host, u.Path)
		}
		// Jaeger will not search at all without a service to search in.
		if got := u.Query().Get("service"); got != "workflows-controller" {
			t.Errorf("service = %q, want workflows-controller: the controller emits both spans, argoexec neither", got)
		}
	}

	wantRun := map[string]string{"name": "hello-world-abc12", "namespace": "argo"}
	if got := jaegerTags(t, fillTrace(run, "argo", "hello-world-abc12", "")); !sameTags(got, wantRun) {
		t.Errorf("whole-run tags = %v, want %v", got, wantRun)
	}
	wantNode := map[string]string{
		"node_id":   "hello-world-abc12-3092374",
		"name":      "hello-world-abc12",
		"namespace": "argo",
	}
	got := jaegerTags(t, fillTrace(node, "argo", "hello-world-abc12", "hello-world-abc12-3092374"))
	if !sameTags(got, wantNode) {
		t.Errorf("per-node tags = %v, want %v: Argo stamps node_id, and nodeId or nodeID match no span", got, wantNode)
	}
}

// TestTraceLinksTempoShape pins the Grafana Explore URL and the TraceQL inside
// it. Every term is span-scoped because Argo calls two of its attributes `name`
// and `namespace`, and bare `name` in TraceQL is the span's own name.
func TestTraceLinksTempoShape(t *testing.T) {
	node, run := traceQueryTemplates(store.ServedInstance{
		TraceBackendURL:        "https://grafana.example.com",
		TraceBackend:           store.TraceBackendTempo,
		TraceBackendDatasource: "tempo-prod",
	})
	if node == "" || run == "" {
		t.Fatalf("a named Tempo backend built no links: node=%q run=%q", node, run)
	}

	for _, tmpl := range []string{node, run} {
		u, err := url.Parse(tmpl)
		if err != nil {
			t.Fatalf("template does not parse: %v", err)
		}
		if u.Host != "grafana.example.com" || u.Path != "/explore" {
			t.Errorf("Explore is at %s%s, want grafana.example.com/explore", u.Host, u.Path)
		}
		// TraceQL joins terms with &&, which is two parameter separators raw.
		if strings.Contains(tmpl, "&&") {
			t.Errorf("TraceQL's && reached the URL unescaped, so everything after it parses as separate parameters:\n%s", tmpl)
		}
	}

	wantRun := `{span.name="hello-world-abc12"&&span.namespace="argo"}`
	if got := traceQLOf(t, fillTrace(run, "argo", "hello-world-abc12", "")); got != wantRun {
		t.Errorf("whole-run TraceQL =\n%s\nwant\n%s", got, wantRun)
	}
	wantNode := `{span.node_id="hello-world-abc12-3092374"&&span.name="hello-world-abc12"&&span.namespace="argo"}`
	if got := traceQLOf(t, fillTrace(node, "argo", "hello-world-abc12", "hello-world-abc12-3092374")); got != wantNode {
		t.Errorf("per-node TraceQL =\n%s\nwant\n%s", got, wantNode)
	}
}

// TestTraceLinksNeedACompleteBackend covers every way the setting can be
// half-filled. Each one builds no link, because a link into a backend dagweave cannot
// address lands the reader on an empty search page.
func TestTraceLinksNeedACompleteBackend(t *testing.T) {
	for _, tc := range []struct {
		why string
		si  store.ServedInstance
	}{
		{"the default install names nothing", store.ServedInstance{}},
		{"a root with no backend named", store.ServedInstance{TraceBackendURL: "https://jaeger.example.com"}},
		{"a backend named with no root", store.ServedInstance{TraceBackend: store.TraceBackendJaeger}},
		{"a backend this build does not know", store.ServedInstance{
			TraceBackendURL: "https://x.example.com", TraceBackend: "zipkin",
		}},
		{"Tempo with no Grafana datasource to query", store.ServedInstance{
			TraceBackendURL: "https://grafana.example.com", TraceBackend: store.TraceBackendTempo,
		}},
	} {
		node, run := traceQueryTemplates(tc.si)
		if node != "" || run != "" {
			t.Errorf("%s built links anyway: node=%q run=%q", tc.why, node, run)
		}
	}
}

// TestTraceBaseURLRefusesAnythingButHTTP guards the one value here that a
// cluster supplies and a browser then follows. It is checked on the
// way in as well as by safeHref on the way out, because a scheme that executes
// on click should never be stored in the first place.
func TestTraceBaseURLRefusesAnythingButHTTP(t *testing.T) {
	hostile := []string{
		"javascript:alert(1)",
		"JaVaScRiPt:alert(1)",
		"java\tscript:alert(1)",
		" javascript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"vbscript:msgbox(1)",
		"file:///etc/passwd",
		"//evil.example.com",
		"/relative/path",
		"jaeger.example.com",
		"https://",
		"https://ok.example.com?next=https://evil.example.com",
		"https://ok.example.com#/x",
		"https://user:pass@ok.example.com",
		"",
	}
	for _, raw := range hostile {
		if got := traceBaseURL(raw); got != "" {
			t.Errorf("traceBaseURL(%q) = %q, want it refused", raw, got)
		}
		for _, backend := range []string{store.TraceBackendJaeger, store.TraceBackendTempo} {
			node, run := traceQueryTemplates(store.ServedInstance{
				TraceBackendURL: raw, TraceBackend: backend, TraceBackendDatasource: "ds",
			})
			if node != "" || run != "" {
				t.Errorf("%s root %q produced an href: node=%q run=%q", backend, raw, node, run)
			}
		}
	}

	for raw, want := range map[string]string{
		"https://jaeger.example.com":         "https://jaeger.example.com",
		"https://jaeger.example.com/":        "https://jaeger.example.com",
		"http://jaeger.example.com:16686/":   "http://jaeger.example.com:16686",
		"https://obs.example.com/grafana/":   "https://obs.example.com/grafana",
		"HTTPS://Jaeger.Example.COM/jaeger/": "https://Jaeger.Example.COM/jaeger",
	} {
		if got := traceBaseURL(raw); got != want {
			t.Errorf("traceBaseURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

// TestTraceLinksStayOnTheConfiguredOrigin fills the templates with values no
// Kubernetes object could be named. The query inside may be nonsense, but the
// link must still point where the operator said and carry no parameter dagweave did
// not write, so a bad query cannot become a redirect.
func TestTraceLinksStayOnTheConfiguredOrigin(t *testing.T) {
	for _, tc := range []struct {
		backend string
		si      store.ServedInstance
		host    string
		params  []string
	}{
		{store.TraceBackendJaeger, store.ServedInstance{
			TraceBackendURL: "https://jaeger.example.com", TraceBackend: store.TraceBackendJaeger,
		}, "jaeger.example.com", []string{"service", "lookback", "tags"}},
		{store.TraceBackendTempo, store.ServedInstance{
			TraceBackendURL: "https://grafana.example.com", TraceBackend: store.TraceBackendTempo,
			TraceBackendDatasource: "tempo-prod",
		}, "grafana.example.com", []string{"schemaVersion", "panes"}},
	} {
		node, run := traceQueryTemplates(tc.si)
		for _, tmpl := range []string{node, run} {
			raw := fillTrace(tmpl, `argo"&x=1&`, `wf" or ""="`, `n#/../../evil?a=b&c=d`)
			u, err := url.Parse(raw)
			if err != nil {
				t.Fatalf("%s: hostile values made an unparseable URL: %v\n%s", tc.backend, err, raw)
			}
			if u.Scheme != "https" || u.Host != tc.host {
				t.Errorf("%s: link moved to %s://%s, want https://%s", tc.backend, u.Scheme, u.Host, tc.host)
			}
			if u.Fragment != "" {
				t.Errorf("%s: hostile value opened a fragment %q", tc.backend, u.Fragment)
			}
			if got := len(u.Query()); got != len(tc.params) {
				t.Errorf("%s: %d query parameters, want %d (%v): a value escaped its own\n%s",
					tc.backend, got, len(tc.params), tc.params, raw)
			}
			for _, p := range tc.params {
				if _, ok := u.Query()[p]; !ok {
					t.Errorf("%s: parameter %q went missing\n%s", tc.backend, p, raw)
				}
			}
		}
	}
}

// TestHeartbeatBuildsTraceLinksFromTheNamedBackend proves the setting travels
// from the ArgoConnection to the templates the run view reads, and that an
// operator who wrote their own template keeps it: a hand-written URL is used as written.
func TestHeartbeatBuildsTraceLinksFromTheNamedBackend(t *testing.T) {
	st := store.NewMemory()
	id, _, err := st.CreateConnector("owner", "c1")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := st.BindEnrollment(id, []byte("pub"), "cluster", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	ctx := contextWithConnectorID(context.Background(), id)

	if _, err := svc.Heartbeat(ctx, connect.NewRequest(&connectorv1.HeartbeatRequest{
		ConnectorVersion: "v1",
		ServedInstances: []*connectorv1.ServedInstance{
			{
				ArgoInstanceId: "argo-a", Namespace: "argo", Healthy: true,
				TraceBackendUrl: "https://jaeger.example.com",
				TraceBackend:    connectorv1.TraceBackend_TRACE_BACKEND_JAEGER,
			},
			{
				ArgoInstanceId: "argo-b", Namespace: "argo-b", Healthy: true,
				TraceBackendUrl:          "https://grafana.example.com",
				TraceBackend:             connectorv1.TraceBackend_TRACE_BACKEND_TEMPO,
				TraceUrlTemplate:         "https://mine.example.com/n/{nodeId}",
				WorkflowTraceUrlTemplate: "https://mine.example.com/w/{name}",
			},
			{ArgoInstanceId: "argo-c", Namespace: "argo-c", Healthy: true},
		},
	})); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	c, err := st.GetConnectorByID(id)
	if err != nil {
		t.Fatalf("GetConnectorByID: %v", err)
	}
	if len(c.ServedInstances) != 3 {
		t.Fatalf("servedInstances = %+v", c.ServedInstances)
	}

	jaeger := c.ServedInstances[0]
	if jaeger.TraceBackend != store.TraceBackendJaeger || jaeger.TraceBackendURL != "https://jaeger.example.com" {
		t.Errorf("the setting did not survive the heartbeat: %+v", jaeger)
	}
	if !strings.HasPrefix(jaeger.TraceURLTemplate, "https://jaeger.example.com/search?") ||
		!strings.Contains(jaeger.TraceURLTemplate, "{nodeId}") {
		t.Errorf("per-node template = %q, want a Jaeger search still holding {nodeId}", jaeger.TraceURLTemplate)
	}
	if !strings.HasPrefix(jaeger.WorkflowTraceURLTemplate, "https://jaeger.example.com/search?") {
		t.Errorf("whole-run template = %q, want a Jaeger search", jaeger.WorkflowTraceURLTemplate)
	}

	own := c.ServedInstances[1]
	if own.TraceURLTemplate != "https://mine.example.com/n/{nodeId}" ||
		own.WorkflowTraceURLTemplate != "https://mine.example.com/w/{name}" {
		t.Errorf("a hand-written template was overwritten by the named backend: %+v", own)
	}

	if bare := c.ServedInstances[2]; bare.TraceURLTemplate != "" || bare.WorkflowTraceURLTemplate != "" {
		t.Errorf("an instance naming no backend got links anyway: %+v", bare)
	}
}

// A hand-written template ends up in an href, so the server refuses anything
// but http(s) rather than leaving that to the browser. A refused one falls back
// to the named backend, the same as an empty one.
func TestHeartbeatRefusesAHandWrittenTemplateThatIsNotHTTP(t *testing.T) {
	for _, raw := range []string{
		"javascript:alert('{nodeId}')",
		"JaVaScRiPt:alert(1)",
		"java\tscript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"//evil.example.com/{nodeId}",
		"/relative/{nodeId}",
	} {
		if got := traceTemplateURL(raw); got != "" {
			t.Errorf("traceTemplateURL(%q) = %q, want it refused", raw, got)
		}
	}
	for _, raw := range []string{
		"https://mine.example.com/n/{nodeId}?ns={namespace}#x",
		"http://mine.example.com:3000/w/{name}",
	} {
		if got := traceTemplateURL(raw); got != raw {
			t.Errorf("traceTemplateURL(%q) = %q, want it kept as written", raw, got)
		}
	}

	st := store.NewMemory()
	id, _, err := st.CreateConnector("owner", "c1")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := st.BindEnrollment(id, []byte("pub"), "cluster", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	ctx := contextWithConnectorID(context.Background(), id)
	if _, err := svc.Heartbeat(ctx, connect.NewRequest(&connectorv1.HeartbeatRequest{
		ConnectorVersion: "v1",
		ServedInstances: []*connectorv1.ServedInstance{
			{
				ArgoInstanceId: "argo-a", Namespace: "argo", Healthy: true,
				TraceUrlTemplate:         "javascript:alert('{nodeId}')",
				WorkflowTraceUrlTemplate: "data:text/html,<script>alert(1)</script>",
			},
			{
				ArgoInstanceId: "argo-b", Namespace: "argo-b", Healthy: true,
				TraceBackendUrl:  "https://jaeger.example.com",
				TraceBackend:     connectorv1.TraceBackend_TRACE_BACKEND_JAEGER,
				TraceUrlTemplate: "javascript:alert('{nodeId}')",
			},
		},
	})); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	c, err := st.GetConnectorByID(id)
	if err != nil {
		t.Fatalf("GetConnectorByID: %v", err)
	}
	if bare := c.ServedInstances[0]; bare.TraceURLTemplate != "" || bare.WorkflowTraceURLTemplate != "" {
		t.Errorf("a non-http template was stored: %+v", bare)
	}
	if got := c.ServedInstances[1].TraceURLTemplate; !strings.HasPrefix(got, "https://jaeger.example.com/search?") {
		t.Errorf("per-node template = %q, want the named backend's search in place of the refused one", got)
	}
}

func sameTags(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

// An ArgoConnection with a Tempo backend, and the two templates the heartbeat
// stores for it. The URL is correct: Grafana sends the reader to its home page
// when anonymous Viewers may not use Explore. These pin the shape, and the
// trace-id link that opens the trace itself rather than a search.
const (
	lightGrafana    = "https://grafana.acme.example.com"
	lightDatasource = "tempo"
	lightNodeTmpl   = "https://grafana.acme.example.com/explore?schemaVersion=1&panes=%7B%22argo%22%3A%7B%22datasource%22%3A%22tempo%22%2C%22queries%22%3A%5B%7B%22refId%22%3A%22A%22%2C%22datasource%22%3A%7B%22type%22%3A%22tempo%22%2C%22uid%22%3A%22tempo%22%7D%2C%22queryType%22%3A%22traceql%22%2C%22query%22%3A%22%7Bspan.node_id%3D%5C%22{nodeId}%5C%22%26%26span.name%3D%5C%22{name}%5C%22%26%26span.namespace%3D%5C%22{namespace}%5C%22%7D%22%7D%5D%2C%22range%22%3A%7B%22from%22%3A%22now-7d%22%2C%22to%22%3A%22now%22%7D%7D%7D"
	lightRunTmpl    = "https://grafana.acme.example.com/explore?schemaVersion=1&panes=%7B%22argo%22%3A%7B%22datasource%22%3A%22tempo%22%2C%22queries%22%3A%5B%7B%22refId%22%3A%22A%22%2C%22datasource%22%3A%7B%22type%22%3A%22tempo%22%2C%22uid%22%3A%22tempo%22%7D%2C%22queryType%22%3A%22traceql%22%2C%22query%22%3A%22%7Bspan.name%3D%5C%22{name}%5C%22%26%26span.namespace%3D%5C%22{namespace}%5C%22%7D%22%7D%5D%2C%22range%22%3A%7B%22from%22%3A%22now-7d%22%2C%22to%22%3A%22now%22%7D%7D%7D"
	lightTraceID    = "4bf92f3577b34da6a3ce929d0e0e4736"
)

func lightInstance(t *testing.T) store.ServedInstance {
	t.Helper()
	st := store.NewMemory()
	id, _, err := st.CreateConnector("owner", "light-development")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := st.BindEnrollment(id, []byte("pub"), "cluster", "v0.9.1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	if _, err := svc.Heartbeat(contextWithConnectorID(context.Background(), id), connect.NewRequest(&connectorv1.HeartbeatRequest{
		ConnectorVersion: "v0.9.1",
		ServedInstances: []*connectorv1.ServedInstance{{
			ArgoInstanceId: "local", Namespace: "argo", Healthy: true,
			TraceBackendUrl:        lightGrafana,
			TraceBackend:           connectorv1.TraceBackend_TRACE_BACKEND_TEMPO,
			TraceBackendDatasource: lightDatasource,
		}},
	})); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	c, err := st.GetConnectorByID(id)
	if err != nil {
		t.Fatalf("GetConnectorByID: %v", err)
	}
	return c.ServedInstances[0]
}

func lightRun(traceID string) store.Run {
	return store.Run{
		ArgoInstanceID: "local", ArgoNamespace: "argo",
		ArgoName: "ci-env-snapshot-light-dev-1790241300", TraceID: traceID,
	}
}

func TestLightTemplatesAreWhatProductionStored(t *testing.T) {
	si := lightInstance(t)
	if si.TraceURLTemplate != lightNodeTmpl {
		t.Errorf("per-node template =\n%s\nproduction stored\n%s", si.TraceURLTemplate, lightNodeTmpl)
	}
	if si.WorkflowTraceURLTemplate != lightRunTmpl {
		t.Errorf("whole-run template =\n%s\nproduction stored\n%s", si.WorkflowTraceURLTemplate, lightRunTmpl)
	}

	node, run, _ := runTraceLinks(store.Connector{ServedInstances: []store.ServedInstance{si}}, lightRun(""))
	finished := fillTrace(node, "", "", "ci-env-snapshot-light-dev-1790241300-2894871340")
	want := `{span.node_id="ci-env-snapshot-light-dev-1790241300-2894871340"&&span.name="ci-env-snapshot-light-dev-1790241300"&&span.namespace="argo"}`
	if got := traceQLOf(t, finished); got != want {
		t.Errorf("per-node TraceQL =\n%s\nwant\n%s", got, want)
	}
	if got := traceQLOf(t, run); got != `{span.name="ci-env-snapshot-light-dev-1790241300"&&span.namespace="argo"}` {
		t.Errorf("whole-run TraceQL without a trace id = %s", got)
	}
	if u, _ := url.Parse(run); !strings.Contains(u.Query().Get("panes"), `"uid":"tempo"`) {
		t.Errorf("the query does not name the user's datasource uid tempo:\n%s", u.Query().Get("panes"))
	}
}

func TestRunTraceOpensTheTraceByID(t *testing.T) {
	si := lightInstance(t)
	conn := store.Connector{ServedInstances: []store.ServedInstance{si}}

	node, run, _ := runTraceLinks(conn, lightRun(lightTraceID))
	if got := traceQLOf(t, run); got != lightTraceID {
		t.Errorf("whole-run query = %q, want the bare trace id, which Grafana opens as the trace", got)
	}
	if u, _ := url.Parse(run); u.Host != "grafana.acme.example.com" || u.Path != "/explore" {
		t.Errorf("trace link went to %s%s", u.Host, u.Path)
	}
	if node != run {
		t.Errorf("a step's trace link = %q, want the run's trace %q", node, run)
	}

	jaeger := store.ServedInstance{
		ArgoInstanceID: "local", Namespace: "argo",
		TraceBackendURL: "https://jaeger.example.com/", TraceBackend: store.TraceBackendJaeger,
	}
	_, jaeger.WorkflowTraceURLTemplate = traceQueryTemplates(jaeger)
	if _, got, _ := runTraceLinks(store.Connector{ServedInstances: []store.ServedInstance{jaeger}}, lightRun(lightTraceID)); got != "https://jaeger.example.com/trace/"+lightTraceID {
		t.Errorf("Jaeger trace link = %q", got)
	}
}

func TestRunTraceKeepsTheSearchWhenTheIDCannotBeUsed(t *testing.T) {
	si := lightInstance(t)
	for _, id := range []string{"", "00000000000000000000000000000000", "4BF92F3577B34DA6A3CE929D0E0E4736", "4bf92f3577b34da6", `4bf92f3577b34da6a3ce929d0e0e47"&x`} {
		if _, run, _ := runTraceLinks(store.Connector{ServedInstances: []store.ServedInstance{si}}, lightRun(id)); !strings.Contains(run, "span.name") {
			t.Errorf("trace id %q replaced the search with %s", id, run)
		}
	}

	own := si
	own.WorkflowTraceURLTemplate = "https://mine.example.com/w/{name}"
	if _, run, _ := runTraceLinks(store.Connector{ServedInstances: []store.ServedInstance{own}}, lightRun(lightTraceID)); run != "https://mine.example.com/w/ci-env-snapshot-light-dev-1790241300" {
		t.Errorf("a hand-written run template was replaced: %s", run)
	}
	own.TraceURLTemplate = "https://mine.example.com/n/{nodeId}"
	if node, _, _ := runTraceLinks(store.Connector{ServedInstances: []store.ServedInstance{own}}, lightRun(lightTraceID)); node != own.TraceURLTemplate {
		t.Errorf("a hand-written step template was replaced: %s", node)
	}
}

func TestStatusUpdateCarriesOnlyAWellFormedTraceID(t *testing.T) {
	if got := statusUpdateToPatch(&connectorv1.StatusUpdate{TraceId: lightTraceID}).TraceID; got != lightTraceID {
		t.Errorf("TraceID = %q, want %q", got, lightTraceID)
	}
	if got := statusUpdateToPatch(&connectorv1.StatusUpdate{TraceId: "javascript:alert(1)"}).TraceID; got != "" {
		t.Errorf("a malformed trace id was kept: %q", got)
	}
}
