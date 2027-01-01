package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// v1RunRequest is the subset of the UI run body a token may send. It is an
// allowlist, the same way an MCP tool's arguments are: a field it does not name
// is refused, not silently dropped. `test` is missing because a test
// run is hidden from the history and left out of the health metrics, which is a
// reasonable affordance behind a browser session and a way to hide cluster work
// behind a token that lives for two years.
type v1RunRequest struct {
	ConnectorID    string `json:"connectorId"`
	Namespace      string `json:"namespace"`
	ArgoInstanceID string `json:"argoInstanceId"`
	// Clusters is the caller's ordered preference, validated by runWorkflow like
	// the UI's: the run goes to the first one that can take it.
	Clusters    []store.RunTarget `json:"clusters"`
	Params      map[string]string `json:"params"`
	Annotations map[string]string `json:"annotations"`
	// Attached files, inline or by the handle POST /api/v1/workflows/{id}/inputs returned.
	InputArtifacts map[string]runFile `json:"inputArtifacts"`
	InputHandles   map[string]string  `json:"inputHandles"`
}

// v1RunWorkflow refuses a body the public write does not declare, then hands the
// request on unchanged to the handler behind the UI's run button. It decides
// nothing about whether the run may happen: the authz gate,
// the dispatch scope and the audit record all stay in runWorkflow.
func (s *Server) v1RunWorkflow(w http.ResponseWriter, r *http.Request) {
	var req v1RunRequest
	body, err := decodeStrict(r, &req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.runWorkflow(w, r)
}

// v1RerunRun refuses the one rerun the public surface does not offer and hands
// the rest to the handler behind the run view's rerun button, which decides who
// may dispatch, which connector it lands on and what goes in the trail.
//
// The exception is a rerun of a test run. rerunRun keeps a test a test, and a
// test run is hidden from the history and left out of the health metrics, so over
// the public API that one rerun would be cluster work out of sight, started by a
// token that lives for two years. v1RunWorkflow refuses `test` on the way in for the same reason;
// this is the same refusal at the other end of the same hole.
//
// The run is read and its visibility checked first, in the order rerunRun does
// it, so a run the caller may not see is a 404 and not a hint about what it
// was.
func (s *Server) v1RerunRun(w http.ResponseWriter, r *http.Request) {
	orig, err := s.Runs.GetRun(r.PathValue("id"), s.ownerID(r))
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowRun, "run", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.requireMaySeeRun(r, orig); err != nil {
		s.refuseUnread(r, authz.ActionWorkflowRun, "run", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	// Source carries a pre-migration test run that never got the Test marker.
	if orig.Test || orig.Source == store.RunSourceTest {
		s.recordAudit(r, s.ownerID(r), auditActionWorkflowRun, store.AuditOutcomeDenied, "workflow", orig.WorkflowID,
			map[string]string{"reason": "rerun_of_test_run", "runId": orig.ID})
		writeError(w, http.StatusBadRequest, errRerunOfATestRun)
		return
	}
	s.rerunRun(w, r)
}

// v1StopRun hands a stop to the handler behind the run view's Stop button, which
// holds the authz gate, the machine-owner check and the trail. A stop carries no
// body, so anything but nothing or {} is refused like any undeclared field.
func (s *Server) v1StopRun(w http.ResponseWriter, r *http.Request) {
	if _, err := decodeStrict(r, &struct{}{}); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.stopRun(w, r)
}

// The four below are v1StopRun's siblings: the handler behind the run view's button, with no body
// except the steps that terminate and resume may name.
func (s *Server) v1TerminateRun(w http.ResponseWriter, r *http.Request) {
	if !stepsBody(w, r) {
		return
	}
	s.terminateRun(w, r)
}

func (s *Server) v1SuspendRun(w http.ResponseWriter, r *http.Request) {
	if !noBody(w, r) {
		return
	}
	s.suspendRun(w, r)
}

func (s *Server) v1RetryRun(w http.ResponseWriter, r *http.Request) {
	if !noBody(w, r) {
		return
	}
	s.retryRun(w, r)
}

func (s *Server) v1ResumeRun(w http.ResponseWriter, r *http.Request) {
	if !stepsBody(w, r) {
		return
	}
	s.resumeRun(w, r)
}

// noBody refuses a body the way an undeclared field is refused, and reports whether to go on.
func noBody(w http.ResponseWriter, r *http.Request) bool {
	if _, err := decodeStrict(r, &struct{}{}); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, err)
		return false
	}
	return true
}

// stepsBody is noBody for a decision: it also takes {"steps": "..."}, and leaves the body for the handler to read.
func stepsBody(w http.ResponseWriter, r *http.Request) bool {
	var in struct {
		Steps string `json:"steps"`
	}
	body, err := decodeStrict(r, &in)
	if err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, err)
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return true
}

