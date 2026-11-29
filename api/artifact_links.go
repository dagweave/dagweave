// Renewing the download link of one run artifact. The connector signs a link for
// an hour when a run reports, and getRun takes back any whose signature has run
// out (dropExpiredArtifactURLs). The read credentials are the user's, so the
// only way to a new link is to ask the connector to sign one: a RenewArtifactLink
// command down the stream it already holds, answered on ReportStatus. The link
// goes straight to the browser and is not stored.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// renewArtifactLinkTimeout bounds the wait for a connector that may not be connected.
const renewArtifactLinkTimeout = 30 * time.Second

// errLinksNotRenewable is said plainly because the fix is the operator's: upgrade the connector.
var errLinksNotRenewable = errors.New("this run's cluster can't renew download links until its Dagweave connector is upgraded")

// artifactLinkUnavailable is the one sentence a reader gets for every other failure; the connector's own reason names values only an operator owns.
const artifactLinkUnavailable = "Dagweave couldn't renew this download link. The connector may be offline, or the artifacts feature may be off for this cluster."

// ArtifactLinkSource signs a fresh download link for one object of one run. Nil
// leaves the renew route unmounted.
type ArtifactLinkSource interface {
	RenewArtifactLink(ctx context.Context, req ArtifactRequest) (url string, expiresAt time.Time, err error)
}

type connectorArtifactLinks struct {
	dispatcher *Dispatcher
}

// NewConnectorArtifactLinks builds the source cmd wires onto Server.ArtifactLinks.
func NewConnectorArtifactLinks(d *Dispatcher) ArtifactLinkSource {
	return &connectorArtifactLinks{dispatcher: d}
}

// RenewArtifactLink sends a RenewArtifactLink command and waits for its reply,
// the way connectorArtifactSource.FetchArtifact does for a read.
func (c *connectorArtifactLinks) RenewArtifactLink(ctx context.Context, req ArtifactRequest) (string, time.Time, error) {
	if renews, known := c.dispatcher.RenewsArtifactLinks(req.ConnectorID); known && !renews {
		return "", time.Time{}, errLinksNotRenewable
	}
	cmdID, err := newCommandID()
	if err != nil {
		return "", time.Time{}, err
	}
	ch, release := c.dispatcher.AwaitRenewArtifactLink(req.ConnectorID, cmdID)
	defer release()

	if err := c.dispatcher.Enqueue(req.ConnectorID, &connectorv1.Command{
		CommandId: cmdID,
		Payload: &connectorv1.Command_RenewArtifactLink{
			RenewArtifactLink: &connectorv1.RenewArtifactLink{
				Target:   &connectorv1.ResourceTarget{Namespace: req.Namespace, ArgoInstanceId: req.ArgoInstanceID},
				S3Bucket: req.Bucket,
				S3Key:    req.Key,
			},
		},
	}); err != nil {
		return "", time.Time{}, err
	}

	timer := time.NewTimer(renewArtifactLinkTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return "", time.Time{}, ctx.Err()
	case res := <-ch:
		if !res.GetOk() {
			return "", time.Time{}, errors.New(res.GetError())
		}
		return res.GetUrl(), time.Unix(res.GetExpiresAtUnix(), 0).UTC(), nil
	case <-timer.C:
		return "", time.Time{}, errors.New("the connector did not answer in time")
	}
}

type artifactLinkResponse struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// renewArtifactLink is POST /api/runs/{id}/artifacts/link: sign a new download
// link for one object of this run. It passes the gates the artifact token does,
// in the same order, and the same check that the object is one the run produced.
func (s *Server) renewArtifactLink(w http.ResponseWriter, r *http.Request) {
	run, err := s.artifactRun(w, r)
	if err != nil {
		return
	}
	var body artifactTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// Without this a caller names any object in the user's store and we have it signed.
	if !runProducedArtifact(run, body.Bucket, body.Key) {
		writeSentinelErr(w, store.ErrNotFound)
		return
	}
	if s.Dispatcher != nil {
		if renews, known := s.Dispatcher.RenewsArtifactLinks(run.ConnectorID); known && !renews {
			writeError(w, http.StatusNotImplemented, errLinksNotRenewable)
			return
		}
	}
	url, expires, err := s.ArtifactLinks.RenewArtifactLink(r.Context(), ArtifactRequest{
		ConnectorID:    run.ConnectorID,
		Namespace:      run.ArgoNamespace,
		ArgoInstanceID: run.ArgoInstanceID,
		Bucket:         body.Bucket,
		Key:            body.Key,
	})
	if errors.Is(err, errLinksNotRenewable) {
		writeError(w, http.StatusNotImplemented, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, errors.New(artifactLinkUnavailable))
		return
	}
	// Who was handed a link that reads which object, since the read happens against the user's store.
	s.recordAudit(r, run.OwnerID, auditActionArtifactToken, store.AuditOutcomeSuccess, "run", run.ID,
		map[string]string{"bucket": body.Bucket, "key": body.Key, "kind": "download link"})
	writeJSON(w, http.StatusOK, artifactLinkResponse{URL: url, ExpiresAt: expires})
}
