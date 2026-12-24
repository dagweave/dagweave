package api

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/dagweave/dagweave/store"
)

// LogSource resolves one run node's logs. It is the swappable backend behind the
// single GET /api/runs/{id}/nodes/{nodeId}/logs endpoint the UI always calls.
// Owner-scoping is done by the handler before Fetch is called (the run passed in
// has already been verified to belong to the caller), so a source never re-checks
// ownership. The security-critical property a source must uphold is that any
// label selector / tenant it derives comes from the server-owned run (run.OwnerID,
// run.WorkflowID, run.ArgoName) and the server-supplied nodeID, never from client
// input: opts carries only sanitised tail/since knobs.
type LogSource interface {
	Fetch(ctx context.Context, run store.Run, nodeID string, opts LogFetchOptions) (LogResult, error)
}

// LogFetchOptions are the only client-influenced inputs a source sees, and both
// are sanitised/bounded by the handler (sanitizeLogOptions). There is no
// selector/query/label field here: the client cannot express which stream to
// read, because the server derives that from the run it already owner-scoped.
type LogFetchOptions struct {
	// Tail is the maximum number of trailing log lines to return, already clamped
	// to [1, maxLogTail].
	Tail int
	// Since is the look-back window, already clamped to [0, maxLogSince]. Zero
	// means "no explicit window" (the source applies its own default/retention).
	Since time.Duration
	// AllContainers includes the rest of the pod's containers, whatever Argo's
	// layout put there. Default false returns only the "main" container, the
	// step's own output, which is what a user almost always wants.
	AllContainers bool
	// Before, when nonzero, is a Loki nanosecond timestamp: only lines older than it are
	// read. It is the cursor a result's Earlier hands back, so a reader can page back
	// through a log longer than one tail.
	Before int64
}

// LogResultKind discriminates how a LogResult delivers logs. The UI renders each
// kind differently but never learns which concrete source produced it.
type LogResultKind string

const (
	// LogResultPointer is a reference to an external log object (an Argo artifact
	// location). dagweave does not hold the user's artifact credentials, so it
	// does not proxy the bytes: the caller follows the pointer out-of-band. This
	// is what ArtifactLogSource always returns.
	LogResultPointer LogResultKind = "pointer"
	// LogResultContent is inline log text the server fetched on the caller's
	// behalf (LokiLogSource). The bytes were served from dagweave-hosted storage,
	// so proxying them is in-trust-boundary.
	LogResultContent LogResultKind = "content"
	// LogResultExpired means the logs fell outside the retention window (or
	// are not available yet). The panel shows a "logs expired / not available"
	// state.
	LogResultExpired LogResultKind = "expired"
	// LogResultNone means there are no logs for this node (or logs are not
	// retained for this node).
	LogResultNone LogResultKind = "none"
	// LogResultCollecting means logs are expected for this node but are not in the
	// backend yet: the node just reached a terminal phase (or is still running) and
	// the in-cluster log pipeline (Vector -&gt; Loki) is still ingesting them. It is
	// distinct from None so the UI shows a non-alarming "collecting…" state and
	// auto-retries, instead of a flat "no logs" that reads as broken.
	LogResultCollecting LogResultKind = "collecting"
)

// LogResult is the single response shape the endpoint returns for every source,
// so the UI is source-agnostic. Location is set only for a pointer, Content only
// for inline content, and Message carries the human explanation on
// expired/none.
type LogResult struct {
	Kind     LogResultKind `json:"kind"`
	NodeID   string        `json:"nodeId"`
	Location string        `json:"location,omitempty"`
	Content  string        `json:"content,omitempty"`
	Message  string        `json:"message,omitempty"`
	// NotHosted rides on a collecting or none result when the team has never sent
	// us a log line, so the empty read is not lag. See markNotHosted.
	NotHosted bool `json:"notHosted,omitempty"`
	// Earlier is set when the content is a tail with more log before it. Pass it as
	// ?before= to read the page that ends where this one starts, or ?download=1 for
	// the whole log in one stream.
	Earlier string `json:"earlier,omitempty"`
	// Reason says why an empty read is empty, when the server can tell.
	Reason LogEmptyReason `json:"reason,omitempty"`
}

// LogEmptyReason names what an empty read means, so the run view can say it instead of waiting.
type LogEmptyReason string

