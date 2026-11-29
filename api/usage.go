package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/dagweave/dagweave/store"
)

// errNoHostedLogs is the 404 a team gets when this deployment keeps no logs for
// it. Deliberately not a 200 carrying zero: see logUsage.
var errNoHostedLogs = errors.New("no hosted log usage is recorded for this team")

// logUsageView is what the ingest ledger knows about the team's logs: what it
// sent recently and how fast.
//
// Every figure is an estimate and the UI says "about". It is counted as sent,
// before Loki compresses it. How long logs are kept is set by the Loki this
// install reads, not by dagweave, so nothing here says.
type logUsageView struct {
	// SentBytes is about how much the team sent over the last 30 days.
	SentBytes uint64 `json:"sentBytes"`
	// Since is about when the oldest of those bytes was sent. Empty when nothing
	// has been sent.
	Since string `json:"since,omitempty"`
	// BytesPerDay is what the team sent a day over the last 30 days, 0 when there
	// is too little to go on.
	BytesPerDay uint64 `json:"bytesPerDay"`
}

// logUsage reports what the team has sent to the log ledger. It reads the ledger the Loki sampler
// writes, so asking never touches Loki.
//
// A team gets an answer only when its logs can be here. There is no per-team
// record of whether a team's logs come to the server or stay in their own cluster:
// the connector's Vector config settles that, in a chart that never reports back.
// So the answer needs this server's Loki to have metered this team at some point, or
// this deployment to be set up to ingest logs. No
// ledger at all, no answer, because a zero would be a claim about a pipeline we
// cannot see.
func (s *Server) logUsage(w http.ResponseWriter, r *http.Request) {
	ledger, ok := s.Store.(store.LogUsageStore)
	if !ok {
		writeError(w, http.StatusNotFound, errNoHostedLogs)
		return
	}
	owner := s.ownerID(r)
	metered, err := ledger.EverMeteredLogs(owner)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("usage: the log ledger", err))
		return
	}
	if !metered {
		canSend := s.LogIngest != nil
		if !canSend {
			writeError(w, http.StatusNotFound, errNoHostedLogs)
			return
		}
	}
	st, err := sentLogs(ledger, owner, time.Now())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("usage: the team's sent logs", err))
		return
	}
	view := logUsageView{SentBytes: st.SentBytes, BytesPerDay: uint64(st.BytesPerDay)}
	if !st.Since.IsZero() {
		view.Since = st.Since.UTC().Format(time.RFC3339)
	}
	s.recordAudit(r, owner, auditActionUsageView, store.AuditOutcomeSuccess, "log_usage", "", nil)
	writeJSON(w, http.StatusOK, view)
}
