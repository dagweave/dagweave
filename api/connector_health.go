package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// What the server can see of each connector, kept in the store every API replica shares:
// stream opens, how streams end, how long the current one has held, and calls per
// minute.
const (
	// Opens in the last hour above which a connector is reconnecting too often.
	reconnectsPerHourMax = 6
	// A stream shorter than this counts as a short session.
	shortSession = 2 * time.Minute
	// Consecutive short sessions that make a reconnect loop.
	restartLoopRuns = 3
	// Calls per minute, ReportStatus excluded, above which an idle connector is chatty.
	idleCallsPerMinMax = 6.0
	// The window idle calls are averaged over, and the least of it the alert will judge.
	callsWindow    = 15 * time.Minute
	callsWindowMin = 5 * time.Minute
	// The release gate: one session this long, with idle calls at or under the rate.
	GateSession      = 15 * time.Minute
	GateIdleCallsMax = 3.0
	healthKeep       = time.Hour
	alertCooldown    = 6 * time.Hour
)

// ConnectorHealth counts per connector. Streams and counters are rows in a
// store.ConnectorHealthStore shared by every API replica; this process keeps only
// the call counts it has not flushed yet. The zero value is not usable; use newConnectorHealth.
type ConnectorHealth struct {
	now    func() time.Time
	store  store.ConnectorHealthStore
	holder string

	mu      sync.Mutex
	pending map[callKey]*store.ConnectorCallCount
}

type callKey struct {
	id     string
	minute int64
}

// flushEvery is how often unflushed call counts and stream stamps reach the store.
const flushEvery = 10 * time.Second

// newConnectorHealth counts in memory, for one process on its own.
func newConnectorHealth() *ConnectorHealth {
	return newSharedConnectorHealth(&store.MemoryConnectorHealth{}, defaultInstanceID())
}

// newSharedConnectorHealth counts into st, which every replica reads; holder names this one.
func newSharedConnectorHealth(st store.ConnectorHealthStore, holder string) *ConnectorHealth {
	return &ConnectorHealth{now: time.Now, store: st, holder: holder, pending: map[callKey]*store.ConnectorCallCount{}}
}

// Run flushes every flushEvery until ctx is cancelled, then once more.
func (h *ConnectorHealth) Run(ctx context.Context) {
	t := time.NewTicker(flushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			h.flush()
			return
		case <-t.C:
			h.flush()
		}
	}
}

// flush stores the call counts gathered since the last flush and stamps this
// replica's open streams as alive. A failed flush keeps the counts for the next.
func (h *ConnectorHealth) flush() error {
	h.mu.Lock()
	calls := make([]store.ConnectorCallCount, 0, len(h.pending))
	for _, c := range h.pending {
		calls = append(calls, *c)
	}
	h.pending = map[callKey]*store.ConnectorCallCount{}
	h.mu.Unlock()

	err := h.store.FlushConnectorHealth(h.holder, calls, h.now())
	if err != nil {
		log.Printf("connector health: flush: %v", err)
		h.mu.Lock()
		for _, c := range calls {
			k := callKey{c.ConnectorID, c.Minute}
			if p := h.pending[k]; p != nil {
				p.Idle += c.Idle
				p.Status += c.Status
				if c.FirstAt.Before(p.FirstAt) {
					p.FirstAt = c.FirstAt
				}
			} else {
				c := c
				h.pending[k] = &c
			}
		}
		h.mu.Unlock()
	}
	return err
}

// call counts one RPC from a connector. ReportStatus is kept apart because it
// carries the work, and an idle connector sends none.
func (h *ConnectorHealth) call(id string, reportStatus bool) {
	if h == nil || id == "" {
		return
	}
	now := h.now()
	k := callKey{id, now.Unix() / 60}
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.pending[k]
	if c == nil {
		c = &store.ConnectorCallCount{ConnectorID: id, Minute: k.minute, FirstAt: now}
		h.pending[k] = c
	}
	if reportStatus {
		c.Status++
	} else {
		c.Idle++
	}
}

