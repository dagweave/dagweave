package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// lokiMetricsPage is a Loki /metrics page, in the shape a real one arrives in: HELP
// and TYPE lines, unrelated Go runtime series, three other distributor series whose
// names overlap the one being metered, several series per tenant because the label
// set grew across Loki versions, one line with the tenant label somewhere other
// than last, an escaped tenant id, and a trailing timestamp.
const lokiMetricsPage = `# HELP go_goroutines Number of goroutines that currently exist.
# TYPE go_goroutines gauge
go_goroutines 231
# HELP loki_distributor_lines_received_total The total number of lines received per tenant
# TYPE loki_distributor_lines_received_total counter
loki_distributor_lines_received_total{aggregated_metric="false",tenant="team-a"} 4821
# HELP loki_distributor_structured_metadata_bytes_received_total The total number of uncompressed bytes received per tenant for entries' structured metadata
# TYPE loki_distributor_structured_metadata_bytes_received_total counter
loki_distributor_structured_metadata_bytes_received_total{aggregated_metric="false",retention_hours="24",tenant="team-a"} 4096
# HELP loki_distributor_expanded_bytes_received_total The total number of uncompressed bytes received per tenant. Includes structured metadata bytes.
# TYPE loki_distributor_expanded_bytes_received_total counter
loki_distributor_expanded_bytes_received_total{tenant="team-a",format="otlp"} 999999
# HELP loki_distributor_bytes_received_total The total number of uncompressed bytes received per tenant. Includes structured metadata bytes.
# TYPE loki_distributor_bytes_received_total counter
loki_distributor_bytes_received_total{aggregated_metric="false",retention_hours="24",tenant="team-a"} 1.048576e+06
loki_distributor_bytes_received_total{aggregated_metric="false",retention_hours="336",tenant="team-a"} 2048
loki_distributor_bytes_received_total{tenant="team-b",retention_hours="24",aggregated_metric="false"} 65536
loki_distributor_bytes_received_total{tenant="odd\"team\\name",retention_hours="24"} 512
loki_distributor_bytes_received_total{tenant="brace}tenant"} 64 1717171717000
loki_distributor_bytes_received_total_created{aggregated_metric="false",retention_hours="24",tenant="team-a"} 1.7171717e+09
# HELP loki_request_duration_seconds Time in seconds spent serving HTTP requests.
# TYPE loki_request_duration_seconds histogram
loki_request_duration_seconds_bucket{method="POST",route="loki_api_v1_push",status_code="204",le="0.005"} 12
`

// scrapedAt is when a reading was taken, n scrapes into a run. The ledger orders
// readings by this and not by the order they arrive, so a fixture that records a
// base and then growth has to hand them over in the order they were read.
func scrapedAt(n int) time.Time {
	return time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Minute)
}

func TestParseTenantBytesReadsARealMetricsPage(t *testing.T) {
	got, series := parseTenantBytes(lokiMetricsPage)

	// The _created, structured-metadata and expanded lines all slip past a prefix match.
	if series != 5 {
		t.Fatalf("series = %d, want the 5 exact-name lines", series)
	}

	want := map[string]uint64{
		// Both of team-a's retention buckets, summed. Taking one would lose the other.
		"team-a": 1_048_576 + 2_048,
		// Labels in a different order; nothing may depend on tenant coming last.
		"team-b": 65_536,
		// A backslash and a quote, unescaped back to their real bytes.
		`odd"team\name`: 512,
		// A brace inside the value, which must not end the label block early.
		"brace}tenant": 64,
	}
	if len(got) != len(want) {
		t.Fatalf("parseTenantBytes = %v, want %v", got, want)
	}
	for tenant, bytes := range want {
		if got[tenant] != bytes {
			t.Errorf("tenant %q = %d, want %d", tenant, got[tenant], bytes)
		}
	}
}

// The failure that would be invisible: the series is exported, the tenant label is
// not, and every team meters as nothing forever. The parser has to be able to say
// which of the two it is looking at.
func TestParseTenantBytesSeparatesARenamedLabelFromAnIdleLoki(t *testing.T) {
	renamed := `# TYPE loki_distributor_bytes_received_total counter
loki_distributor_bytes_received_total{user="team-a",retention_hours="24"} 1048576
loki_distributor_bytes_received_total{user="team-b"} 2048
`
	got, series := parseTenantBytes(renamed)
	if len(got) != 0 {
		t.Fatalf("parseTenantBytes = %v, want nothing attributable", got)
	}
	if series != 2 {
		t.Fatalf("series = %d, want 2; the series is there, only the label moved", series)
	}

	idle := `# HELP go_goroutines Number of goroutines that currently exist.
# TYPE go_goroutines gauge
go_goroutines 231
`
	got, series = parseTenantBytes(idle)
	if len(got) != 0 || series != 0 {
		t.Fatalf("parseTenantBytes = %v, %d; want nothing at all for an idle Loki", got, series)
	}
}

func TestParseTenantBytesRejectsUnusableValues(t *testing.T) {
	body := `loki_distributor_bytes_received_total{tenant="team-a"} NaN
loki_distributor_bytes_received_total{tenant="team-b"} -1
loki_distributor_bytes_received_total{tenant="team-c"} +Inf
loki_distributor_bytes_received_total{tenant="team-d"} 1024
loki_distributor_bytes_received_total{tenant="team-e"
`
	got, _ := parseTenantBytes(body)
	if len(got) != 1 || got["team-d"] != 1024 {
		t.Fatalf("parseTenantBytes = %v, want only the one real byte count", got)
	}
}

