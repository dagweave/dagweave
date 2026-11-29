// Putting an attached file into the user's own object store, for the files
// that cannot ride the manifest. The connector owns the destination completely:
// the command carries the bytes and a filename and no location of any kind, the
// store comes from the operator's own artifactRepoRef Secret, and the key comes
// back on the ack. dagweave then sets that key on the workflow's artifact
// argument.
package api

import (
	"errors"
	"fmt"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// artifactUploadAckTimeout bounds the wait for the connector to write one file.
// The same 30 seconds the identity gets, for the same reason: dispatching anyway
// would submit a Workflow whose artifact argument has no location, which Argo
// refuses at admission with a message about the workflow and not the file.
const artifactUploadAckTimeout = 30 * time.Second

// errArtifactUpload is what a caller sees when the file could not be put in the
// cluster's own store. A connector with the artifactUploads feature off answers
// through here, naming the toggle an operator has to turn on.
var errArtifactUpload = errors.New("Couldn't send this run's file to the cluster")

// uploadRunArtifacts sends one UploadRunArtifact per attached file and returns
// the key each one landed under, to be set on the workflow's artifact argument.
//
// Every send blocks on its ack, and a file that did not land stops the dispatch:
// a Workflow submitted with an artifact argument that has no location is refused
// at admission ("inputs.artifacts.x missing location information"), which is a
// run that hangs instead of failing where somebody can read it.
//
// The filename is the last segment of the key and nothing else: the uuid before
// it is derived from the namespace and this command's id, so naming the file
// changes nothing about which object a redelivery overwrites. A file attached
// without a name is named after the argument it feeds. Anything
// hostile is refused by checkFilename before a run row exists, and by the
// connector again on the far side.
func (s *Server) uploadRunArtifacts(owner, connectorID, argoInstanceID, namespace, actorID, runID string, files map[string]runFile) (map[string]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	keys := make(map[string]string, len(files))
	for _, name := range sortedKeys(files) {
		// A file that went up on a route of its own is already there, and the row kept where.
		if key := files[name].Key; key != "" {
			keys[name] = key
			continue
		}
		filename := files[name].Filename
		if filename == "" {
			filename = name
		}
		ack, err := s.uploadOneRunArtifact(owner, connectorID, argoInstanceID, namespace, actorID,
			"run", runID, name, filename, files[name].Content)
		if err != nil {
			return nil, err
		}
		keys[name] = ack.GetKey()
	}
	return keys, nil
}

// uploadOneRunArtifact sends one file and waits for the connector to say where it
// landed. resource and resourceID are what the audit row files it under: a run
// for the files that arrive with one, the workflow for a file uploaded ahead of
// the run on its own route, which has no run to name yet.
func (s *Server) uploadOneRunArtifact(
	owner, connectorID, argoInstanceID, namespace, actorID, resource, resourceID, artifact, filename string, content []byte,
) (*connectorv1.UploadRunArtifactResult, error) {
	commandID, err := newCommandID()
	if err != nil {
		return nil, err
	}
	cmd := &connectorv1.Command{
		CommandId: commandID,
		Payload: &connectorv1.Command_UploadRunArtifact{
			UploadRunArtifact: &connectorv1.UploadRunArtifact{
				Target:   &connectorv1.ResourceTarget{Namespace: namespace, ArgoInstanceId: argoInstanceID},
				Filename: filename,
				Content:  content,
			},
		},
	}
	ack, err := s.awaitArtifactUploadAck(connectorID, commandID, cmd)
	if err != nil {
		return nil, err
	}
	if ack == nil {
		reason, why := s.explainLostAck(connectorID, artifactUploadAckTimeout)
		s.auditArtifactUpload(owner, actorID, resource, resourceID, artifact, nil, reason)
		return nil, fmt.Errorf("%w: %s", errArtifactUpload, why)
	}
	// A key is the whole answer, so an ok carrying none is a refusal that forgot to say so.
	if !ack.GetOk() || ack.GetKey() == "" {
		refusal := ack.GetError()
		if refusal == "" {
			refusal = "it took the file and answered with no key"
		}
		s.auditArtifactUpload(owner, actorID, resource, resourceID, artifact, ack, "refused")
		return nil, &clusterRefused{fmt.Errorf("%w: %s", errArtifactUpload, refusal)}
	}
	s.auditArtifactUpload(owner, actorID, resource, resourceID, artifact, ack, "")
	return ack, nil
}

// awaitArtifactUploadAck enqueues one upload and waits for the connector's
// answer, mirroring awaitRunIdentityAck. A connector with no live stream cannot
// answer, and a command sitting in the buffer would leave the run submitted
// against an object that is not there, so that is a refusal.
func (s *Server) awaitArtifactUploadAck(connectorID, commandID string, cmd *connectorv1.Command) (*connectorv1.UploadRunArtifactResult, error) {
	if !s.Dispatcher.CanReachConnector(connectorID) {
		return nil, fmt.Errorf("%w: the cluster isn't connected", errArtifactUpload)
	}
	ch, release := s.Dispatcher.AwaitArtifactUpload(connectorID, commandID)
	defer release()
	if err := s.Dispatcher.Enqueue(connectorID, cmd); err != nil {
		return nil, err
	}
	timer := time.NewTimer(artifactUploadAckTimeout)
	defer timer.Stop()
	select {
	case ack := <-ch:
		return ack, nil
	case <-timer.C:
		return nil, nil
	}
}

// auditArtifactUpload records where the bytes went. Nothing reaps an uploaded
// object: it sits in the user's bucket for as long as their lifecycle policy
// says, so where a run put one has to be answerable after the run is gone. The
// bucket is on the ack and nowhere else; the manifest carries only the key.
func (s *Server) auditArtifactUpload(owner, actorID, resource, resourceID, artifact string, ack *connectorv1.UploadRunArtifactResult, reason string) {
	details := map[string]any{resource + "Id": resourceID, "artifact": artifact}
	outcome := store.AuditOutcomeSuccess
	if reason != "" {
		outcome = store.AuditOutcomeDenied
		details["reason"] = reason
	}
	if ack != nil {
		details["bucket"] = ack.GetBucket()
		details["key"] = ack.GetKey()
		if e := ack.GetError(); e != "" {
			details["error"] = e
		}
	}
	s.auditEvent(nil, owner, actorID, "", auditActionRunArtifactUpload, outcome, resource, resourceID, details)
}
