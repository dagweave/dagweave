package store

import (
	"sync"
	"time"
)

const (
	// ConnectorHealthKeep is how long streams and per-minute call counts are kept.
	ConnectorHealthKeep = time.Hour
	// ConnectorStreamLive is how stale a replica's stamp on an open stream may be before the stream is not counted as open.
	ConnectorStreamLive = 30 * time.Second
)

// ConnectorCallCount is the calls one connector made in one minute that a replica has not stored yet.
type ConnectorCallCount struct {
	ConnectorID string
	Minute      int64 // unix minute
	Idle        int   // calls other than ReportStatus
	Status      int   // ReportStatus calls
	FirstAt     time.Time
}

// ConnectorHealthRecord is everything stored about one connector, from every replica.
type ConnectorHealthRecord struct {
	ConnectorID string
	FirstSeen   time.Time
	OpensTotal  int
	EndedBy     map[string]int
	ShortRuns   int
	Opens1h     int
	Errors1h    int
	// StreamSince is when the newest stream a live replica holds opened; zero when none is open.
	StreamSince time.Time
	Idle        map[int64]int
	Status      map[int64]int
}

// ConnectorHealthStore keeps connector health where every API replica reads and writes the same rows.
type ConnectorHealthStore interface {
	// OpenConnectorStream records a new stream held by holder. A connector has one stream, so any the store still shows open for it are ended as "superseded".
	OpenConnectorStream(connectorID, holder string, now time.Time) (streamID int64, err error)
	// EndConnectorStream ends a stream unless it already ended. A reason of "superseded" leaves the short-session run alone; any other extends it when the stream lasted under short and resets it otherwise.
	EndConnectorStream(streamID int64, now time.Time, reason string, short time.Duration) error
	// FlushConnectorHealth adds call deltas, stamps holder's open streams as alive and drops what is older than ConnectorHealthKeep.
	FlushConnectorHealth(holder string, calls []ConnectorCallCount, now time.Time) error
	// ConnectorHealthRecords reads every connector. An end counts as an error unless it was superseded, or was a client_gone after at least short.
	ConnectorHealthRecords(now time.Time, short time.Duration) ([]ConnectorHealthRecord, error)
	// ClaimConnectorAlert reports whether the caller may mail this alert: true for the one caller that finds it unsent or last sent at least cooldown ago.
	ClaimConnectorAlert(connectorID, problem string, now time.Time, cooldown time.Duration) (bool, error)
	// ReleaseConnectorAlert undoes a claim made at claimedAt when the mail was not sent, so the next sweep tries again.
	ReleaseConnectorAlert(connectorID, problem string, claimedAt time.Time) error
}

var _ ConnectorHealthStore = (*MemoryConnectorHealth)(nil)

type memStream struct {
	id                             int64
	connectorID, holder, endReason string
	opened, renewed, ended         time.Time // ended is zero while open
}

type memHealth struct {
	firstSeen  time.Time
	opensTotal int
	endedBy    map[string]int
	shortRuns  int
}

// MemoryConnectorHealth is the in-memory twin of the Postgres tables. Memory embeds it.
type MemoryConnectorHealth struct {
	mu      sync.Mutex
	nextID  int64
	health  map[string]*memHealth
	streams []*memStream
	calls   map[string]map[int64]*ConnectorCallCount
	alerts  map[[2]string]time.Time
}

func (m *MemoryConnectorHealth) row(id string, now time.Time) *memHealth {
	if m.health == nil {
		m.health = map[string]*memHealth{}
	}
	h := m.health[id]
	if h == nil {
		h = &memHealth{firstSeen: now, endedBy: map[string]int{}}
		m.health[id] = h
	}
	return h
}

func (m *MemoryConnectorHealth) OpenConnectorStream(connectorID, holder string, now time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := m.row(connectorID, now)
	for _, s := range m.streams {
		if s.connectorID == connectorID && s.ended.IsZero() {
			s.ended, s.endReason = now, "superseded"
			h.endedBy["superseded"]++
		}
	}
	h.opensTotal++
	m.nextID++
	m.streams = append(m.streams, &memStream{id: m.nextID, connectorID: connectorID, holder: holder, opened: now, renewed: now})
	return m.nextID, nil
}