// v1LabelsRequest is the whole body of a relabelling: the replacement set.
type v1LabelsRequest struct {
	Labels []string `json:"labels"`
}

// v1SetWorkflowLabels replaces a workflow's labels through the handler the
// workspace's label editor calls, which is where the authz gate and the trail
// live. All this adds is the allowlist every public write gets, plus a body that
// has to name the field: labels are replaced wholesale, so a body that forgot
// them would strip every label the workflow had.
func (s *Server) v1SetWorkflowLabels(w http.ResponseWriter, r *http.Request) {
	var req v1LabelsRequest
	body, err := decodeStrict(r, &req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if req.Labels == nil {
		writeError(w, http.StatusBadRequest, errLabelsRequired)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.setWorkflowLabels(w, r)
}

// v1SaveRequest is the whole body of a save: one candidate document, in either
// shape the checker accepts. baseVersion is the version the caller edited, and an
// update must quote it.
type v1SaveRequest struct {
	Workflow    string `json:"workflow"`
	BaseVersion string `json:"baseVersion,omitempty"`
}

// v1SavedWorkflow is what a save answers with: where the workflow landed, and the
// version the next update has to quote.
type v1SavedWorkflow struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

var (
	errSaveWorkflowRequired = errors.New("workflow is required: send the candidate document as a string, either Argo YAML or dagweave IR JSON")
	errBaseVersionRequired  = errors.New("baseVersion is required: quote the version the save you are editing came back with")
	errLabelsRequired       = errors.New("labels is required: send the whole set the workflow should end up with, or [] to clear it")
	errRerunOfATestRun      = errors.New("This was a test run, so it can't be rerun from the API. Run it from the builder instead.")
)

// v1CreateWorkflow checks a draft and, if it survives, creates it through the very
// handler the canvas posts to, which is where the authz gate, the onboarding gate,
// catalog resolution and the audit record all live.
func (s *Server) v1CreateWorkflow(w http.ResponseWriter, r *http.Request) {
	var req v1SaveRequest
	if _, err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if req.BaseVersion != "" {
		writeError(w, http.StatusBadRequest, errors.New("Leave out baseVersion when you create a workflow. It's only for updates."))
		return
	}
	ir, ok := s.acceptDraft(w, r, req.Workflow, auditActionWorkflowCreate, "")
	if !ok {
		return
	}

	r.Body = io.NopCloser(bytes.NewReader(ir))
	rec := &capturedResponse{header: http.Header{}}
	s.createWorkflow(rec, r)
	if rec.status != http.StatusOK {
		copyCaptured(w, rec)
		return
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.body.Bytes(), &created); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.answerSaved(w, r, created.ID)
}

// v1UpdateWorkflow checks a draft, refuses it if the workflow moved on since the
// version the caller quoted, and otherwise replaces it through the handler the
// canvas saves with. Ownership is that handler's: a seeded global is refused here
// exactly as the canvas is refused.
func (s *Server) v1UpdateWorkflow(w http.ResponseWriter, r *http.Request) {
	var req v1SaveRequest
	if _, err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if req.BaseVersion == "" {
		writeError(w, http.StatusBadRequest, errBaseVersionRequired)
		return
	}
	id := r.PathValue("id")
	ir, ok := s.acceptDraft(w, r, req.Workflow, auditActionWorkflowUpdate, id)
	if !ok {
		return
	}
	current, err := s.writableWorkflow(s.ownerID(r), id)
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowWrite, "workflow", id, err)
		writeSentinelErr(w, err)
		return
	}
	if v := workflowVersion(current); v != req.BaseVersion {
		s.recordAudit(r, s.ownerID(r), auditActionWorkflowUpdate, store.AuditOutcomeDenied, "workflow", id,
			map[string]string{"reason": "stale_base_version"})
		writeError(w, http.StatusConflict, errBaseVersionStale(v))
		return
	}

	r.Body = io.NopCloser(bytes.NewReader(ir))
	rec := &capturedResponse{header: http.Header{}}
	s.updateWorkflow(rec, r)
	if rec.status != http.StatusOK {
		copyCaptured(w, rec)
		return
	}
	s.answerSaved(w, r, id)
}

