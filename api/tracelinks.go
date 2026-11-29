// Trace deep links, written from the backend an operator named on an
// ArgoConnection. A run whose connector reported the workflow's trace id opens
// that trace directly. Everything else, and every per-node link, is a search
// over the span attributes Argo stamps, built from the run's own identity.
// The attribute names below are read off argo-workflows v4.1.0
// (util/telemetry/attributes.go and traces_list.go). Get one wrong and every
// link built here returns nothing.
package api

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/dagweave/dagweave/store"
)

const (
	// The service name the controller registers with the OTel SDK. Both spans
	// we search for come from the controller; the executor is `argoexec` and
	// emits only the spans underneath them.
	traceService = "workflows-controller"
	// Attributes on the workflow span, and on the node span alongside node_id.
	traceAttrName      = "name"
	traceAttrNamespace = "namespace"
	traceAttrNodeID    = "node_id"
	// How far back both backends are asked to look. Jaeger's own default is the
	// last hour, which misses yesterday's run and reads as a broken link.
	traceLookback = "7d"
)

// The three tokens a finished template still holds. runTraceLinks fills the
// first two when it serves the run; the browser fills the third per row.
var tracePlaceholders = []string{"{namespace}", "{nodeId}", "{name}"}

// traceQueryTemplates writes the per-node and whole-run deep-link templates for
// one served instance from the trace backend named on its ArgoConnection.
//
// Both come back empty unless the backend is named completely and its root is a
// plain absolute http(s) URL, because a link that cannot work is worse than no
// link: it lands the reader on someone else's empty search page and tells them
// nothing about why.
func traceQueryTemplates(si store.ServedInstance) (nodeTemplate, runTemplate string) {
	root := traceBaseURL(si.TraceBackendURL)
	if root == "" {
		return "", ""
	}
	switch si.TraceBackend {
	case store.TraceBackendJaeger:
		return jaegerSearchURL(root, traceAttrNodeID, "{nodeId}"),
			jaegerSearchURL(root)
	case store.TraceBackendTempo:
		if si.TraceBackendDatasource == "" {
			return "", ""
		}
		return grafanaExploreURL(root, si.TraceBackendDatasource, traceQL(traceAttrNodeID, "{nodeId}")),
			grafanaExploreURL(root, si.TraceBackendDatasource, traceQL())
	}
	return "", ""
}

// traceBaseURL returns the operator's trace UI root with any trailing slash
// removed, or "" for anything we are not willing to put in an href.
//
// The value is authored in the user's cluster and arrives over the
// connector's heartbeat, so it is not ours to trust: only an absolute http(s)
// URL with a host and no query or fragment of its own gets through. A
// javascript: or data: root produces no link at all, so nothing runs
// on click, and the browser applies safeHref over the top of this.
func traceBaseURL(raw string) string {
	// Stripped before parsing because a browser ignores them inside a scheme.
	if strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	if u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return ""
	}
	return strings.TrimSuffix(u.String(), "/")
}

// traceTemplateURL keeps a hand-written template only if it is an absolute
// http(s) URL. It lands in an href, so the browser's check must not be the only one.
func traceTemplateURL(raw string) string {
	if strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return raw
}

// traceAttrPairs puts the workflow's own identity after whatever the caller
// narrows by, in a slice of its own so neither builder writes into the other's.
func traceAttrPairs(extra []string) []string {
	pairs := make([]string, 0, len(extra)+4)
	pairs = append(pairs, extra...)
	return append(pairs, traceAttrName, "{name}", traceAttrNamespace, "{namespace}")
}

// jaegerSearchURL builds a Jaeger search for the workflow's own identity, plus
// any extra attribute pairs the caller adds. Jaeger takes its tag filter as a
// JSON object in one query parameter, and it will not search without a service.
func jaegerSearchURL(root string, extra ...string) string {
	pairs := traceAttrPairs(extra)
	var tags strings.Builder
	tags.WriteString("{")
	for i := 0; i < len(pairs); i += 2 {
		if i > 0 {
			tags.WriteString(",")
		}
		tags.WriteString(`"` + pairs[i] + `":"` + pairs[i+1] + `"`)
	}
	tags.WriteString("}")
	return root + "/search?service=" + url.QueryEscape(traceService) +
		"&lookback=" + traceLookback +
		"&tags=" + escapeKeepingPlaceholders(tags.String())
}