func (m *MemoryConnectorHealth) EndConnectorStream(streamID int64, now time.Time, reason string, short time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.streams {
		if s.id != streamID || !s.ended.IsZero() {
			continue
		}
		s.ended, s.endReason = now, reason
		h := m.row(s.connectorID, now)
		h.endedBy[reason]++
		switch {
		case reason == "superseded":
		case now.Sub(s.opened) < short:
			h.shortRuns++
		default:
			h.shortRuns = 0
		}
	}
	return nil
}

func (m *MemoryConnectorHealth) FlushConnectorHealth(holder string, calls []ConnectorCallCount, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.calls == nil {
		m.calls = map[string]map[int64]*ConnectorCallCount{}
	}
	for _, c := range calls {
		h := m.row(c.ConnectorID, c.FirstAt)
		if c.FirstAt.Before(h.firstSeen) {
			h.firstSeen = c.FirstAt
		}
		byMin := m.calls[c.ConnectorID]
		if byMin == nil {
			byMin = map[int64]*ConnectorCallCount{}
			m.calls[c.ConnectorID] = byMin
		}
		if have := byMin[c.Minute]; have != nil {
			have.Idle += c.Idle
			have.Status += c.Status
		} else {
			cp := c
			byMin[c.Minute] = &cp
		}
	}
	cut := now.Add(-ConnectorHealthKeep)
	for _, byMin := range m.calls {
		for min := range byMin {
			if min < cut.Unix()/60 {
				delete(byMin, min)
			}
		}
	}
	kept := m.streams[:0]
	for _, s := range m.streams {
		if s.ended.IsZero() && s.holder == holder {
			s.renewed = now
		}
		if (s.ended.IsZero() && s.renewed.Before(cut)) || (!s.ended.IsZero() && s.ended.Before(cut)) {
			continue
		}
		kept = append(kept, s)
	}
	m.streams = kept
	return nil
}

func (m *MemoryConnectorHealth) ConnectorHealthRecords(now time.Time, short time.Duration) ([]ConnectorHealthRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cut := now.Add(-ConnectorHealthKeep)
	out := make([]ConnectorHealthRecord, 0, len(m.health))
	for id, h := range m.health {
		r := ConnectorHealthRecord{
			ConnectorID: id, FirstSeen: h.firstSeen, OpensTotal: h.opensTotal, ShortRuns: h.shortRuns,
			EndedBy: map[string]int{}, Idle: map[int64]int{}, Status: map[int64]int{},
		}
		for k, v := range h.endedBy {
			r.EndedBy[k] = v
		}
		for _, s := range m.streams {
			if s.connectorID != id {
				continue
			}
			if !s.opened.Before(cut) {
				r.Opens1h++
			}
			if s.ended.IsZero() {
				if now.Sub(s.renewed) <= ConnectorStreamLive && s.opened.After(r.StreamSince) {
					r.StreamSince = s.opened
				}
			} else if !s.ended.Before(cut) && s.endReason != "superseded" &&
				(s.endReason != "client_gone" || s.ended.Sub(s.opened) < short) {
				r.Errors1h++
			}
		}
		for min, c := range m.calls[id] {
			r.Idle[min], r.Status[min] = c.Idle, c.Status
		}
		out = append(out, r)
	}
	return out, nil
}

func (m *MemoryConnectorHealth) ClaimConnectorAlert(connectorID, problem string, now time.Time, cooldown time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.alerts == nil {
		m.alerts = map[[2]string]time.Time{}
	}
	k := [2]string{connectorID, problem}
	if last, ok := m.alerts[k]; ok && now.Sub(last) < cooldown {
		return false, nil
	}
	m.alerts[k] = now
	return true, nil
}

func (m *MemoryConnectorHealth) ReleaseConnectorAlert(connectorID, problem string, claimedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := [2]string{connectorID, problem}
	if m.alerts[k].Equal(claimedAt) {
		delete(m.alerts, k)
	}
	return nil
}
