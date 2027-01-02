package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dagweave/dagweave/store"
)

// LokiLogSource streams a run node's logs from a single multi-tenant Loki
// deployment. It is selected only when LOKI_URL is configured; otherwise
// ArtifactLogSource stays the default and nothing here runs.
//
// The security-critical property is query-injection isolation. The caller cannot
// supply, see, or influence the LogQL selector or the tenant. On every fetch the
// source:
//   - sets X-Scope-OrgID to run.OwnerID: the tenant is the team dagweave already
//     owner-scoped the run to, so a caller can only ever read its own tenant's
//     streams even if Loki itself enforced nothing;
//   - builds the LogQL selector server-side from run.WorkflowID (or, for a run
//     it did not start, run.ArgoNamespace and run.ArgoName) and the
//     server-supplied nodeID, with LogQL-escaped values, so the label set is
//     entirely dagweave-derived;
//   - takes only bounded tail/since knobs from opts (no query/selector field
//     exists on LogFetchOptions to carry client input in the first place).
type LokiLogSource struct {
	// baseURL is the Loki HTTP base (e.g. http://loki:3100), no trailing
	// slash needed.
	baseURL string
	client  *http.Client
}

// NewLokiLogSource builds a Loki-backed source over baseURL. ent may be nil; when
// set it gates retention. The HTTP client carries a short timeout so a
// slow Loki cannot pin a request handler open.
func NewLokiLogSource(baseURL string) *LokiLogSource {
	return &LokiLogSource{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  &http.Client{Timeout: 15 * time.Second},
	}
}

// window is the query range: a client-supplied since, anchored to the run's own span.
func (s *LokiLogSource) window(run store.Run, opts LogFetchOptions) (start, end time.Time) {
	if opts.Since > 0 {
		clientStart := time.Now().Add(-opts.Since)
		if clientStart.After(start) {
			start = clientStart
		}
	}
	// Anchor the bounds to the run itself. Loki's query_range defaults to only the
	// last hour when no start is sent, so without a start any run older than ~1h
	// returns an empty result even though its logs are retained (verified against
	// the live box). And Loki refuses a range longer than max_query_length, 721h by
	// default, so a year of retention cannot be the range: the run's own span is.
	// The run's timestamps are server-owned, so these stay server-derived bounds;
	// the buffers cover pod start-up before the step's first line and a line
	// stamped just after the run was marked finished.
	//
	// An adopted run is found by Argo's name, and a Workflow recreated under the
	// same name shares its stream with the runs before and after it. Its window
	// takes only clock skew either side, so a neighbouring run's lines stay out.
	before, after := 5*time.Minute, time.Hour
	if selectorByName(run) {
		before, after = adoptedLogSkew, adoptedLogSkew
	}
	if run.StartedAt != nil {
		if runStart := run.StartedAt.Add(-before); runStart.After(start) {
			start = runStart
		}
	}
	if run.FinishedAt != nil && !start.IsZero() {
		if e := run.FinishedAt.Add(after); e.After(start) {
			end = e
		}
	}
	if !start.IsZero() {
		last := end
		if last.IsZero() {
			last = time.Now()
		}
		if last.Sub(start) > lokiMaxQueryRange {
			start = last.Add(-lokiMaxQueryRange)
		}
	}

	return
}