// traceQL builds the Tempo query for the workflow's own identity plus any extra
// attribute pairs. Every term is scoped with span. because Argo names two
// of its attributes `name` and `namespace`, and bare `name` in TraceQL is the
// span's own name, not an attribute called that. Written without spaces so
// nothing in the finished URL depends on how a decoder treats "+".
func traceQL(extra ...string) string {
	pairs := traceAttrPairs(extra)
	terms := make([]string, 0, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		terms = append(terms, `span.`+pairs[i]+`="`+pairs[i+1]+`"`)
	}
	return "{" + strings.Join(terms, "&&") + "}"
}

// grafanaExploreURL wraps a TraceQL query in the pane Grafana Explore reads out
// of the address bar. The pane key is arbitrary (Grafana generates a random
// one) and the datasource is named twice because the pane and the query each
// carry their own.
func grafanaExploreURL(root, datasource, query string) string {
	uid := jsonString(datasource)
	pane := `{"argo":{"datasource":` + uid +
		`,"queries":[{"refId":"A","datasource":{"type":"tempo","uid":` + uid +
		`},"queryType":"traceql","query":` + jsonString(query) +
		`}],"range":{"from":"now-` + traceLookback + `","to":"now"}}}`
	return root + "/explore?schemaVersion=1&panes=" + escapeKeepingPlaceholders(pane)
}

// jsonString renders s as a JSON string literal, quotes included. Go's default
// HTML escaping is off: the && in a TraceQL query is held by the query escaping
// around it, and & here would only make the URL harder to read back.
func jsonString(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return `""`
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// escapeKeepingPlaceholders percent-encodes a query parameter value while
// leaving the placeholder tokens literal, so the finished template is escaped
// everywhere except where somebody still has to substitute. Without this the
// braces, quotes and && of the query itself would end the parameter early.
func escapeKeepingPlaceholders(s string) string {
	var b strings.Builder
	for s != "" {
		at, tok := -1, ""
		for _, p := range tracePlaceholders {
			if i := strings.Index(s, p); i >= 0 && (at < 0 || i < at || (i == at && len(p) > len(tok))) {
				at, tok = i, p
			}
		}
		if at < 0 {
			b.WriteString(url.QueryEscape(s))
			break
		}
		b.WriteString(url.QueryEscape(s[:at]))
		b.WriteString(tok)
		s = s[at+len(tok):]
	}
	return b.String()
}

// traceID keeps a reported trace id only in the one shape OTel gives it, 32
// lowercase hex digits and not all zero. It comes from the user's cluster
// and ends up in an href.
func traceID(raw string) string {
	if len(raw) != 32 || strings.Trim(raw, "0") == "" {
		return ""
	}
	for _, c := range raw {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return ""
		}
	}
	return raw
}

// traceByIDURL opens one trace by its id in the backend named on the
// ArgoConnection, or returns "" to leave the run on its search link. A
// hand-written run template still wins: the operator asked for that URL.
func traceByIDURL(si store.ServedInstance, id string) string {
	if traceID(id) == "" {
		return ""
	}
	if _, generated := traceQueryTemplates(si); generated == "" || generated != si.WorkflowTraceURLTemplate {
		return ""
	}
	root := traceBaseURL(si.TraceBackendURL)
	switch si.TraceBackend {
	case store.TraceBackendJaeger:
		return root + "/trace/" + id
	case store.TraceBackendTempo:
		// A TraceQL query that is only a trace id opens that trace, not a list.
		return grafanaExploreURL(root, si.TraceBackendDatasource, id)
	}
	return ""
}
