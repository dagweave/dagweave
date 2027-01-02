package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// loadNodeForLogs is what every read of a step's log checks first, and writes the refusal itself
// when it fails: the run is the caller's, the caller may read its logs, and the node is one the run reported.
func (s *Server) loadNodeForLogs(w http.ResponseWriter, r *http.Request) (run store.Run, nodeID string, ok bool) {
	runID := r.PathValue("id")
	nodeID = r.PathValue("nodeId")

	// Owner-scoped load: a run belonging to another owner returns ErrNotFound -&gt;
	// 404, identical to a run that does not exist. No cross-owner probing.
	// It carries one node's half of the run.
	run, obj, err := store.OwnedRunForNodeLogs(s.Runs, runID, s.ownerID(r), nodeID)
	if err != nil {
		writeSentinelErr(w, err)
		return store.Run{}, "", false
	}

	// Authz-only: retention is applied through the source's retention window below, not by refusing.
	// run:logs, not run:read, because a step prints things the run row never carries.
	if err := s.authorize(r, authz.ActionRunLogs, obj); err != nil {
		writeAuthzErr(w, err)
		//failopen:allow loadNodeForLogs open=false 0326-the-error-that-became-an-answer.md -- the error response is already written, so false stops the handler instead of reading the log
		return store.Run{}, "", false
	}
	if err := s.requireMaySeeRun(r, run); err != nil {
		writeSentinelErr(w, err)
		//failopen:allow loadNodeForLogs open=false 0326-the-error-that-became-an-answer.md -- the error response is already written, so false stops the handler instead of reading the log
		return store.Run{}, "", false
	}
	// Every run of a workflow shares the selector's workflow label, so an unchecked node id reads the sibling run it came from.
	if !runReportedNode(run, nodeID) {
		writeSentinelErr(w, store.ErrNotFound)
		return store.Run{}, "", false
	}
	return run, nodeID, true
}