// streamOpened counts a Commands stream and returns the func that records how it ended.
func (h *ConnectorHealth) streamOpened(id string) func(ctx context.Context, err error) {
	if h == nil || id == "" {
		return func(context.Context, error) {}
	}
	sid, err := h.store.OpenConnectorStream(id, h.holder, h.now())
	h.call(id, false)
	if err != nil {
		log.Printf("connector health: open stream for %s: %v", id, err)
		return func(context.Context, error) {}
	}

	return func(ctx context.Context, err error) {
		reason := "superseded"
		switch {
		case err != nil:
			reason = connect.CodeOf(err).String()
		case ctx.Err() != nil:
			reason = "client_gone"
		}
		if err := h.store.EndConnectorStream(sid, h.now(), reason, shortSession); err != nil {
			log.Printf("connector health: end stream for %s: %v", id, err)
		}
	}
}

// ConnectorHealthSnapshot is one connector's counters as the admin endpoint serves them.
type ConnectorHealthSnapshot struct {
	ConnectorID        string         `json:"connectorId"`
	Name               string         `json:"name,omitempty"`
	StreamOpen         bool           `json:"streamOpen"`
	SessionSeconds     int64          `json:"sessionSeconds"`
	Opens1h            int            `json:"streamOpens1h"`
	OpensTotal         int            `json:"streamOpensTotal"`
	StreamEnds         map[string]int `json:"streamEndsByReason"`
	Errors1h           int            `json:"streamErrors1h"`
	ShortSessionsInRow int            `json:"shortSessionsInARow"`
	IdleCallsPerMin    float64        `json:"idleCallsPerMinute"`
	StatusCallsPerMin  float64        `json:"statusCallsPerMinute"`
	ObservedSeconds    int64          `json:"observedSeconds"`
}

// Snapshot returns every connector any replica has heard from, ordered by id.
func (h *ConnectorHealth) Snapshot() ([]ConnectorHealthSnapshot, error) {
	if h == nil {
		return nil, nil
	}
	if err := h.flush(); err != nil {
		return nil, err
	}
	now := h.now()
	recs, err := h.store.ConnectorHealthRecords(now, shortSession)
	if err != nil {
		return nil, err
	}
	out := make([]ConnectorHealthSnapshot, 0, len(recs))
	for _, r := range recs {
		window := now.Sub(r.FirstSeen)
		if window > callsWindow {
			window = callsWindow
		}
		s := ConnectorHealthSnapshot{
			ConnectorID:        r.ConnectorID,
			StreamOpen:         !r.StreamSince.IsZero(),
			Opens1h:            r.Opens1h,
			OpensTotal:         r.OpensTotal,
			StreamEnds:         r.EndedBy,
			Errors1h:           r.Errors1h,
			ShortSessionsInRow: r.ShortRuns,
			ObservedSeconds:    int64(window.Seconds()),
		}
		if s.StreamEnds == nil {
			s.StreamEnds = map[string]int{}
		}
		if s.StreamOpen {
			s.SessionSeconds = int64(now.Sub(r.StreamSince).Seconds())
		}
		if window >= time.Minute {
			from := now.Add(-window).Unix() / 60
			var idle, rep int
			for m, n := range r.Idle {
				if m >= from {
					idle += n
				}
			}
			for m, n := range r.Status {
				if m >= from {
					rep += n
				}
			}
			s.IdleCallsPerMin = float64(idle) / window.Minutes()
			s.StatusCallsPerMin = float64(rep) / window.Minutes()
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ConnectorID < out[j].ConnectorID })
	return out, nil
}

