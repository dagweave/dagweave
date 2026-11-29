// These routes sit in front of the session and CSRF gates, so a caller with no
// cookie reaches them directly. Each one has to ask for something. The patterns are
// read back off the mux rather than listed here, so a new route arrives already tested.
package api

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// openOuterRoutes names each pattern that answers a caller holding nothing, and
// why that is the right answer. Everything else has to refuse.
var openOuterRoutes = map[string]string{
	"GET /api/healthz": "a liveness probe that can 401 reads as the outage it exists to catch",
	// It hands out a code nobody can use until a signed-in person approves it.
	"POST /api/device/code": "dagweave login starts on a machine that has no credential yet, the way Enroll does",
	"/":                     "the browser surface behind Handler's own session and CSRF gates, not a route of its own",
}

// subtreeProbes gives each prefix pattern a leaf worth asking for. A Connect
// service is mounted as a subtree, and the bare prefix is a 404 whether or not
// the interceptor is there, so probing it would prove nothing.
var subtreeProbes = map[string]string{
	"/dagweave.connector.v1.ConnectorService/":  "Heartbeat",
	"/dagweave.connector.v1.EnrollmentService/": "Enroll",
}

// wildcard matches the {id} and {token} segments in a registered pattern.
var wildcard = regexp.MustCompile(`\{[^}]*\}`)

// TestNoOuterRouteAnswersWithoutACredential drives every route in front of the
// session with nothing attached and requires a refusal.
//
// It checks coverage, not depth: no route mounted here may answer a stranger, but it
// cannot say whether any one check is the right check. The webhook and SNS routes
// answer an unknown id and a wrong secret with the same 404, so this cannot tell those
// two apart. log_ingest_test.go, connector_auth_test.go, webhook_replay_shared_test.go
// and trigger_sns_test.go cover the depth for their own routes.
func TestNoOuterRouteAnswersWithoutACredential(t *testing.T) {
	s := productionConfigServer(t)
	mux := s.outerMux(NewConnectorService(s.Connectors, s.Runs, s.Dispatcher, s.Events))

	patterns := registeredPatterns(t, mux)
	seen := map[string]bool{}
	for _, p := range patterns {
		seen[p] = true
		if _, open := openOuterRoutes[p]; open {
			continue
		}
		method, target, unprobeable := probeFor(p)
		if unprobeable != "" {
			t.Errorf("%s: %s", p, unprobeable)
			continue
		}
		req := httptest.NewRequest(method, target, strings.NewReader("{}"))
		// A Connect RPC reads its body before the interceptor answers, so the probe has to parse.
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		// 4xx and nothing else: a 5xx means the check let the request through and the work behind it fell over.
		if w.Code < 400 || w.Code >= 500 {
			t.Errorf("%s answered %d to a caller holding no credential, want a 4xx refusal: either it authenticates something, or it belongs in openOuterRoutes with a reason", p, w.Code)
		}
	}

	for p := range openOuterRoutes {
		if !seen[p] {
			t.Errorf("openOuterRoutes still names %q, which outerMux no longer mounts", p)
		}
	}
	for p := range subtreeProbes {
		if !seen[p] {
			t.Errorf("subtreeProbes still names %q, which outerMux no longer mounts", p)
		}
	}
}

// probeFor turns a registered pattern into a request a stranger could send: the
// method it demands, and a path with every wildcard filled in. A subtree pattern
// needs a leaf named for it, so an unclassified one comes back as a reason rather
// than as a request that would pass without testing anything.
func probeFor(pattern string) (method, target, unprobeable string) {
	method, path, found := strings.Cut(pattern, " ")
	if !found {
		leaf, ok := subtreeProbes[pattern]
		if !ok {
			return "", "", "a subtree pattern with no leaf in subtreeProbes; the bare prefix 404s whether or not it authenticates anything"
		}
		// A Connect procedure is a POST whatever it does.
		return http.MethodPost, pattern + leaf, ""
	}
	return method, wildcard.ReplaceAllString(path, "probe"), ""
}

