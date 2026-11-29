// Connector pod logs in the UI. dagweave sells dispatching runs without cluster
// access, and then, when a dispatch does not arrive, the only way to find out why
// is kubectl into the connector's namespace. This closes that hole: an authorised
// user reads the connector's own recent log lines in the app instead.
//
// Transport: the connector is always the client and the cluster accepts nothing
// inbound, so this is a read command down the Commands stream the connector
// already holds, answered on ReportStatus and correlated by command_id, exactly
// like the cluster-import and source reads. No new inbound path.
package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// connectorLogsTimeout bounds the wait for a connector that may not be connected.
const connectorLogsTimeout = 15 * time.Second

// defaultConnectorLogLines is the tail served when the caller names no count.
const defaultConnectorLogLines = 200

// maxConnectorLogLines caps what one request may pull; the connector caps it again.
const maxConnectorLogLines = 2000

// connectorLogsResponse is the served tail: the lines oldest-first, whether older
// lines were dropped, and which pod produced them. Two connector replicas run and
// only the leader holds the channel, so podName names the replica that would have
// run the dispatch the caller is asking about.
type connectorLogsResponse struct {
	Lines     []string `json:"lines"`
	Truncated bool     `json:"truncated"`
	PodName   string   `json:"podName"`
}

// getConnectorLogs sends a GetConnectorLogs command to a connector and waits for
// its reply, correlated by command_id. It mirrors getSourceItem: mint a command
// id, register a waiter, enqueue, block on a bounded select. A connector with no
// live command stream surfaces as the timeout, which is itself an answer to "why
// did my dispatch not arrive". It gates nothing; the handler owns that.
func (s *Server) getConnectorLogs(ctx context.Context, connectorID string, tailLines int) (*connectorv1.GetConnectorLogsResult, error) {
	cmdID, err := newCommandID()
	if err != nil {
		return nil, err
	}
	ch, release := s.Dispatcher.AwaitConnectorLogs(connectorID, cmdID)
	defer release()

	if err := s.Dispatcher.Enqueue(connectorID, &connectorv1.Command{
		CommandId: cmdID,
		Payload: &connectorv1.Command_GetConnectorLogs{
			GetConnectorLogs: &connectorv1.GetConnectorLogs{TailLines: uint32(tailLines)},
		},
	}); err != nil {
		return nil, err
	}

	timer := time.NewTimer(connectorLogsTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		return res, nil
	case <-timer.C:
		return nil, s.explainSilence(connectorID, connectorLogsTimeout, "ask for fewer lines with ?tail=")
	}
}

// connectorLogTailParam reads ?tail=, clamping it into range. Junk falls back to
// the default and does not 400: the caller wants logs, not an argument.
func connectorLogTailParam(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("tail"))
	if err != nil || n <= 0 {
		return defaultConnectorLogLines
	}
	if n > maxConnectorLogLines {
		return maxConnectorLogLines
	}
	return n
}

// connectorLogsHandler serves GET /api/connectors/{id}/logs: a tail of the
// connector's own recent log lines, read over its existing outbound channel.
//
// The gate is connector:logs, then ownership: an unknown or someone else's
// connector is a uniform 404 that does not leak whether it exists. connector:logs
// is admin-or-owner and not the connector:read every viewer holds, because these
// lines carry target namespaces, Argo instance ids and raw cluster errors.
//
// Read or refused, the attempt is audited: a trail holding only the reads that
// succeeded cannot answer who has been trying. The lines are never recorded, and
// dagweave stores none of them; they are relayed to the one caller and dropped.
func (s *Server) connectorLogsHandler(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// Owner-scoped, so an unknown or someone else's connector is the same uniform 404,
	// and the read is what mints the object the gate below will accept.
	_, obj, err := store.OwnedConnector(s.Connectors, id, s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusNotFound, errors.New("connector not found"))
		return
	}
	if err := s.authorize(r, authz.ActionConnectorLogs, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}

	res, err := s.getConnectorLogs(r.Context(), id, connectorLogTailParam(r))
	outcome := store.AuditOutcomeSuccess
	if err != nil || res.GetError() != "" {
		outcome = store.AuditOutcomeFailure
	}
	s.recordAudit(r, s.ownerID(r), auditActionConnectorLogs, outcome, "connector", id,
		map[string]string{"podName": res.GetPodName()})
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if res.GetError() != "" {
		writeError(w, http.StatusBadGateway, errors.New(res.GetError()))
		return
	}
	lines := res.GetLines()
	if lines == nil {
		lines = []string{}
	}
	writeJSON(w, http.StatusOK, connectorLogsResponse{
		Lines:     lines,
		Truncated: res.GetTruncated(),
		PodName:   res.GetPodName(),
	})
}
