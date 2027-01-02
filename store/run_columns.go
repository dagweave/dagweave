// The columns of the runs table, once: the name in SQL, where the value lands in
// a Run, and whether the three run lists select it. Both SELECT lists, both scans
// and Memory's list view are derived from this table, so the narrow list cannot
// drift from the wide one, and a column added without answering all three does
// not compile.
package store

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
)

type runField struct {
	column string
	into   func(*Run) any
	onList bool
}

// An off-list column is a payload nothing in a list row renders.
const (
	onList  = true
	offList = false
)

// Order is CreateRun's placeholder order; only the flag is free to change.
var runFields = []runField{
	{"id", func(r *Run) any { return &r.ID }, onList},
	{"owner_id", func(r *Run) any { return &r.OwnerID }, onList},
	{"connector_id", func(r *Run) any { return &r.ConnectorID }, onList},
	{"workflow_id", func(r *Run) any { return &r.WorkflowID }, onList},
	{"trigger_id", func(r *Run) any { return &r.TriggerID }, onList},
	{"command_id", func(r *Run) any { return &r.CommandID }, onList},
	{"argo_namespace", func(r *Run) any { return &r.ArgoNamespace }, onList},
	{"argo_name", func(r *Run) any { return &r.ArgoName }, onList},
	{"argo_uid", func(r *Run) any { return &r.ArgoUID }, onList},
	{"argo_instance_id", func(r *Run) any { return &r.ArgoInstanceID }, onList},
	{"phase", func(r *Run) any { return &r.Phase }, onList},
	{"message", func(r *Run) any { return &r.Message }, onList},
	{"progress", func(r *Run) any { return &r.Progress }, onList},
	{"nodes", func(r *Run) any { return &r.Nodes }, offList},
	{"artifacts", func(r *Run) any { return &r.Artifacts }, offList},
	{"logs", func(r *Run) any { return &r.Logs }, offList},
	{"started_at", func(r *Run) any { return &r.StartedAt }, onList},
	{"finished_at", func(r *Run) any { return &r.FinishedAt }, onList},
	{"created_at", func(r *Run) any { return &r.CreatedAt }, onList},
	{"source", func(r *Run) any { return &r.Source }, onList},
	{"actor_id", func(r *Run) any { return &r.ActorID }, onList},
	{"resources", func(r *Run) any { return &r.Resources }, offList},
	{"root_cause_node", func(r *Run) any { return &r.RootCauseNode }, onList},
	{"root_cause_message", func(r *Run) any { return &r.RootCauseMessage }, onList},
	{"params", func(r *Run) any { return &r.Params }, offList},
	{"test", func(r *Run) any { return &r.Test }, onList},
	{"manifest", func(r *Run) any { return &r.Manifest }, offList},
	{"adopted", func(r *Run) any { return &r.Adopted }, onList},
	{"ir_hash", func(r *Run) any { return &r.IRHash }, onList},
	{"team_ids", func(r *Run) any { return &r.TeamIDs }, onList},
	{"dispatched_at", func(r *Run) any { return &r.DispatchedAt }, onList},
	{"placement", func(r *Run) any { return &r.Placement }, offList},
	{"input_artifacts", func(r *Run) any { return &r.InputArtifacts }, offList},
	{"upload_artifacts", func(r *Run) any { return &r.UploadArtifacts }, offList},
	{"local_owner_user_id", func(r *Run) any { return &r.LocalOwnerUserID }, onList},
	{"shared_at", func(r *Run) any { return &r.SharedAt }, onList},
	{"trace_id", func(r *Run) any { return &r.TraceID }, onList},
	{"triggered_by", func(r *Run) any { return &r.TriggeredBy }, onList},
	{"annotations", func(r *Run) any { return &r.Annotations }, offList},
	{"outputs", func(r *Run) any { return &r.Outputs }, offList},
	{"git_source", func(r *Run) any { return &r.GitSource }, offList},
	{"archived", func(r *Run) any { return &r.Archived }, onList},
	{"parent_run_id", func(r *Run) any { return &r.ParentRunID }, onList},
	{"start_fingerprint", func(r *Run) any { return &r.StartFingerprint }, onList},
	{"awaiting_step", func(r *Run) any { return &r.AwaitingStep }, onList},
	{"decisions", func(r *Run) any { return &r.Decisions }, onList},
	{"stop_requested", func(r *Run) any { return &r.StopRequested }, onList},
	{"stopped_by", func(r *Run) any { return &r.StoppedBy }, onList},
	{"suspended", func(r *Run) any { return &r.Suspended }, onList},
	{"node_starts", func(r *Run) any { return &r.NodeStarts }, offList},
}

