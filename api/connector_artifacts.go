// Reading one run artifact back out of the user's object store. The store
// credentials live in the cluster and the presigned URL a run recorded has
// usually expired, so dagweave cannot fetch the object itself and must not try:
// the endpoint is a user-supplied Secret and dialling it from here is request
// forgery with the server's own network position.
//
// Transport: a read command down the Commands stream the connector already holds,
// answered on ReportStatus and correlated by command_id. No new inbound path.
package api

import (
	"context"
	"errors"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
)

// fetchArtifactTimeout bounds the wait for a connector that may not be connected.
const fetchArtifactTimeout = 30 * time.Second

// connectorArtifactSource reads artifact bytes back over the dispatcher. It is
// the production ArtifactSource; without one the redeem route stays unmounted.
type connectorArtifactSource struct {
	dispatcher *Dispatcher
}

// NewConnectorArtifactSource builds the source cmd wires onto Server.ArtifactBytes.
func NewConnectorArtifactSource(d *Dispatcher) ArtifactSource {
	return &connectorArtifactSource{dispatcher: d}
}

// FetchArtifact sends a FetchArtifact command and waits for its reply. It mirrors
// getConnectorLogs: mint a command id, register a waiter, enqueue, block on a
// bounded select. It gates nothing; the handler and the mint own that.
func (c *connectorArtifactSource) FetchArtifact(ctx context.Context, req ArtifactRequest) ([]byte, error) {
	// A stream we can see refusing this would otherwise leave the caller on the timeout with nothing to read.
	if serves, known := c.dispatcher.ServesArtifactBytes(req.ConnectorID); known && !serves {
		return nil, errors.New("this connector does not serve artifact bytes")
	}
	cmdID, err := newCommandID()
	if err != nil {
		return nil, err
	}
	ch, release := c.dispatcher.AwaitFetchArtifact(req.ConnectorID, cmdID)
	defer release()

	if err := c.dispatcher.Enqueue(req.ConnectorID, &connectorv1.Command{
		CommandId: cmdID,
		Payload: &connectorv1.Command_FetchArtifact{
			FetchArtifact: &connectorv1.FetchArtifact{
				Target: &connectorv1.ResourceTarget{
					Namespace:      req.Namespace,
					ArgoInstanceId: req.ArgoInstanceID,
				},
				S3Bucket: req.Bucket,
				S3Key:    req.Key,
				MaxBytes: artifactRenderCap,
			},
		},
	}); err != nil {
		return nil, err
	}

	timer := time.NewTimer(fetchArtifactTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if !res.GetOk() {
			// The connector flattened its store's own error before sending, so this is safe to keep.
			return nil, errors.New(res.GetError())
		}
		return res.GetContent(), nil
	case <-timer.C:
		return nil, errors.New("the connector did not answer in time")
	}
}