const (
	// LogReasonPrintedNothing: the step finished and its pod's other containers logged, but main wrote nothing.
	LogReasonPrintedNothing LogEmptyReason = "printed-nothing"
	// LogReasonConnectorUpgrade: a run Dagweave did not start, on a connector whose chart does not ship those logs yet.
	LogReasonConnectorUpgrade LogEmptyReason = "connector-upgrade"
)

// ArtifactLogSource is the default source, active whenever LOKI_URL is unset. It
// resolves the node's stored LogRef (runs.logs JSONB is a list of {nodeId,
// location} pointers, not content) and returns the location as a pointer.
// dagweave never holds the user's object-store credentials, so it returns
// the pointer and does not proxy the bytes: the client fetches the object
// itself. Owner-scoping happened in the handler, so this only reads the run it
// was handed.
type ArtifactLogSource struct{}

// Fetch returns the node's log pointer, or LogResultNone when the run carries no
// log ref for that node. opts is ignored: an external artifact pointer has no
// server-side tail/since to apply.
func (ArtifactLogSource) Fetch(_ context.Context, run store.Run, nodeID string, _ LogFetchOptions) (LogResult, error) {
	loc := logLocationFor(run, nodeID)
	if loc == "" {
		return LogResult{Kind: LogResultNone, NodeID: nodeID, Message: noLogStorageMessage(run)}, nil
	}
	return LogResult{Kind: LogResultPointer, NodeID: nodeID, Location: loc}, nil
}

// noLogStorageMessage says why a step has no log. A run with no log refs at all is the
// signature of a server with no log store (this source is only active when LOKI_URL is
// unset), so the reader is told how to turn one on instead of that nothing was recorded.
func noLogStorageMessage(run store.Run) string {
	if len(run.Logs) > 0 {
		return "no logs recorded for this step"
	}
	return "This server isn't storing step logs, so there are none to show here. " +
		"To turn log storage on, set LOKI_URL on the server (server.lokiUrl in the Helm chart values)."
}

// logLocationFor returns the stored LogRef location for nodeID, or "" if none.
// It decodes runs.logs, the []runLog{nodeId, location} pointer list.
func logLocationFor(run store.Run, nodeID string) string {
	if len(run.Logs) == 0 {
		return ""
	}
	var logs []runLog
	if json.Unmarshal(run.Logs, &logs) != nil {
		return ""
	}
	for _, l := range logs {
		if l.NodeID == nodeID {
			return l.Location
		}
	}
	return ""
}

// nodePhaseFor returns the reported phase of nodeID within the run, or "" if the
// node is absent. It backs the failed-step-only retention policy.
func nodePhaseFor(run store.Run, nodeID string) string {
	if len(run.Nodes) == 0 {
		return ""
	}
	var nodes []runNode
	if json.Unmarshal(run.Nodes, &nodes) != nil {
		return ""
	}
	for _, n := range nodes {
		if n.ID == nodeID {
			return n.Phase
		}
	}
	return ""
}

// Log-option bounds. tail defaults to defaultLogTail and is capped at maxLogTail;
// since is capped at maxLogSince. These bound the client's only inputs so a
// caller cannot ask a source for an unbounded scan.
const (
	defaultLogTail = 200
	maxLogTail     = 5000
	maxLogSince    = 30 * 24 * time.Hour
)

// sanitizeLogOptions turns the raw ?tail= / ?since= query values into bounded
// LogFetchOptions. It is the single choke point that keeps client input from
// reaching a source unbounded. It produces no selector at all, so the
// client cannot influence which stream is read. since parses a Go duration
// (e.g. "1h", "30m"); anything unparseable or non-positive means "no window".
func sanitizeLogOptions(tailRaw, sinceRaw, containersRaw, beforeRaw string) LogFetchOptions {
	tail := atoiOr(tailRaw, defaultLogTail)
	if tail <= 0 {
		tail = defaultLogTail
	}
	if tail > maxLogTail {
		tail = maxLogTail
	}
	var since time.Duration
	if sinceRaw != "" {
		if d, err := time.ParseDuration(sinceRaw); err == nil && d > 0 {
			since = d
		}
	}
	if since > maxLogSince {
		since = maxLogSince
	}
	before, _ := strconv.ParseInt(beforeRaw, 10, 64)
	if before < 0 {
		before = 0
	}
	return LogFetchOptions{Tail: tail, Since: since, AllContainers: containersRaw == "all", Before: before}
}