// getNodeLogs is GET /api/runs/{id}/nodes/{nodeId}/logs?tail=&amp;since=&amp;before=&amp;download=,
// the single endpoint the UI always calls to read one run node's logs, regardless
// of which backend serves them.
//
// It is owner-scoped and does not probe: it loads the run scoped to the caller's
// owner id, so another owner's run id is indistinguishable from a missing one
// (both 404). It then checks the node against that run, because nodeId is the
// second identifier the caller supplies and the run id is the only one the load
// verified. Only after both checks does it hand the verified run to the configured
// LogSource. The client's ?tail / ?since are sanitised and bounded; the client never
// supplies a selector, tenant, or query: the source derives those server-side
// from the owner-scoped run.
func (s *Server) getNodeLogs(w http.ResponseWriter, r *http.Request) {
	run, nodeID, ok := s.loadNodeForLogs(w, r)
	if !ok {
		return
	}
	opts := sanitizeLogOptions(r.URL.Query().Get("tail"), r.URL.Query().Get("since"), r.URL.Query().Get("containers"), r.URL.Query().Get("before"))
	m, onMachine, err := s.machineOf(run)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	download := r.URL.Query().Get("download") != ""
	if download {
		// The whole log: a Loki log streams page by page, anything else is read in one piece.
		opts.Tail = math.MaxInt32
		if lk, ok := s.logSource().(*LokiLogSource); ok && !onMachine {
			if s.streamLokiLog(w, r, lk, run, nodeID, opts) {
				return
			}
		}
	}
	var res LogResult
	if onMachine {
		res, err = s.machineNodeLogs(r.Context(), run, m, nodeID, opts)
	} else {
		res, err = s.logSource().Fetch(r.Context(), run, nodeID, opts)
		if err == nil {
			s.markNotHosted(run, nodeID, &res)
			s.markAdoptedNotShipped(run, m, &res)
		}
	}
	if errors.Is(err, errStoreUnavailable) {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if err != nil {
		// A backend (Loki) failure is an upstream error, not the caller's fault.
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if download && res.Kind == LogResultContent {
		setLogDownloadHeaders(w, nodeID)
		_, _ = io.WriteString(w, res.Content+"\n")
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// logFilenameUnsafe is whatever a node id may hold that a Content-Disposition filename must not.
var logFilenameUnsafe = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func setLogDownloadHeaders(w http.ResponseWriter, nodeID string) {
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Content-Disposition", `attachment; filename="`+logFilenameUnsafe.ReplaceAllString(nodeID, "_")+`.log"`)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
}

// streamLokiLog writes a node's whole Loki log as a download and reports whether it
// answered. False means there was nothing to stream and nothing was written, so the
// caller gives the usual explanation (collecting, expired, none) instead. Once the
// first page is out the status is spent, so a failure after that aborts the response
// and the client sees a broken transfer and not a log that ends early without notice.
func (s *Server) streamLokiLog(w http.ResponseWriter, r *http.Request, lk *LokiLogSource, run store.Run, nodeID string, opts LogFetchOptions) bool {
	rc := http.NewResponseController(w)
	started := false
	got, err := lk.StreamFull(r.Context(), run, nodeID, opts, func(lines []string) error {
		if !started {
			setLogDownloadHeaders(w, nodeID)
			started = true
		}
		var b strings.Builder
		for _, l := range lines {
			b.WriteString(l)
			b.WriteByte('\n')
		}
		if _, err := io.WriteString(w, b.String()); err != nil {
			return err
		}
		return rc.Flush()
	})
	if err != nil {
		if started {
			panic(http.ErrAbortHandler)
		}
		writeError(w, http.StatusBadGateway, err)
	}
	return got || err != nil
}

// notHostedLogsMessage is what the run view shows in place of "Loading logs…"
// for a team whose cluster has never sent us a log line.
const notHostedLogsMessage = "This cluster doesn't send step logs to your Dagweave server, so there are none to show here. " +
	"Its connector keeps them in the cluster or sends them to your own log store. " +
	"To see them here, set logForwarder.enabled=true, logs.sink.type=loki and logs.sink.loki.dagweaveHosted=true in the connector's Helm values."

// markNotHosted flags an empty hosted read for a team our Loki has never received
// a line from. The connector reports no sink, so this is the closest the server
// can get to knowing the logs went elsewhere. It is per team, not per cluster: a
// team with one hosted cluster and one that keeps its logs gets no flag on either,
// which is the quiet way to be wrong. A ledger that cannot answer flags nothing.
func (s *Server) markNotHosted(run store.Run, nodeID string, res *LogResult) {
	teamID := run.OwnerID
	if res.Kind != LogResultCollecting && res.Kind != LogResultNone {
		return
	}
	// A step that has not finished, or ran no pod, has sent nothing yet or never will.
	if n, ok := runNodeByID(run, nodeID); ok && (!(n.Phase == "SUCCEEDED" || n.Phase == "FAILED" || n.Phase == "ERROR") ||
		n.Type == "Suspend" || (n.HasPod != nil && !*n.HasPod)) {
		return
	}
	if _, hosted := s.logSource().(*LokiLogSource); !hosted {
		return
	}
	ledger, ok := s.Store.(store.LogUsageStore)
	if !ok {
		return
	}
	if ever, err := ledger.EverMeteredLogs(teamID); err != nil || ever {
		return
	}
	res.NotHosted = true
	res.Message = notHostedLogsMessage
}

// adoptedLogsChart is the first connector chart whose Vector ships runs Dagweave did not start.
const adoptedLogsChart = "0.13.0"

// markAdoptedNotShipped explains an empty read of a run Dagweave did not start whose connector predates shipping those logs.
func (s *Server) markAdoptedNotShipped(run store.Run, c store.Connector, res *LogResult) {
	if res.NotHosted || (res.Kind != LogResultCollecting && res.Kind != LogResultNone) {
		return
	}
	if !run.Adopted || run.WorkflowID != "" || c.ID == "" || reportsAdoptedRunLogs(c) {
		return
	}
	if _, hosted := s.logSource().(*LokiLogSource); !hosted {
		return
	}
	res.Kind = LogResultNone
	res.Reason = LogReasonConnectorUpgrade
	res.Message = fmt.Sprintf("Dagweave didn't start this run, so this cluster's connector doesn't send its logs yet. "+
		"Upgrade the connector to chart %s or later and runs like this one will show their logs here.", adoptedLogsChart)
}

// reportsAdoptedRunLogs is whether the connector mentions adoptedRunLogs at all; false there means not hosted, not old.
func reportsAdoptedRunLogs(c store.Connector) bool {
	for _, si := range c.ServedInstances {
		for _, f := range si.Features {
			if f.Name == "adoptedRunLogs" {
				return true
			}
		}
	}
	return false
}

// runReportedNode reports whether nodeID is one of the nodes this run reported,
// by its status entry or its log pointer. It matches on the id and not on the
// lists being non-empty, so it holds whether or not the caller narrowed them.
func runReportedNode(run store.Run, nodeID string) bool {
	if nodeID == "" {
		return false
	}
	var nodes []runNode
	if json.Unmarshal(run.Nodes, &nodes) == nil {
		for _, n := range nodes {
			if n.ID == nodeID {
				return true
			}
		}
	}
	// A connector that reported a pointer and no node status still ran the step.
	var logs []runLog
	if json.Unmarshal(run.Logs, &logs) == nil {
		for _, l := range logs {
			if l.NodeID == nodeID {
				return true
			}
		}
	}
	return false
}

// logSource returns the configured log backend, defaulting to ArtifactLogSource
// (pointer semantics) when none is wired, so with no LOKI_URL the endpoint
// serves the stored LogRef pointer, exactly as the run detail does.
func (s *Server) logSource() LogSource {
	if s.LogSource != nil {
		return s.LogSource
	}
	if s.PodLogs != nil {
		return podLogSource{pods: s.PodLogs, connectors: s.Connectors, next: ArtifactLogSource{}}
	}
	return ArtifactLogSource{}
}
