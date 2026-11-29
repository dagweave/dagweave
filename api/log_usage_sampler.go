package api

import (
	"context"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dagweave/dagweave/store"
)

// lokiBytesReceivedMetric is the series the meter reads. Loki's distributor counts
// every uncompressed byte it accepts, per tenant, and publishes the running total
// on its own /metrics. One scrape covers every tenant, so the cost of metering does
// not grow with the number of tenants.
//
// The name is Namespace "loki" plus "distributor_bytes_received_total", defined in
// pkg/loghttp/push/push.go, and it has not changed between v2.0.0 and main. Nor has
// the tenant label. What does change is what sits beside it: v3.0 added
// retention_hours, v3.4 aggregated_metric, v3.5 policy, main format and
// is_internal_stream. Each of those splits one tenant over several series, which is
// why parseTenantBytes sums instead of assigning.
const lokiBytesReceivedMetric = "loki_distributor_bytes_received_total"

// lokiTenantLabel is the label the distributor puts the tenant in. If a Loki
// upgrade renames it, every series still gets exported and every tenant
// meters as nothing, so tick reports finding none and does not store zeros.
const lokiTenantLabel = "tenant"

// defaultLogUsagePoll is how often the sampler reads Loki's counters. Repeating or
// missing a scrape costs nothing, since the counters are cumulative and the stored
// one makes a repeat a no-op. What sets this is how much a distributor restart can
// swallow, not load.
const defaultLogUsagePoll = time.Minute

// logUsageScrapeTimeout caps one scrape, well under defaultLogUsagePoll. A scrape
// that outlived its own interval could still be in flight when the next one
// writes, and a stale reading landing last looks exactly like a counter reset.
const logUsageScrapeTimeout = 15 * time.Second

// maxLogUsageBody bounds the metrics body read. Loki's /metrics runs to a few
// hundred KB on a busy deployment; anything past this is not an exposition page.
const maxLogUsageBody = 16 << 20

// LogUsageSampler meters how much each team logs. Nothing else in dagweave has the
// number: the server talks to one Loki endpoint, query_range, and reads no metrics
// from anything.
//
// It stays dark unless LOKI_URL is set, like the log source it sits beside.
type LogUsageSampler struct {
	// MetricsURL is Loki's Prometheus endpoint, e.g. http://loki:3100/metrics.
	MetricsURL string
	// Usage is the durable per-team ledger. It absorbs a repeated or racing sample
	// without double-counting, which is what lets every replica run a sampler.
	Usage    store.LogUsageStore
	Client   *http.Client
	Interval time.Duration
	// Now is the clock the month comes from; nil means time.Now.
	Now func() time.Time
}

// NewLogUsageSampler builds a sampler against the same Loki base URL the log source
// reads (LOKI_URL), appending /metrics itself so the two cannot drift apart.
func NewLogUsageSampler(lokiBaseURL string, usage store.LogUsageStore) *LogUsageSampler {
	return &LogUsageSampler{
		MetricsURL: strings.TrimRight(lokiBaseURL, "/") + "/metrics",
		Usage:      usage,
		Client:     &http.Client{Timeout: logUsageScrapeTimeout},
	}
}

// Run samples until ctx is cancelled. It ticks first and waits after, so a restart
// does not sit out an interval before the ledger catches up.
func (s *LogUsageSampler) Run(ctx context.Context) {
	iv := s.Interval
	if iv <= 0 {
		iv = defaultLogUsagePoll
	}
	s.tick(ctx)
	ticker := time.NewTicker(iv)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tick(ctx)
		}
	}
}

// tick scrapes once and folds each tenant's counter into its team's period total.
// Failures are logged and dropped: the next tick re-reads the same cumulative
// counters, so a missed scrape loses nothing.
//
// Finding no usable series is loud and stores nothing. Zeros would be worse than
// silence, because they look like real usage for as long as nobody checks.
//
// The reading is stamped before the request and not after, so it never claims
// to be fresher than the moment it could have been produced: understating costs
// nothing because the counter is cumulative and the next reading covers the same
// bytes, while overstating would let a reading overtaken in flight win and rewind
// the row. It comes from time.Now and not s.now because it orders this
// replica's readings against another replica's, and s.Now names the month
// and is pinned by tests.
func (s *LogUsageSampler) tick(ctx context.Context) {
	if s.Usage == nil || s.MetricsURL == "" {
		return
	}
	readAt := time.Now()
	body, err := s.scrape(ctx)
	if err != nil {
		log.Printf("log usage sampler: scrape %s: %v", s.MetricsURL, err)
		return
	}
	byTenant, series := parseTenantBytes(body)
	if len(byTenant) == 0 {
		if series == 0 {
			log.Printf("log usage sampler: NOT METERING. No %s series at %s. Either nobody has pushed a log line yet, or a Loki upgrade renamed the metric.",
				lokiBytesReceivedMetric, s.MetricsURL)
		} else {
			log.Printf("log usage sampler: NOT METERING. %d %s series at %s, none carrying a %q label, so no usage can be attributed to a team. A Loki upgrade renamed the label.",
				series, lokiBytesReceivedMetric, s.MetricsURL, lokiTenantLabel)
		}
		return
	}
	period := monthStart(s.now())
	for tenant, observed := range byTenant {
		if _, err := s.Usage.RecordLogBytes(tenant, period, observed, readAt); err != nil {
			log.Printf("log usage sampler: record usage for %s: %v", tenant, err)
		}
	}
}

