package api

import (
	"context"
	"errors"
	"math"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"

	"github.com/dagweave/dagweave/store"
)

// PodLogReader reads one pod's container logs from the cluster that runs it.
type PodLogReader interface {
	PodLogs(ctx context.Context, run store.Run, podName string, containers []string, opts LogFetchOptions) (*connectorv1.PodLogsResult, error)
}

// podLogSource answers a step's log by asking the cluster's connector to read the
// pod, which is what argo-server does too. It is what a install with no Loki uses, so
// a default install shows run logs with nothing more to set up. Anything it cannot
// answer (the connector does not read pod logs, the pod is gone, Loki paging) falls to
// the next source, which is the stored artifact reference.
type podLogSource struct {
	pods       PodLogReader
	connectors interface {
		GetConnectorByID(id string) (store.Connector, error)
	}
	next LogSource
}

func (p podLogSource) Fetch(ctx context.Context, run store.Run, nodeID string, opts LogFetchOptions) (LogResult, error) {
	if run.ConnectorID == "" || run.Archived || opts.Before != 0 || p.connectors == nil {
		return p.next.Fetch(ctx, run, nodeID, opts)
	}
	c, err := p.connectors.GetConnectorByID(run.ConnectorID)
	if err != nil || !connectorServes(c, featurePodLogs) {
		return p.next.Fetch(ctx, run, nodeID, opts)
	}
	containers := []string{"main"}
	if opts.AllContainers {
		containers = []string{"init", "main", "wait"}
	}
	res, err := p.pods.PodLogs(ctx, run, nodePodName(run, nodeID), containers, opts)
	if err != nil {
		if ctx.Err() != nil {
			return LogResult{}, ctx.Err()
		}
		return p.next.Fetch(ctx, run, nodeID, opts)
	}
	if res.GetNotFound() || res.GetError() != "" {
		return p.next.Fetch(ctx, run, nodeID, opts)
	}
	out := LogResult{Kind: LogResultContent, NodeID: nodeID, Content: string(res.GetContent())}
	if len(res.GetContent()) == 0 {
		// The pod exists and has printed nothing yet.
		out.Kind = LogResultCollecting
		out.Message = "This step has not printed anything yet."
	} else if res.GetTruncated() {
		out.Message = "This is the end of a long log. Download the log for the rest."
	}
	return out, nil
}

// PodLogs implements PodLogReader.
func (c ConnectorSources) PodLogs(ctx context.Context, run store.Run, podName string, containers []string, opts LogFetchOptions) (*connectorv1.PodLogsResult, error) {
	id, err := newCommandID()
	if err != nil {
		return nil, err
	}
	ch, release := c.Dispatcher.AwaitPodLogs(run.ConnectorID, id)
	defer release()
	get := &connectorv1.GetPodLogs{
		Target:     &connectorv1.ResourceTarget{Namespace: run.ArgoNamespace, ArgoInstanceId: run.ArgoInstanceID},
		PodName:    podName,
		Containers: containers,
	}
	if opts.Tail < math.MaxInt32 {
		get.TailLines = int64(opts.Tail)
	} else {
		// A download: the whole log up to the connector's own cap.
		get.MaxBytes = podLogDownloadBytes
	}
	if err := c.enqueue(run.ConnectorID, &connectorv1.Command{CommandId: id, Payload: &connectorv1.Command_GetPodLogs{GetPodLogs: get}}); err != nil {
		return nil, err
	}
	timer := time.NewTimer(connectorReadTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		return res, nil
	case <-timer.C:
		return nil, errors.New("The connector did not answer in time.")
	}
}

// podLogDownloadBytes is what a download asks for; the connector clamps it to its own cap.
const podLogDownloadBytes = 8 << 20