// Fetch returns the newest opts.Tail lines of the node's log, or, with opts.Before,
// the newest lines older than that cursor. A result that stopped at the tail carries
// Earlier, the cursor for the page before it.
func (s *LokiLogSource) Fetch(ctx context.Context, run store.Run, nodeID string, opts LogFetchOptions) (LogResult, error) {
	start, end := s.window(run, opts)
	if opts.Before > 0 {
		if b := time.Unix(0, opts.Before); end.IsZero() || b.Before(end) {
			end = b
		}
	}
	query, ok := selectorFor(run, nodeID, opts.AllContainers)
	if !ok {
		return LogResult{Kind: LogResultNone, NodeID: nodeID, Message: "no logs recorded for this step"}, nil
	}
	entries, used, err := s.queryEntriesFit(ctx, run.OwnerID, query, "backward", opts.Tail, start, end)
	if err != nil {
		return LogResult{}, err
	}
	content := strings.Join(markAttempts(run, nodeID)(entries, opts.Before == 0), "\n")
	if content == "" && !opts.AllContainers && terminalPhase(nodePhaseFor(run, nodeID)) {
		all, _ := selectorFor(run, nodeID, true)
		// A hint and nothing more, so a failed probe leaves the plain answer below.
		if other, err := s.queryRange(ctx, run.OwnerID, all, 1, start, end); err == nil && other != "" {
			kind := LogResultNone
			if nodeIngesting(run, nodeID) {
				kind = LogResultCollecting
			}
			return LogResult{Kind: kind, NodeID: nodeID, Reason: LogReasonPrintedNothing,
				Message: "This step printed nothing."}, nil
		}
	}
	if content == "" {
		// An empty result is one of two very different things, and reporting both as
		// a flat "no logs" would make a just-succeeded step look broken:
		//   - Logs are still ingesting. Loki is fed by an in-cluster Vector DaemonSet
		//     whose scrape+ship lags a pod's own completion by tens of seconds, so a
		//     node that just went terminal (or is still running) routinely has zero
		//     lines in Loki for a short settling window. Report "collecting" so the UI
		//     shows an ingesting state and auto-retries.
		//   - Logs are absent (an orchestration node with no pod, or a step
		//     whose logs never shipped and whose settling window has passed). Report
		//     "none".
		if nodeIngesting(run, nodeID) {
			return LogResult{
				Kind:    LogResultCollecting,
				NodeID:  nodeID,
				Message: "collecting logs…",
			}, nil
		}
		return LogResult{
			Kind:    LogResultNone,
			NodeID:  nodeID,
			Message: "no logs recorded for this step",
		}, nil
	}
	res := LogResult{Kind: LogResultContent, NodeID: nodeID, Content: content}
	if len(entries) >= used {
		// One past the oldest line, so lines sharing its timestamp that this page cut off
		// are in the next one. They can show twice; none go missing.
		oldest, _ := strconv.ParseInt(entries[0].ns, 10, 64)
		res.Earlier = strconv.FormatInt(oldest+1, 10)
	}
	return res, nil
}

// adoptedLogSkew is the slack either side of an adopted run's own start and finish: the clock
// difference between the node that stamped a line and the one that stamped the run.
const adoptedLogSkew = 30 * time.Second

// selectorByName is whether the run's stream is named by Argo's name, which a recreated Workflow reuses.
func selectorByName(run store.Run) bool {
	return !(run.WorkflowID != "" && !run.Adopted)
}

// lokiMaxQueryRange stays under Loki's default max_query_length of 721h. A run
// longer than that shows its last 30 days.
const lokiMaxQueryRange = 720 * time.Hour

// collectingWindow is how long after a node becomes terminal an empty Loki result
// is treated as "still ingesting" and not "no logs". Loki's Vector feeder ships
// a pod's logs a beat after the pod finishes, so a just-completed step has no lines
// for a short settling period of roughly 30s. Beyond this bound an empty result
// is taken as absent.
const collectingWindow = 5 * time.Minute