// acceptDraft puts the document through the very checks the validate endpoint
// runs and returns the graph they ran against. A draft carrying an error is
// refused with the same faults the check would have reported, and the refusal is
// recorded, because an attempted save is an attempt.
func (s *Server) acceptDraft(w http.ResponseWriter, r *http.Request, doc, action, objectID string) (json.RawMessage, bool) {
	if strings.TrimSpace(doc) == "" {
		writeError(w, http.StatusBadRequest, errSaveWorkflowRequired)
		return nil, false
	}
	res := validateWorkflowDocument([]byte(doc))
	if !res.Valid {
		s.recordAudit(r, s.ownerID(r), action, store.AuditOutcomeDenied, "workflow", objectID,
			map[string]any{"reason": "invalid_workflow", "faults": len(res.Faults)})
		writeJSON(w, http.StatusUnprocessableEntity, res)
		return nil, false
	}
	return res.ir, true
}

// answerSaved re-reads what actually landed, so the version it hands back covers
// the catalog rewriting the create path does, and not just the bytes that arrived.
func (s *Server) answerSaved(w http.ResponseWriter, r *http.Request, id string) {
	stored, err := s.Store.Get(id, s.ownerID(r))
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	w.Header().Set("ETag", strconv.Quote(workflowVersion(stored)))
	writeJSON(w, http.StatusOK, v1SavedWorkflow{ID: id, Version: workflowVersion(stored)})
}

// writableWorkflow returns the IR an update would replace, or ErrNotFound when the
// id is not one this owner may write.
func (s *Server) writableWorkflow(owner, id string) (json.RawMessage, error) {
	return s.Store.Get(id, owner)
}

// errBaseVersionStale names the current version, so a refused client knows what to quote after it re-reads.
func errBaseVersionStale(current string) error {
	return fmt.Errorf("This workflow has changed since the version you sent. The current version is %s. "+
		"Get the workflow again to see what changed, reapply your edit and send that version.", current)
}

// v1WorkflowRow is a list row with the version an update has to quote.
type v1WorkflowRow struct {
	store.Summary
	Version string `json:"version"`
}

// v1ListWorkflows is the UI's list with each row's version added. The list
// holds no IR, so each row costs one read.
func (s *Server) v1ListWorkflows(w http.ResponseWriter, r *http.Request) {
	rec := &capturedResponse{header: http.Header{}}
	s.listWorkflows(rec, r)
	if rec.status != http.StatusOK {
		copyCaptured(w, rec)
		return
	}
	var rows []store.Summary
	if err := json.Unmarshal(rec.body.Bytes(), &rows); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]v1WorkflowRow, 0, len(rows))
	for _, row := range rows {
		ir, err := s.Store.Get(row.ID, s.ownerID(r))
		if errors.Is(err, store.ErrNotFound) {
			continue // deleted since the list was read
		}
		if err != nil {
			writeSentinelErr(w, err)
			return
		}
		out = append(out, v1WorkflowRow{Summary: row, Version: workflowVersion(ir)})
	}
	w.Header().Set("X-Total-Count", rec.header.Get("X-Total-Count"))
	writeJSON(w, http.StatusOK, out)
}

// workflowVersion fingerprints a stored graph. It is derived, not counted,
// so no schema knows about it and two servers agree without coordinating.
func workflowVersion(ir json.RawMessage) string {
	sum := sha256.Sum256(ir)
	return hex.EncodeToString(sum[:])
}

// decodeStrict reads a public write's body as an allowlist: a field the endpoint
// does not declare is refused, not silently dropped. It hands back the
// bytes it read, so a wrapper that only vets the body can pass the original on to
// the UI handler and not a re-encoding of it.
func decodeStrict(r *http.Request, v any) ([]byte, error) {
	body, err := readBody(r)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	return body, dec.Decode(v)
}