// problems names what is wrong with one connector, keyed so a repeat can be held back.
func (s ConnectorHealthSnapshot) problems() map[string]string {
	p := map[string]string{}
	if s.Opens1h > reconnectsPerHourMax {
		p["reconnects"] = fmt.Sprintf("opened %d command streams in the last hour (more than %d is a connector that cannot keep one)", s.Opens1h, reconnectsPerHourMax)
	}
	if s.ShortSessionsInRow >= restartLoopRuns {
		p["loop"] = fmt.Sprintf("its last %d streams each lasted under %s, which is a restart or reconnect loop", s.ShortSessionsInRow, shortSession)
	}
	if time.Duration(s.ObservedSeconds)*time.Second >= callsWindowMin && s.IdleCallsPerMin > idleCallsPerMinMax {
		p["calls"] = fmt.Sprintf("is making %.1f calls a minute apart from status reports (more than %.0f is not an idle connector)", s.IdleCallsPerMin, idleCallsPerMinMax)
	}
	return p
}

// GateVerdict answers the release gate for one connector: has it held one session for
// GateSession with idle calls at or under GateIdleCallsMax a minute.
func (s ConnectorHealthSnapshot) GateVerdict() (ok bool, why string) {
	switch {
	case !s.StreamOpen:
		return false, "no command stream is open"
	case time.Duration(s.SessionSeconds)*time.Second < GateSession:
		return false, fmt.Sprintf("the current session is %ds old, the gate wants %ds", s.SessionSeconds, int64(GateSession.Seconds()))
	case s.IdleCallsPerMin > GateIdleCallsMax:
		return false, fmt.Sprintf("%.1f idle calls a minute, the gate allows %.0f", s.IdleCallsPerMin, GateIdleCallsMax)
	}
	return true, "held one session and stayed idle"
}

// ConnectorHealthWatcher mails the operator when a connector's counters cross a
// threshold. Each connector and problem is claimed in the shared store before it is
// mailed, so it goes once per alertCooldown however many replicas run a watcher.
type ConnectorHealthWatcher struct {
	Health   *ConnectorHealth
	Send     func(ctx context.Context, subject, body string) error
	Name     func(id string) string
	Interval time.Duration
}

// Run checks every Interval until ctx is cancelled.
func (w *ConnectorHealthWatcher) Run(ctx context.Context) {
	iv := w.Interval
	if iv <= 0 {
		iv = time.Minute
	}
	t := time.NewTicker(iv)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.tick(ctx)
		}
	}
}

func (w *ConnectorHealthWatcher) tick(ctx context.Context) {
	snaps, err := w.Health.Snapshot()
	if err != nil {
		log.Printf("connector health alerts: read counters: %v", err)
		return
	}
	now := w.Health.now()
	for _, s := range snaps {
		s.Name = w.name(s.ConnectorID)
		var lines, claimed []string
		for k, msg := range s.problems() {
			ok, err := w.Health.store.ClaimConnectorAlert(s.ConnectorID, k, now, alertCooldown)
			if err != nil {
				log.Printf("connector health alert for %s not claimed: %v", s.ConnectorID, err)
				continue
			}
			if !ok {
				continue
			}
			claimed = append(claimed, k)
			lines = append(lines, "- "+msg)
		}
		if len(lines) == 0 {
			continue
		}
		sort.Strings(lines)
		subject := fmt.Sprintf("dagweave connector %s is unhealthy", s.label())
		if err := w.Send(ctx, subject, s.body(lines)); err != nil {
			log.Printf("connector health alert for %s not sent: %v", s.ConnectorID, err)
			for _, k := range claimed {
				if err := w.Health.store.ReleaseConnectorAlert(s.ConnectorID, k, now); err != nil {
					log.Printf("connector health alert for %s not released: %v", s.ConnectorID, err)
				}
			}
		}
	}
}

func (w *ConnectorHealthWatcher) name(id string) string {
	if w.Name == nil {
		return ""
	}
	return w.Name(id)
}

func (s ConnectorHealthSnapshot) label() string {
	if s.Name != "" {
		return fmt.Sprintf("%q (%s)", s.Name, s.ConnectorID)
	}
	return s.ConnectorID
}