// nodeIngesting reports whether nodeID's logs are still expected to arrive: the
// node has started but not reached a terminal phase (its output is streaming), or
// it went terminal within collectingWindow (Vector -> Loki is still catching up).
// It reads only server-owned run state, so it cannot be influenced by the caller.
func nodeIngesting(run store.Run, nodeID string) bool {
	if len(run.Nodes) == 0 {
		return false
	}
	var nodes []runNode
	if json.Unmarshal(run.Nodes, &nodes) != nil {
		return false
	}
	for _, n := range nodes {
		if n.ID != nodeID {
			continue
		}
		if !terminalPhase(n.Phase) {
			// A running node's logs are on the way; a node that has not started yet
			// has no pod, so nothing is ingesting.
			return n.StartedAt != nil
		}
		// Terminal: anchor the settling window to the node's own finish time, falling
		// back to the run's for connectors that don't report per-node timestamps.
		ft := n.FinishedAt
		if ft == nil {
			ft = run.FinishedAt
		}
		return ft != nil && time.Since(*ft) < collectingWindow
	}
	return false
}

// failedPhase reports whether a node phase string is a terminal failure
// (FAILED/ERROR), case-insensitively.
func failedPhase(phase string) bool {
	return strings.EqualFold(phase, "FAILED") || strings.EqualFold(phase, "ERROR")
}

// terminalPhase reports whether a node phase string is terminal (SUCCEEDED or a
// failure), case-insensitively.
func terminalPhase(phase string) bool {
	return strings.EqualFold(phase, "SUCCEEDED") || failedPhase(phase)
}

// lokiSelector builds the LogQL stream selector server-side. Both label values
// come from dagweave-owned data (the run's workflow id and the server-supplied
// node id) and are LogQL-escaped, so the client cannot inject or alter the
// selector. The workflow matcher selects and does not authorise: the caller's
// right to this node is settled in getNodeLogs before anything here is built, so
// widening or dropping a matcher here costs precision and not isolation.
//
// The label names (workflow, node, container) are the ones the connector's Vector
// DaemonSet remaps each stream to: it reads the pod's dagweave.io/workflow-id
// label -&gt; stream label "workflow", the Argo workflows.argoproj.io/node-id pod
// annotation -&gt; "node", and the k8s container name -&gt; "container". Vector writes no
// tenant_id at all: logs go to the connector's forwarder, and log_ingest.go sets
// X-Scope-OrgID from the connector row the assertion authenticated and drops
// whatever tenant the request named. Reads use that same value, run.OwnerID.
// (charts/connector vector-config.yaml)
func lokiSelector(workflowID, nodeID string, allContainers bool) string {
	// Only "main" by default: the step's own output. allContainers drops the label
	// instead of naming the others, which is what keeps this right across both of
	// Argo's pod layouts.
	if allContainers {
		return fmt.Sprintf(`{workflow=%s,node=%s}`, logqlQuote(workflowID), logqlQuote(nodeID))
	}
	return fmt.Sprintf(`{workflow=%s,node=%s,container=%s}`,
		logqlQuote(workflowID), logqlQuote(nodeID), logqlQuote("main"))
}

// selectorFor reads a run Dagweave started by workflow id and one it did not by Argo's name; false when it has neither.
func selectorFor(run store.Run, nodeID string, allContainers bool) (string, bool) {
	// A schedule's pods carry no workflow label, whatever workflow the run is linked to.
	if !selectorByName(run) {
		return lokiSelector(run.WorkflowID, nodeID, allContainers), true
	}
	if run.ArgoName == "" {
		return "", false
	}
	return adoptedLokiSelector(run.ArgoNamespace, run.ArgoName, nodeID, allContainers), true
}

// adoptedLokiSelector matches chart 0.13.0's labels on a pod Dagweave did not start; workflow="" keeps out runs it did.
func adoptedLokiSelector(namespace, argoName, nodeID string, allContainers bool) string {
	sel := fmt.Sprintf(`{workflow="",argo_workflow=%s,namespace=%s,node=%s`,
		logqlQuote(argoName), logqlQuote(namespace), logqlQuote(nodeID))
	if !allContainers {
		sel += `,container="main"`
	}
	return sel + "}"
}

// logqlQuote returns a LogQL double-quoted string literal with the value's
// backslashes and quotes escaped, so an adversarial label value cannot break out
// of the selector.
func logqlQuote(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	return `"` + v + `"`
}