// registeredPatterns reads back what was registered on mux. net/http exports no
// way to ask, so this reaches into the routing index it builds for conflict
// detection, which every registration passes through. The shape is checked on the
// way in, so a net/http that indexes patterns differently fails here instead of
// reporting an empty surface.
func registeredPatterns(t *testing.T, mux *http.ServeMux) []string {
	t.Helper()

	index := reflect.ValueOf(mux).Elem().FieldByName("index")
	if !index.IsValid() || index.Kind() != reflect.Struct {
		t.Fatal("http.ServeMux has no index field: net/http changed shape and this guard needs rewriting")
	}

	var out []string
	collect := func(patterns reflect.Value) {
		for i := 0; i < patterns.Len(); i++ {
			p := patterns.Index(i)
			if p.Kind() != reflect.Pointer || p.IsNil() {
				continue
			}
			str := p.Elem().FieldByName("str")
			if !str.IsValid() || str.Kind() != reflect.String {
				t.Fatal("http.ServeMux patterns no longer carry their source string: net/http changed shape and this guard needs rewriting")
			}
			out = append(out, str.String())
		}
	}

	if segments := index.FieldByName("segments"); segments.IsValid() && segments.Kind() == reflect.Map {
		iter := segments.MapRange()
		for iter.Next() {
			collect(iter.Value())
		}
	}
	if multis := index.FieldByName("multis"); multis.IsValid() && multis.Kind() == reflect.Slice {
		collect(multis)
	}

	// One pattern is indexed under several segments, so the same route arrives twice.
	uniq := map[string]bool{}
	var deduped []string
	for _, p := range out {
		if !uniq[p] {
			uniq[p] = true
			deduped = append(deduped, p)
		}
	}

	// Below this the surface cannot be what OuterHandler mounts, so the read failed.
	if len(deduped) < 5 {
		t.Fatalf("read back only %d patterns off the outer mux (%v): net/http changed shape and this guard needs rewriting", len(deduped), deduped)
	}
	return deduped
}

// providerWebhooks is every receiver whose URL is set in someone else's dashboard,
// with the status its own signature check gives a wrong signature.
var providerWebhooks = map[string]int{
	"POST /api/webhooks/github": http.StatusUnauthorized,
}

// perTriggerWebhooks carry an id minted here, so no sender has the URL until a trigger exists.
var perTriggerWebhooks = map[string]bool{
	"POST /api/triggers/{id}/webhook": true,
}

// TestEveryProviderWebhookSitsInFrontOfCSRF keeps each provider receiver on the
// outer mux whether or not it is configured, wants a wrong signature refused by
// the receiver itself, and fails on a webhook route mounted behind csrf.
func TestEveryProviderWebhookSitsInFrontOfCSRF(t *testing.T) {
	as := auth.NewMemoryStore()
	st := store.NewMemory()
	bare := &Server{Store: st, Connectors: st, Auth: &Auth{Sessions: auth.NewSessions(as, 0), Store: as}}
	bareMux := bare.outerMux(NewConnectorService(st, st, NewDispatcher(), nil))
	for p := range providerWebhooks {
		method, path, _ := strings.Cut(p, " ")
		if _, got := bareMux.Handler(httptest.NewRequest(method, path, nil)); got != p {
			t.Errorf("with nothing configured %s is served by %q, which is behind csrf; mount it on the outer mux either way", p, got)
		}
	}

	s := productionConfigServer(t)
	cs := NewConnectorService(s.Connectors, s.Runs, s.Dispatcher, s.Events)
	for _, p := range registeredPatterns(t, s.browserMux()) {
		if strings.Contains(p, "webhook") {
			t.Errorf("%s is mounted behind csrf, which refuses a delivery before its signature is read", p)
		}
	}
	for _, p := range registeredPatterns(t, s.outerMux(cs)) {
		if _, provider := providerWebhooks[p]; strings.Contains(p, "webhook") && !provider && !perTriggerWebhooks[p] {
			t.Errorf("%s is a webhook receiver missing from providerWebhooks", p)
		}
	}

	h := s.OuterHandler(cs)
	for p, want := range providerWebhooks {
		method, path, _ := strings.Cut(p, " ")
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Header.Set(githubSignatureHeader, "sha256=00")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("%s with a wrong signature and no CSRF header answered %d %s, want %d from its own signature check", p, w.Code, w.Body, want)
		}
	}
}