func (s ConnectorHealthSnapshot) body(lines []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Connector %s:\n\n%s\n\n", s.label(), strings.Join(lines, "\n"))
	fmt.Fprintf(&b, "Stream opens in the last hour: %d. Stream errors in the last hour: %d. Current session: %ds.\n", s.Opens1h, s.Errors1h, s.SessionSeconds)
	fmt.Fprintf(&b, "Calls a minute over the last %ds: %.1f idle, %.1f status reports.\n\n", s.ObservedSeconds, s.IdleCallsPerMin, s.StatusCallsPerMin)
	b.WriteString("GET /api/admin/health/connectors has the full counters.\n")
	return b.String()
}

type connectorHealthRow struct {
	ConnectorHealthSnapshot
	Gate     bool     `json:"gatePasses"`
	GateWhy  string   `json:"gateReason"`
	Problems []string `json:"problems"`
}

func newHealthRow(snap ConnectorHealthSnapshot) connectorHealthRow {
	r := connectorHealthRow{ConnectorHealthSnapshot: snap, Problems: []string{}}
	r.Gate, r.GateWhy = snap.GateVerdict()
	for _, p := range snap.problems() {
		r.Problems = append(r.Problems, p)
	}
	sort.Strings(r.Problems)
	return r
}

// adminConnectorHealth is GET /api/admin/health/connectors: the counters for every
// connector this API process has heard from, each with the release gate's verdict.
func (s *Server) adminConnectorHealth(w http.ResponseWriter, _ *http.Request) {
	if s.ConnectorHealth == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("connector health is not counted on this deployment"))
		return
	}
	snaps, err := s.ConnectorHealth.Snapshot()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("connector health could not be read"))
		return
	}
	rows := []connectorHealthRow{}
	for _, snap := range snaps {
		snap.Name = s.connectorName(snap.ConnectorID)
		rows = append(rows, newHealthRow(snap))
	}
	writeJSON(w, http.StatusOK, map[string]any{"connectors": rows})
}

// adminConnectorTestAlert is POST /api/admin/health/connectors/test-alert: it sends the
// operator mail with a subject that says it is a test, to prove the route reaches somebody.
func (s *Server) adminConnectorTestAlert(w http.ResponseWriter, r *http.Request) {
	if s.ConnectorAlert == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("no connector alert address is set (CONNECTOR_ALERT_EMAIL or OPERATOR_EMAIL) or this box cannot send mail"))
		return
	}
	subject := "TEST: dagweave connector health alert"
	body := "This is a test of the connector health alert, sent by a superadmin from the admin API. No connector is unhealthy.\n"
	if err := s.ConnectorAlert(r.Context(), subject, body); err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("the test alert was not sent: %w", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"sent": subject})
}

func (s *Server) connectorName(id string) string {
	name := id
	if s.Connectors != nil {
		if c, err := s.Connectors.GetConnectorByID(id); err == nil && c.Name != "" {
			name = c.Name
		}
	}
	return name
}

// NewConnectorHealthWatcher wires the alert loop from the server's counters and its alert sender.
func (s *Server) NewConnectorHealthWatcher() *ConnectorHealthWatcher {
	return &ConnectorHealthWatcher{Health: s.ConnectorHealth, Send: s.ConnectorAlert, Name: s.connectorName}
}

// v1ConnectorHealth is GET /api/v1/connectors/{id}/health: one connector's counters
// and gate verdict, the row adminConnectorHealth serves, for a connector on the caller's team.
func (s *Server) v1ConnectorHealth(w http.ResponseWriter, r *http.Request) {
	if s.ConnectorHealth == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("connector health is not counted on this deployment"))
		return
	}
	id := r.PathValue("id")
	c, obj, err := store.OwnedConnector(s.Connectors, id, s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusNotFound, errors.New("connector not found"))
		return
	}
	if err := s.authorize(r, authz.ActionConnectorRead, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	snap := ConnectorHealthSnapshot{ConnectorID: id, StreamEnds: map[string]int{}}
	snaps, err := s.ConnectorHealth.Snapshot()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("connector health could not be read"))
		return
	}
	for _, got := range snaps {
		if got.ConnectorID == id {
			snap = got
		}
	}
	snap.Name = c.Name
	writeJSON(w, http.StatusOK, newHealthRow(snap))
}