// lokiBodyCap bounds one Loki response. A page that fills it was cut mid-JSON, so
// it is refused and not read as a shorter log.
const lokiBodyCap = 8 << 20

var errLokiPageTooLarge = errors.New("loki page larger than the response cap")

// lokiEntry is one log line with its nanosecond timestamp, a fixed-width string so
// string order is time order.
type lokiEntry struct{ ns, txt string }

// queryRange issues a Loki query_range request for the server-built query under
// the caller's tenant and returns the concatenated log lines (oldest first). The
// tenant is carried in X-Scope-OrgID; it is never taken from the request.
func (s *LokiLogSource) queryRange(ctx context.Context, orgID, query string, limit int, start, end time.Time) (string, error) {
	entries, _, err := s.queryEntriesFit(ctx, orgID, query, "backward", limit, start, end)
	return joinEntries(entries), err
}

// errLokiUnavailable is all a caller may show of a failed Loki read. Loki's own text
// (its limits, its tenant, its query) goes to the server log.
var errLokiUnavailable = errors.New("The log store did not answer.")

// queryEntriesFit reads one page, halving the limit while the response would not fit
// the cap, and returns the limit that fit so the caller can tell a full page.
func (s *LokiLogSource) queryEntriesFit(ctx context.Context, orgID, query, direction string, limit int, start, end time.Time) ([]lokiEntry, int, error) {
	// Loki refuses a limit above its max_entries_limit_per_query; the pagers
	// already stop at fullLogPageMax, so a one-shot read must not ask for more.
	limit = min(limit, fullLogPageMax)
	for {
		entries, err := s.queryEntries(ctx, orgID, query, direction, limit, start, end)
		if errors.Is(err, errLokiPageTooLarge) && limit > 1 {
			limit /= 2
			continue
		}
		return entries, limit, err
	}
}

// queryEntries reads one page oldest first, whichever direction picked the page.
func (s *LokiLogSource) queryEntries(ctx context.Context, orgID, query, direction string, limit int, start, end time.Time) ([]lokiEntry, error) {
	q := url.Values{}
	q.Set("query", query)
	q.Set("limit", strconv.Itoa(limit))
	q.Set("direction", direction)
	if !start.IsZero() {
		q.Set("start", strconv.FormatInt(start.UnixNano(), 10))
	}
	if !end.IsZero() {
		q.Set("end", strconv.FormatInt(end.UnixNano(), 10))
	}

	reqURL := s.baseURL + "/loki/api/v1/query_range?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	// Multi-tenant Loki keys every read on this header. It is the caller's owning
	// team, resolved server-side, and the most important line for isolation.
	req.Header.Set("X-Scope-OrgID", orgID)

	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		log.Printf("loki query failed: %v", err)
		return nil, errLokiUnavailable
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, lokiBodyCap))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		log.Printf("loki query failed: %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
		return nil, errLokiUnavailable
	}
	if len(body) >= lokiBodyCap {
		return nil, errLokiPageTooLarge
	}
	return parseLokiEntries(body), nil
}

// parseLokiStreams pulls the log lines out of a Loki query_range streams
// response, ordered oldest first, and joins them with newlines.
func parseLokiStreams(body []byte) string { return joinEntries(parseLokiEntries(body)) }

