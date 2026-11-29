package api

import (
	"context"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
)

// listSourceItems sends a ListSourceItems command to a connector and waits for its
// reply, correlated by command_id over the ReportStatus stream. It mirrors
// listClusterResources (the cluster-import read path): mint a command_id, register
// a waiter, enqueue the command carrying the SourceRef, and block on a bounded
// select with the same timeout as ListResources. Running out of time is
// explainSilence's to account for, the same way it is for the cluster read.
//
// It performs no authorization gating itself; the REST
// handler owns that, exactly as clusterList does for
// listClusterResources.
func (s *Server) listSourceItems(ctx context.Context, connectorID string, source *connectorv1.SourceRef, cursor string) (*connectorv1.ListSourceItemsResult, error) {
	cmdID, err := newCommandID()
	if err != nil {
		return nil, err
	}
	ch, release := s.Dispatcher.AwaitSourceItems(connectorID, cmdID)
	defer release()

	if err := s.Dispatcher.Enqueue(connectorID, &connectorv1.Command{
		CommandId: cmdID,
		Payload: &connectorv1.Command_ListSourceItems{
			// The wire carries a query field; no driver implements it, so nothing sets it.
			ListSourceItems: &connectorv1.ListSourceItems{
				Source: source,
				Cursor: cursor,
			},
		},
	}); err != nil {
		return nil, err
	}

	timer := time.NewTimer(listResourcesTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		return res, nil
	case <-timer.C:
		return nil, s.explainSilence(connectorID, listResourcesTimeout, "narrow the search")
	}
}

// getSourceItem sends a GetSourceItem command to a connector and waits for its
// reply, correlated by command_id. It mirrors listSourceItems / listClusterResources
// exactly, fetching one selected item by its opaque item_id.
func (s *Server) getSourceItem(ctx context.Context, connectorID string, source *connectorv1.SourceRef, itemID string) (*connectorv1.GetSourceItemResult, error) {
	cmdID, err := newCommandID()
	if err != nil {
		return nil, err
	}
	ch, release := s.Dispatcher.AwaitSourceItem(connectorID, cmdID)
	defer release()

	if err := s.Dispatcher.Enqueue(connectorID, &connectorv1.Command{
		CommandId: cmdID,
		Payload: &connectorv1.Command_GetSourceItem{
			GetSourceItem: &connectorv1.GetSourceItem{
				Source: source,
				ItemId: itemID,
			},
		},
	}); err != nil {
		return nil, err
	}

	timer := time.NewTimer(listResourcesTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		return res, nil
	case <-timer.C:
		return nil, s.explainSilence(connectorID, listResourcesTimeout, "pick a smaller item")
	}
}