// The two columns that hold a list with one entry per run node, and the key each
// one names its node under. GetRunForNodeLogs is the only read that narrows them.
var runPerNodeLists = map[string]string{"nodes": "id", "logs": "nodeId"}

var (
	runColumns        = columnList(runFields)
	runListFields     = onListOnly(runFields)
	runListColumns    = columnList(runListFields)
	runNodeLogColumns = nodeLogColumnList(runFields)
)

func columnList(fs []runField) string {
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = f.column
	}
	return strings.Join(names, ", ")
}

// nodeLogColumnList is columnList with the two per-node lists replaced by the
// entries naming $3, so Postgres builds one node's row rather than the run's.
//
// The path is strict and silent rather than jsonb_array_elements, which errors on
// a column holding anything but an array: GetRun is total over every row in the
// table and the read that replaces it has to be too. It is also the faster of the
// two on a ten-thousand-node list. The node id is bound into the path as a jsonb
// variable, never spliced into the path text.
func nodeLogColumnList(fs []runField) string {
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = f.column
		if key, ok := runPerNodeLists[f.column]; ok {
			names[i] = `jsonb_path_query_array(` + f.column +
				`, 'strict $[*] ? (@.` + key + ` == $n)', jsonb_build_object('n', $3::text), true) AS ` + f.column
		}
	}
	return strings.Join(names, ", ")
}

func onListOnly(fs []runField) []runField {
	out := make([]runField, 0, len(fs))
	for _, f := range fs {
		if f.onList {
			out = append(out, f)
		}
	}
	return out
}

func scanRun(row scannable) (Run, error) { return scanRunFields(row, runFields) }

func scanRunListRow(row scannable) (Run, error) { return scanRunFields(row, runListFields) }

func scanRunFields(row scannable, fs []runField) (Run, error) {
	var r Run
	into := make([]any, len(fs))
	for i, f := range fs {
		into[i] = f.into(&r)
	}
	if err := row.Scan(into...); err != nil {
		return Run{}, err
	}
	return r, nil
}

// Memory's half of the node narrowing, matching nodeLogColumnList entry for entry.
func runNodeLogRow(r Run, nodeID string) Run {
	r.Nodes = narrowToNode(r.Nodes, runPerNodeLists["nodes"], nodeID)
	r.Logs = narrowToNode(r.Logs, runPerNodeLists["logs"], nodeID)
	return r
}

// narrowToNode keeps the entries of a stored per-node list that name nodeID under
// key, in the order they were stored. It answers the two cases the jsonpath above
// answers: an absent column stays absent, and anything that is not an array of
// objects has no entry for any node.
//
// The list is the fan-out, so it is streamed through one reused buffer and each
// entry is read for its id alone. Unmarshalling the list instead copies every node
// on the run to find the one node the caller asked about, which on a ten-thousand
// node run costs more than the read it narrows.
func narrowToNode(raw json.RawMessage, key, nodeID string) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	kept := []json.RawMessage{}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err == nil && tok == json.Delim('[') {
		var entry json.RawMessage
		for dec.More() {
			if dec.Decode(&entry) != nil {
				break
			}
			var probe nodeListEntry
			if json.Unmarshal(entry, &probe) != nil {
				continue
			}
			if probe.named(key) == nodeID {
				kept = append(kept, append(json.RawMessage(nil), entry...))
			}
		}
	}
	out, err := json.Marshal(kept)
	if err != nil {
		return nil
	}
	return out
}

// nodeListEntry reads the node id off an entry of either per-node list without
// building a map of everything else on it. runPerNodeLists says which of the two
// keys a column uses; run_node_logs_test.go is what catches the two disagreeing.
type nodeListEntry struct {
	ID     string `json:"id"`
	NodeID string `json:"nodeId"`
}

func (e nodeListEntry) named(key string) string {
	if key == "nodeId" {
		return e.NodeID
	}
	return e.ID
}

// Memory's half of the same narrowing: what Postgres does not select, it does not return.
func runListRows(rs []Run) []Run {
	for i := range rs {
		for _, f := range runFields {
			if f.onList {
				continue
			}
			reflect.ValueOf(f.into(&rs[i])).Elem().SetZero()
		}
	}
	return rs
}