// parseLokiEntries reads a query_range streams response into entries ordered
// oldest first. It tolerates a malformed body by returning what it can.
func parseLokiEntries(body []byte) []lokiEntry {
	var resp struct {
		Data struct {
			Result []struct {
				Values [][2]string `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return nil
	}
	var entries []lokiEntry
	for _, st := range resp.Data.Result {
		for _, v := range st.Values {
			entries = append(entries, lokiEntry{ns: v[0], txt: v[1]})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].ns < entries[j].ns })
	return entries
}

func joinEntries(entries []lokiEntry) string {
	var b strings.Builder
	for i, e := range entries {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(e.txt)
	}
	return b.String()
}

// markAttempts returns the entries' lines, page by page in time order, with a line of its own where each
// later execution of the node starts. A run that is retried keeps its node ids, so every execution's lines
// are in the same stream, told apart by the starts the run kept. last says no newer page follows.
func markAttempts(run store.Run, nodeID string) func(entries []lokiEntry, last bool) []string {
	var nodes []runNode
	_ = json.Unmarshal(run.Nodes, &nodes)
	starts := run.Starts()[nodeID]
	for _, n := range nodes {
		if n.ID == nodeID && n.StartedAt != nil && !slices.ContainsFunc(starts, n.StartedAt.Equal) {
			starts = append(starts, *n.StartedAt)
		}
	}
	slices.SortFunc(starts, time.Time.Compare)
	next, seen := 0, false
	return func(entries []lokiEntry, last bool) []string {
		var lines []string
		pass := func(ns string) {
			due := -1
			for next < len(starts) && (ns == "" || ns >= strconv.FormatInt(starts[next].UnixNano(), 10)) {
				due, next = next, next+1
			}
			if due >= 0 && seen {
				lines = append(lines, "--- This step was run again at "+starts[due].UTC().Format(time.DateTime)+" UTC. The lines above are from an earlier attempt. ---")
			}
		}
		for _, e := range entries {
			pass(e.ns)
			seen = true
			lines = append(lines, e.txt)
		}
		// A latest execution with no lines yet still says the ones above are old.
		if last {
			pass("")
		}
		return lines
	}
}

// Paging for a full read. Loki refuses a page over its max_entries_limit_per_query,
// 5000 by default, so a log longer than that is read as forward pages, each starting
// at the last timestamp the one before it ended on.
const (
	fullLogPage    = 1000
	fullLogPageMax = 5000
)

// StreamFull reads the node's whole log, oldest line first, and hands each page of
// lines to emit as it arrives, so a log of any length costs one page of memory. It
// reports whether any line was emitted; false with a nil error means there was no
// content and the caller should answer with Fetch's explanation instead.
// The selector, tenant and range are built exactly as Fetch builds them.
func (s *LokiLogSource) StreamFull(ctx context.Context, run store.Run, nodeID string, opts LogFetchOptions, emit func(lines []string) error) (bool, error) {
	start, end := s.window(run, opts)
	query, ok := selectorFor(run, nodeID, opts.AllContainers)
	if !ok {
		return false, nil
	}
	if start.IsZero() {
		start = time.Now().Add(-maxLogSince)
	}
	var (
		started bool
		cur     = strconv.FormatInt(start.UnixNano(), 10)
		skip    int // lines already emitted at timestamp cur
		limit   = fullLogPage
		lines   = markAttempts(run, nodeID)
	)
	for {
		from, _ := strconv.ParseInt(cur, 10, 64)
		entries, used, err := s.queryEntriesFit(ctx, run.OwnerID, query, "forward", limit, time.Unix(0, from), end)
		if err != nil {
			return started, err
		}
		page := entries
		for skip > 0 && len(page) > 0 && page[0].ns == cur {
			page, skip = page[1:], skip-1
		}
		if out := lines(page, len(entries) < used); len(out) > 0 {
			if err := emit(out); err != nil {
				return true, err
			}
			started = true
		}
		if len(entries) < used {
			return started, nil
		}
		last := entries[len(entries)-1].ns
		if last == cur {
			// The whole page sits on one timestamp: widen it until the page reaches past it.
			if used >= fullLogPageMax {
				n, _ := strconv.ParseInt(last, 10, 64)
				cur, skip = strconv.FormatInt(n+1, 10), 0
				continue
			}
			limit = min(used*2, fullLogPageMax)
			continue
		}
		skip = 0
		for i := len(entries); i > 0 && entries[i-1].ns == last; i-- {
			skip++
		}
		cur = last
	}
}