// lokiStub serves a metrics page whose counter the test moves between rounds.
type lokiStub struct {
	body atomic.Value
	hits atomic.Int64
}

func newLokiStub(body string) (*lokiStub, *httptest.Server) {
	s := &lokiStub{}
	s.body.Store(body)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		s.hits.Add(1)
		w.Write([]byte(s.body.Load().(string)))
	}))
	return s, srv
}

func tenantPage(bytes string) string {
	return "# TYPE loki_distributor_bytes_received_total counter\n" +
		`loki_distributor_bytes_received_total{aggregated_metric="false",retention_hours="24",tenant="team-a"} ` + bytes + "\n"
}

func TestLogUsageSamplerRecordsGrowthAgainstTheMonth(t *testing.T) {
	stub, srv := newLokiStub(tenantPage("5000"))
	defer srv.Close()

	st := store.NewMemory()
	now := time.Date(2026, time.August, 14, 9, 30, 0, 0, time.UTC)
	sampler := NewLogUsageSampler(srv.URL, st)
	sampler.Now = func() time.Time { return now }

	sampler.tick(context.Background())
	stub.body.Store(tenantPage("21000"))
	sampler.tick(context.Background())

	u, err := st.GetLogUsage("team-a", monthStart(now))
	if err != nil {
		t.Fatalf("GetLogUsage: %v", err)
	}
	if u.Bytes != 16_000 {
		t.Fatalf("Bytes = %d, want 16000", u.Bytes)
	}
	if !u.PeriodStart.Equal(time.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("PeriodStart = %s, want the first of the month", u.PeriodStart)
	}
}

// Every replica runs a sampler and they all read the same Loki, so the total has to
// land once however many of them there are.
func TestTwoSamplersOnOneStoreRecordTheTotalOnce(t *testing.T) {
	stub, srv := newLokiStub(tenantPage("5000"))
	defer srv.Close()

	st := store.NewMemory()
	now := time.Date(2026, time.August, 14, 9, 30, 0, 0, time.UTC)
	newSampler := func() *LogUsageSampler {
		s := NewLogUsageSampler(srv.URL, st)
		s.Now = func() time.Time { return now }
		return s
	}
	replicas := []*LogUsageSampler{newSampler(), newSampler()}

	// Both replicas take each reading, at the same time, off the same endpoint.
	for _, body := range []string{tenantPage("5000"), tenantPage("21000")} {
		stub.body.Store(body)
		var wg sync.WaitGroup
		for _, s := range replicas {
			wg.Add(1)
			go func(s *LogUsageSampler) {
				defer wg.Done()
				s.tick(context.Background())
			}(s)
		}
		wg.Wait()
	}

	if got := stub.hits.Load(); got != 4 {
		t.Fatalf("scrapes = %d, want 4; both replicas scrape, they just must not both record", got)
	}
	u, _ := st.GetLogUsage("team-a", monthStart(now))
	if u.Bytes != 16_000 {
		t.Fatalf("Bytes = %d, want 16000; 32000 would be the same growth counted against the team twice", u.Bytes)
	}
}

func TestLogUsageSamplerRecordsNothingWhenTheSeriesIsMissing(t *testing.T) {
	_, srv := newLokiStub("# TYPE go_goroutines gauge\ngo_goroutines 231\n")
	defer srv.Close()

	st := store.NewMemory()
	now := time.Date(2026, time.August, 14, 9, 30, 0, 0, time.UTC)
	sampler := NewLogUsageSampler(srv.URL, st)
	sampler.Now = func() time.Time { return now }
	sampler.tick(context.Background())

	if u, _ := st.GetLogUsage("team-a", monthStart(now)); u != (store.LogUsage{}) {
		t.Fatalf("GetLogUsage = %+v, want nothing written when the meter reads nothing", u)
	}
}

func TestLogUsageSamplerSurvivesABrokenLoki(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "too many outstanding requests", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	st := store.NewMemory()
	now := time.Date(2026, time.August, 14, 9, 30, 0, 0, time.UTC)
	sampler := NewLogUsageSampler(srv.URL, st)
	sampler.Now = func() time.Time { return now }
	sampler.tick(context.Background())

	if u, _ := st.GetLogUsage("team-a", monthStart(now)); u != (store.LogUsage{}) {
		t.Fatalf("GetLogUsage = %+v, want nothing written after a failed scrape", u)
	}
}

// The sampler reads /metrics off whatever LOKI_URL the log source reads, so the two
// can never end up pointed at different Lokis.
func TestNewLogUsageSamplerDerivesTheMetricsURL(t *testing.T) {
	for _, base := range []string{"http://loki:3100", "http://loki:3100/"} {
		if got := NewLogUsageSampler(base, nil).MetricsURL; got != "http://loki:3100/metrics" {
			t.Errorf("NewLogUsageSampler(%q).MetricsURL = %q", base, got)
		}
	}
}

// Run stops when its context does, so it cannot outlive the process it is in.
func TestLogUsageSamplerRunStopsWithItsContext(t *testing.T) {
	_, srv := newLokiStub(tenantPage("5000"))
	defer srv.Close()

	sampler := NewLogUsageSampler(srv.URL, store.NewMemory())
	sampler.Interval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sampler.Run(ctx)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after its context was cancelled")
	}
}