// scrape fetches the exposition page.
func (s *LogUsageSampler) scrape(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.MetricsURL, nil)
	if err != nil {
		return "", err
	}
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: logUsageScrapeTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxLogUsageBody))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", &scrapeStatusError{status: resp.StatusCode, body: strings.TrimSpace(string(body))}
	}
	return string(body), nil
}

// scrapeStatusError reports a non-200 from Loki's metrics endpoint.
type scrapeStatusError struct {
	status int
	body   string
}

func (e *scrapeStatusError) Error() string {
	if e.body == "" {
		return "status " + strconv.Itoa(e.status)
	}
	return "status " + strconv.Itoa(e.status) + ": " + e.body
}

func (s *LogUsageSampler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// parseTenantBytes reads a Prometheus exposition page and returns the byte counter
// per tenant, along with how many lines of the metric it saw at all. The two
// numbers disagree in exactly one case: the series is there and the tenant label is
// not. That is the case that would otherwise meter every tenant at zero forever,
// so the caller gets to tell it apart from an idle deployment.
//
// Tenants are summed because the Loki version decides how many series a tenant has
// (see lokiBytesReceivedMetric). Reading one series would drop the rest of that
// tenant's traffic.
//
// The name match is exact. Loki also exports
// loki_distributor_structured_metadata_bytes_received_total and
// loki_distributor_expanded_bytes_received_total, both counting bytes this series
// has already counted, so a prefix match would count some of them twice.
func parseTenantBytes(body string) (map[string]uint64, int) {
	out := map[string]uint64{}
	series := 0
	for _, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(raw)
		// HELP, TYPE, UNIT and plain comments.
		if line == "" || line[0] == '#' {
			continue
		}
		name, rest := splitMetricName(line)
		if name != lokiBytesReceivedMetric {
			continue
		}
		series++
		labels, rest, ok := splitLabels(rest)
		if !ok {
			continue
		}
		tenant := labels[lokiTenantLabel]
		if tenant == "" {
			continue
		}
		v, ok := parseSampleValue(rest)
		if !ok {
			continue
		}
		out[tenant] += v
	}
	return out, series
}

// splitMetricName peels the metric name off the front of a sample line and returns
// it with whatever follows: the label block, the value, or both.
func splitMetricName(line string) (string, string) {
	if i := strings.IndexAny(line, "{ \t"); i >= 0 {
		return line[:i], line[i:]
	}
	return line, ""
}

// splitLabels parses a leading {a="1",b="2"} block and returns the labels with the
// rest of the line. A line with no block is fine and yields no labels. The
// exposition format fixes no label order, so nothing here depends on one.
func splitLabels(s string) (map[string]string, string, bool) {
	if !strings.HasPrefix(s, "{") {
		return nil, s, true
	}
	out := map[string]string{}
	i := 1
	for {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == ',') {
			i++
		}
		if i >= len(s) {
			return nil, "", false
		}
		if s[i] == '}' {
			return out, s[i+1:], true
		}
		eq := strings.IndexByte(s[i:], '=')
		if eq < 0 {
			return nil, "", false
		}
		name := strings.TrimSpace(s[i : i+eq])
		i += eq + 1
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) || s[i] != '"' {
			return nil, "", false
		}
		value, next, ok := unquoteLabelValue(s, i)
		if !ok {
			return nil, "", false
		}
		out[name] = value
		i = next
	}
}

// unquoteLabelValue reads the quoted label value starting at s[at], returning it
// unescaped with the index just past the closing quote. Looking for the closing
// quote and not the closing brace is what stops a tenant id containing a brace
// or a comma from tearing the label block apart.
func unquoteLabelValue(s string, at int) (string, int, bool) {
	var b strings.Builder
	for i := at + 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
			if i >= len(s) {
				return "", 0, false
			}
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case '\\':
				b.WriteByte('\\')
			case '"':
				b.WriteByte('"')
			default:
				// Not an escape the text format defines; keep both bytes.
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
		case '"':
			return b.String(), i + 1, true
		default:
			b.WriteByte(s[i])
		}
	}
	return "", 0, false
}

// parseSampleValue reads the sample value and ignores any trailing timestamp.
// Exposition values are floats even for counters, so 2.09715e+06 is a legal way to
// write a byte count. Negative, NaN and infinite values are not byte counts, and go
// nowhere near anyone's bill.
func parseSampleValue(rest string) (uint64, bool) {
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false
	}
	return uint64(v), true
}

// monthStart returns midnight on the first of t's month, in t's location. It
// is the period start a log usage row is keyed by.
func monthStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
}
