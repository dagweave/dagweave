// Public routes for what the UI does beyond the other public routes. Each hands the request to the
// UI's own handler, so the authz and feature checks are that handler's. This file
// only adds the field allowlist every public write has, and JSON where the UI
// sends something a script can't easily build.

package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// strictBody refuses a field T doesn't declare and passes the original bytes on.
// An empty body goes through, so the handler answers it the way it always has.
func strictBody[T any](next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var v T
		body, err := decodeStrict(r, &v)
		if err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next(w, r)
	}
}

// v1ImportBulk is the Import dialog's paste: one or many manifests in yaml,
// handed on as the plain text the UI sends.
func (s *Server) v1ImportBulk(w http.ResponseWriter, r *http.Request) {
	var req struct {
		YAML string `json:"yaml"`
	}
	if _, err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader([]byte(req.YAML)))
	s.importBulk(w, r)
}

// v1ScheduleTarget is where Deploy schedule puts a CronWorkflow.
type v1ScheduleTarget struct {
	ConnectorID    string `json:"connectorId"`
	Namespace      string `json:"namespace"`
	ArgoInstanceID string `json:"argoInstanceId"`
}

// v1Decompile is Open YAML: an Argo manifest in, the canvas's IR out.
func (s *Server) v1Decompile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Workflow string `json:"workflow"`
	}
	if _, err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader([]byte(req.Workflow)))
	s.decompile(w, r)
}

type v1PublishedRequest struct {
	Published bool `json:"published"`
}

type v1InstallRequest struct {
	Name string `json:"name"`
}

// storedIR reads a workflow the caller may read, with its id in it, as the canvas holds it.
func (s *Server) storedIR(w http.ResponseWriter, r *http.Request) (json.RawMessage, error) {
	id := r.PathValue("id")
	ir, obj, err := store.OwnedWorkflow(s.Store, id, s.ownerID(r))
	if err != nil {
		writeSentinelErr(w, err)
		return nil, err
	}
	if err := s.authorize(r, authz.ActionWorkflowRead, obj); err != nil {
		writeAuthzErr(w, err)
		return nil, err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(ir, &doc); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return nil, err
	}
	doc["workflowId"], _ = json.Marshal(id)
	out, err := json.Marshal(doc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return nil, err
	}
	return out, nil
}

// v1PublishTemplate is Publish as WorkflowTemplate, for a stored workflow rather than the canvas.
func (s *Server) v1PublishTemplate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name       string `json:"name"`
		WorkflowID string `json:"workflowId"`
		Visibility string `json:"visibility"`
	}
	if _, err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	r.SetPathValue("id", req.WorkflowID)
	ir, err := s.storedIR(w, r)
	if err != nil {
		return
	}
	body, err := json.Marshal(map[string]any{"name": req.Name, "ir": ir, "visibility": req.Visibility})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.publishTemplate(w, r)
}

// v1Decompose is the Code view's split into WorkflowTemplates, which mints a
// version of each one this workflow uses.
func (s *Server) v1Decompose(w http.ResponseWriter, r *http.Request) {
	if _, err := decodeStrict(r, &struct{}{}); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	ir, err := s.storedIR(w, r)
	if err != nil {
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(ir))
	r.URL.RawQuery = "mode=registry"
	s.compile(w, r)
}

// v1PublishRequest is Push to Git. workflow stands in for the UI's ir, in either
// format, and carries a linked workflow's edit.
type v1PublishRequest struct {
	Repo        string `json:"repo"`
	Path        string `json:"path"`
	Branch      string `json:"branch"`
	Mode        string `json:"mode"`
	Token       string `json:"token"`
	Decompose   bool   `json:"decompose"`
	Workflow    string `json:"workflow"`
	ContentHash string `json:"contentHash"`
	Overwrite   bool   `json:"overwrite"`
}

// v1Publish is the canvas's Push to Git.
func (s *Server) v1Publish(w http.ResponseWriter, r *http.Request) {
	var req v1PublishRequest
	if _, err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	out := publishRequest{Repo: req.Repo, Path: req.Path, Branch: req.Branch, Mode: req.Mode, Token: req.Token,
		Decompose: req.Decompose, ContentHash: req.ContentHash, Overwrite: req.Overwrite}
	if req.Workflow != "" {
		ir, ok := s.acceptDraft(w, r, req.Workflow, auditActionWorkflowPublish, r.PathValue("id"))
		if !ok {
			return
		}
		out.IR = ir
	}
	body, err := json.Marshal(out)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.publish(w, r)
}
