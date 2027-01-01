// The route an attached file takes when it is too big to ride the run request.
// POST /api/workflows/{id}/inputs is multipart, so the file weighs itself and not
// 4/3 of itself, and it is answered with a signed handle naming where the
// connector put it. Every gate the run path runs before it would send the same
// file runs here first, in the same order, because a file already written into
// somebody's bucket cannot be taken back by a 400 afterwards.
package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/store"
)

// multipartOverhead is the room left for the boundaries and the four small form
// fields around the file, so the reader refuses a body and not the file.
const multipartOverhead = 16 << 10

// runInputUploadResponse is what the browser holds until it presses Run. The
// filename comes back because the server is what decided the object's last
// segment, and a dialog that showed a different one would be describing an object
// nobody wrote.
type runInputUploadResponse struct {
	Handle    string    `json:"handle"`
	Filename  string    `json:"filename"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// uploadRunInput is POST /api/workflows/{id}/inputs: put one attached file into
// the cluster's own object store now, and hand back the handle a later run
// request presents in place of the bytes.
//
// It authorizes exactly what starting the run authorizes and nothing more,
// workflow:run over this workflow plus the dispatch gate on this target, because
// this is a piece of dispatching a run brought forward, not a new power.
// Attaching a file needs no permission of its own; what it does need is the
// operator's artifactUploads toggle, which is in their cluster and is the
// connector's answer to give.
func (s *Server) uploadRunInput(w http.ResponseWriter, r *http.Request) {
	workflowID := r.PathValue("id")
	owner := s.ownerID(r)
	ir, obj, err := store.OwnedWorkflow(s.Store, workflowID, owner)
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowRun, "workflow", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowRun, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxHandleUploadBytes+multipartOverhead)
	if err := r.ParseMultipartForm(maxHandleUploadBytes); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf(
			"this upload is over the %d-byte limit one file may carry, or is not a multipart form: %w", maxHandleUploadBytes, err))
		return
	}
	connectorID := strings.TrimSpace(r.FormValue("connectorId"))
	namespace := strings.TrimSpace(r.FormValue("namespace"))
	argoInstanceID := strings.TrimSpace(r.FormValue("argoInstanceId"))
	artifact := strings.TrimSpace(r.FormValue("artifact"))
	if connectorID == "" || namespace == "" || artifact == "" {
		writeError(w, http.StatusBadRequest, errors.New("connectorId, namespace and artifact are all required"))
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("no file part named file in this upload"))
		return
	}
	defer file.Close()
	// One byte past is what tells a file at the limit from one over it.
	content, err := io.ReadAll(io.LimitReader(file, maxHandleUploadBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if len(content) > maxHandleUploadBytes {
		writeError(w, http.StatusBadRequest, fmt.Errorf(
			"%q is over the %d-byte limit for one file. Attach a smaller file.", header.Filename, maxHandleUploadBytes))
		return
	}
	if err := checkFilename(artifact, header.Filename); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	// Refused here, not at the run, because by then the bytes are already in somebody's bucket.
	if err := s.checkUploadTarget(owner, connectorID, argoInstanceID, namespace, s.actorID(r), ir, artifact); err != nil {
		writeDispatchErr(w, err)
		return
	}

	filename := header.Filename
	if filename == "" {
		filename = artifact
	}
	ack, err := s.uploadOneRunArtifact(owner, connectorID, argoInstanceID, namespace, s.actorID(r),
		"workflow", workflowID, artifact, filename, content)
	if err != nil {
		writeDispatchErr(w, err)
		return
	}

	expires := time.Now().Add(inputHandleTTL)
	handle, err := mintInputHandle(s.RunUploadSecret, inputHandle{
		Bucket:         ack.GetBucket(),
		Key:            ack.GetKey(),
		Filename:       filename,
		OwnerID:        owner,
		WorkflowID:     workflowID,
		ConnectorID:    connectorID,
		ArgoInstanceID: argoInstanceID,
		ExpiresAt:      expires.Unix(),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, runInputUploadResponse{Handle: handle, Filename: filename, ExpiresAt: expires})
}

// checkUploadTarget asks everything about this upload that can be answered before
// the bytes move: whether the cluster is one this caller may dispatch to, and
// whether the workflow declares the artifact the file is being attached to. Both
// are the run path's own checks, run here because this is the run path's send.
func (s *Server) checkUploadTarget(owner, connectorID, argoInstanceID, namespace, actorID string, ir []byte, artifact string) error {
	c, err := s.dispatchConnector(connectorID, owner)
	if err != nil {
		return err
	}
	if !c.Enrolled {
		return errConnectorNotEnrolled
	}
	if connectorStatus(c, time.Now()) == store.ConnectorStatusOffline {
		return errConnectorOffline
	}
	if err := s.authorizeDispatch(owner, connectorID, argoInstanceID, namespace, actorID, ""); err != nil {
		return err
	}
	runIR, err := forceWorkflowKind(ir)
	if err != nil {
		return &badRequest{err}
	}
	manifest, err := compiler.Compile(runIR)
	if err != nil {
		return &badRequest{err}
	}
	if err := checkRunArtifactNames(manifest, map[string]runFile{artifact: {}}); err != nil {
		return &badRequest{err}
	}
	return nil
}
