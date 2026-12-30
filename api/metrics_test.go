package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// metricsServer returns the app handler, the metrics handler that shares its registry, and the store.
func metricsServer(t *testing.T) (app, metrics http.Handler, st *store.Memory) {
	t.Helper()
	as := auth.NewMemoryStore()
	st = store.NewMemory()
	s := &Server{Store: st, Connectors: st, Auth: &Auth{Sessions: auth.NewSessions(as, 0), Store: as}}
	return s.OuterHandler(NewConnectorService(st, st, NewDispatcher(), nil)), s.MetricsHandler(), st
}

func scrape(t *testing.T, h http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, metricsPath, nil))
	return w
}

func TestMetricsCarryRequestsRunsAndConnectors(t *testing.T) {
	app, h, st := metricsServer(t)
	for _, phase := range []string{"Running", "RUNNING", "Succeeded", ""} {
		if _, err := st.CreateRun(store.Run{OwnerID: "team-secret-name", WorkflowID: "w", Phase: phase}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := st.CreateConnector("team-secret-name", "in-cluster"); err != nil {
		t.Fatal(err)
	}
	// One request through a matched route and one through no route, so both label shapes are counted.
	app.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/config", nil))
	app.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/no/such/path/1234", nil))

	w := scrape(t, h)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /metrics with no credential answered %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		`dagweave_http_requests_total{code="200",method="GET",route="GET /api/config"} 1`,
		`dagweave_http_requests_total{code="404",method="GET",route="unmatched"} 1`,
		`dagweave_runs{phase="RUNNING"} 2`,
		`dagweave_runs{phase="SUCCEEDED"} 1`,
		`dagweave_runs{phase="UNKNOWN"} 1`,
		`dagweave_connectors{state="pending"} 1`,
		`dagweave_store_scrape_success 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("scrape lacks %s", want)
		}
	}
	if strings.Contains(body, "team-secret-name") || strings.Contains(body, "/no/such/path") {
		t.Error("the scrape names a team or a raw path; it must carry counts and route patterns only")
	}
}

func TestMetricsRefuseWrites(t *testing.T) {
	_, h, _ := metricsServer(t)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, metricsPath, nil))
	if w.Code == http.StatusOK {
		t.Fatalf("POST /metrics answered 200")
	}
}

// The app listener is what the Ingress and the Gateway route to, on the app host and the artifact host alike. /metrics must not answer there under any Host.
func TestMetricsAreNotOnTheAppListener(t *testing.T) {
	app, _, _ := metricsServer(t)
	for _, host := range []string{"example.com", "artifacts.example.com", "dagweaveusercontent.com", "dagweave-server:8080"} {
		req := httptest.NewRequest(http.MethodGet, metricsPath, nil)
		req.Host = host
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code == http.StatusOK || strings.Contains(w.Body.String(), "dagweave_") {
			t.Errorf("GET /metrics with Host %s answered %d on the app listener", host, w.Code)
		}
	}
}

type slowCounts struct {
	*store.Memory
	release chan struct{}
}

func (s slowCounts) ConnectorCountsByStatus() (map[string]int, error) {
	<-s.release
	return map[string]int{"online": 1}, nil
}

// A read that outlives the scrape timeout is reported as a failed scrape and must not race the collector once it finishes.
func TestMetricsScrapeSurvivesASlowStore(t *testing.T) {
	old := metricsScrapeTimeout
	metricsScrapeTimeout = 50 * time.Millisecond
	defer func() { metricsScrapeTimeout = old }()
	st := store.NewMemory()
	slow := slowCounts{Memory: st, release: make(chan struct{})}
	s := &Server{Store: slow}
	w := scrape(t, s.MetricsHandler())
	close(slow.release)
	time.Sleep(20 * time.Millisecond)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "dagweave_store_scrape_success 0") {
		t.Fatalf("a slow store answered %d and %q, want a 200 reporting scrape_success 0", w.Code, w.Body.String())
	}
}

type twoSlowReads struct{ slowCounts }

func (s twoSlowReads) RunCountsByPhase() (map[string]int, error) {
	<-s.release
	return map[string]int{"Succeeded": 1}, nil
}

// The scrape timeout bounds both reads together, not only the first one to use it up.
func TestMetricsScrapeSurvivesTwoSlowReads(t *testing.T) {
	old := metricsScrapeTimeout
	metricsScrapeTimeout = 50 * time.Millisecond
	defer func() { metricsScrapeTimeout = old }()
	slow := twoSlowReads{slowCounts{Memory: store.NewMemory(), release: make(chan struct{})}}
	h := (&Server{Store: slow}).MetricsHandler()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- scrape(t, h) }()
	select {
	case w := <-done:
		close(slow.release)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "dagweave_store_scrape_success 0") {
			t.Fatalf("two slow reads answered %d and %q, want a 200 reporting scrape_success 0", w.Code, w.Body.String())
		}
	case <-time.After(5 * time.Second):
		close(slow.release)
		<-done
		t.Fatal("the scrape was still waiting for the store after its timeout")
	}
}
