// Prometheus metrics for an operator's own monitoring: how many requests the
// server answered, how many runs sit in each phase, and what state its
// connectors are in. Counts only, no team, user or workflow names, so the
// route is served without a session. The ingress does
// not publish it, and it is not on the app listener at all: METRICS_ADDR names a
// separate port that the Service exposes and no Ingress or Gateway route points at.
package api

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/dagweave/dagweave/store"
)

const metricsPath = "/metrics"

// metricsScrapeTimeout bounds the two grouped reads a scrape makes, so a slow database costs one scrape and not a pile of them.
var metricsScrapeTimeout = 5 * time.Second

type serverMetrics struct {
	registry *prometheus.Registry
	requests *prometheus.CounterVec
}

func (s *Server) serverMetrics() *serverMetrics {
	s.metricsOnce.Do(func() {
		m := &serverMetrics{
			registry: prometheus.NewRegistry(),
			requests: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "dagweave_http_requests_total",
				Help: "HTTP requests answered, by method, matched route pattern and status code.",
			}, []string{"method", "route", "code"}),
		}
		m.registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}), m.requests, &storeCollector{s: s})
		s.metricsState = m
	})
	return s.metricsState
}

// countRequests records each request under the route the mux matched. An unmatched path is one label value, so a scanner cannot grow the series.
func (s *Server) countRequests(next http.Handler) http.Handler {
	m := s.serverMetrics()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &countedWriter{statusWriter: statusWriter{ResponseWriter: w}}
		next.ServeHTTP(sw, r)
		route := r.Pattern
		if route == "" {
			route = "unmatched"
		}
		m.requests.WithLabelValues(r.Method, route, httpCode(sw.code())).Inc()
	})
}

// countedWriter remembers the status and still flushes, so the connector stream and SSE keep working under it.
type countedWriter struct{ statusWriter }

func (c *countedWriter) Flush() { _ = http.NewResponseController(c.ResponseWriter).Flush() }

func httpCode(code int) string {
	return strconv.Itoa(code)
}

// MetricsHandler serves GET /metrics and nothing else. It is for a listener of its own, never the app's, so no hostname or ingress rule can put it in front of the public.
func (s *Server) MetricsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET "+metricsPath, promhttp.HandlerFor(s.serverMetrics().registry, promhttp.HandlerOpts{}))
	return mux
}

var (
	runsDesc = prometheus.NewDesc("dagweave_runs", "Runs recorded on this install, by Argo phase (UNKNOWN until the connector reports one).", []string{"phase"}, nil)
	connDesc = prometheus.NewDesc("dagweave_connectors", "Connectors registered on this install, by state.", []string{"state"}, nil)
	upDesc   = prometheus.NewDesc("dagweave_store_scrape_success", "1 when the last scrape read run and connector counts from the store, 0 when it could not.", nil, nil)
)

// storeCollector reads the counts on each scrape rather than keeping gauges in step with every status update.
type storeCollector struct{ s *Server }

func (c *storeCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- runsDesc
	ch <- connDesc
	ch <- upDesc
}

func (c *storeCollector) Collect(ch chan<- prometheus.Metric) {
	ok := 1.0
	if adm, has := c.s.Store.(store.AdminStore); has {
		type counts struct {
			n   map[string]int
			err error
		}
		// Buffered, so a read that outlives the timeout finishes into the channel and leaves nothing shared.
		runsCh, connsCh := make(chan counts, 1), make(chan counts, 1)
		go func() { n, err := adm.RunCountsByPhase(); runsCh <- counts{n, err} }()
		go func() { n, err := adm.ConnectorCountsByStatus(); connsCh <- counts{n, err} }()
		// A context rather than time.After: it stays expired, so it bounds the second read too.
		ctx, cancel := context.WithTimeout(context.Background(), metricsScrapeTimeout)
		defer cancel()
		read := func(c <-chan counts) counts {
			select {
			case v := <-c:
				return v
			case <-ctx.Done():
				return counts{err: http.ErrHandlerTimeout}
			}
		}
		rc, cc := read(runsCh), read(connsCh)
		runs, conns := rc.n, cc.n
		if rc.err != nil || cc.err != nil {
			log.Printf("metrics: reading counts: runs=%v connectors=%v", rc.err, cc.err)
			ok = 0
			runs, conns = nil, nil
		}
		for phase, n := range runs {
			ch <- prometheus.MustNewConstMetric(runsDesc, prometheus.GaugeValue, float64(n), phase)
		}
		for state, n := range conns {
			ch <- prometheus.MustNewConstMetric(connDesc, prometheus.GaugeValue, float64(n), state)
		}
	}
	ch <- prometheus.MustNewConstMetric(upDesc, prometheus.GaugeValue, ok)
}
