package api

import (
	"context"
	"errors"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

const connectorReadTimeout = 20 * time.Second

// ConnectorSources answers the archive and pod-event reads over a connector's
// command stream. Embedded and remote connectors both hold one, so it serves both.
type ConnectorSources struct{ Dispatcher *Dispatcher }

func (c ConnectorSources) enqueue(connectorID string, cmd *connectorv1.Command) error {
	return c.Dispatcher.Enqueue(connectorID, cmd)
}

// PodEvents implements PodEventSource for the pod of one node.
func (c ConnectorSources) PodEvents(ctx context.Context, run store.Run, podName string) ([]PodEvent, error) {
	id, err := newCommandID()
	if err != nil {
		return nil, err
	}
	ch, release := c.Dispatcher.AwaitPodEvents(run.ConnectorID, id)
	defer release()
	if err := c.enqueue(run.ConnectorID, &connectorv1.Command{CommandId: id, Payload: &connectorv1.Command_GetPodEvents{
		GetPodEvents: &connectorv1.GetPodEvents{
			Target:  &connectorv1.ResourceTarget{Namespace: run.ArgoNamespace, ArgoInstanceId: run.ArgoInstanceID},
			PodName: podName,
		}}}); err != nil {
		return nil, err
	}
	timer := time.NewTimer(connectorReadTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.GetError() != "" {
			return nil, errors.New(res.GetError())
		}
		out := make([]PodEvent, 0, len(res.GetEvents()))
		for _, e := range res.GetEvents() {
			out = append(out, PodEvent{
				Type: e.GetType(), Reason: e.GetReason(), Message: e.GetMessage(), Count: e.GetCount(),
				FirstSeen: e.GetFirstSeen().AsTime(), LastSeen: e.GetLastSeen().AsTime(),
			})
		}
		return out, nil
	case <-timer.C:
		return nil, errors.New("The connector did not answer in time.")
	}
}

// ListArchived implements ArchiveSource.
func (c ConnectorSources) ListArchived(ctx context.Context, connectorID string, q ArchiveQuery) ([]*connectorv1.StatusUpdate, error) {
	id, err := newCommandID()
	if err != nil {
		return nil, err
	}
	ch, release := c.Dispatcher.AwaitArchive(connectorID, id)
	defer release()
	if err := c.enqueue(connectorID, &connectorv1.Command{CommandId: id, Payload: &connectorv1.Command_ListArchivedWorkflows{
		ListArchivedWorkflows: &connectorv1.ListArchivedWorkflows{
			Target:     &connectorv1.ResourceTarget{Namespace: q.Namespace},
			NamePrefix: q.NamePrefix,
			Limit:      int32(q.Limit),
		}}}); err != nil {
		return nil, err
	}
	timer := time.NewTimer(connectorReadTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.GetError() != "" {
			return nil, errors.New(res.GetError())
		}
		return res.GetWorkflows(), nil
	case <-timer.C:
		return nil, errors.New("The connector did not answer in time.")
	}
}
