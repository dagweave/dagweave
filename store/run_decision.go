package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	RunApproved = "approved"
	RunRejected = "rejected"
	// RunRetried follows a rejection, so a later failure of the retried run reads as one.
	// Nothing writes it since a rejected run can't be retried, but existing rows hold it.
	RunRetried = "retried"
)

// RunDecision is one approval or rejection of the steps a run waited at.
type RunDecision struct {
	Kind string `json:"kind"`
	// By is the email of whoever decided, empty with auth off.
	By    string    `json:"by"`
	At    time.Time `json:"at"`
	Steps string    `json:"steps"`
	// Nodes are the ids of the suspend nodes decided, so a step of the same name that waits again is told apart.
	Nodes []string `json:"nodes,omitempty"`
	// Unconfirmed is a decision the cluster never acknowledged: it may not have arrived,
	// so it does not stand against another answer while the run still waits at those steps.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
	// Reason is why the run was rejected, when whoever did it said.
	Reason string `json:"reason,omitempty"`
}

// Covers reports whether d was made on the steps r waits at now, and not on an earlier
// wait of the same name: the same nodes, none of them started after the decision.
func (r Run) Covers(d RunDecision) bool {
	steps := awaitingSteps(r.Phase, r.Nodes)
	if len(steps) == 0 || d.Steps != r.AwaitingStep {
		return false
	}
	for _, s := range steps {
		if d.At.Before(s.startedAt) || (len(d.Nodes) > 0 && !slices.Contains(d.Nodes, s.id)) {
			return false
		}
	}
	return true
}

// AwaitingNodes are the ids of the suspend nodes the run waits at.
func (r Run) AwaitingNodes() []string {
	var out []string
	for _, s := range awaitingSteps(r.Phase, r.Nodes) {
		out = append(out, s.id)
	}
	return out
}

// Waiting is AwaitingStep, empty once the run is rejected.
func (r Run) Waiting() string {
	if r.Rejection() != nil {
		return ""
	}
	return r.AwaitingStep
}

// DecisionList is Decisions decoded, oldest first.
func (r Run) DecisionList() []RunDecision {
	var out []RunDecision
	if len(r.Decisions) > 0 {
		_ = json.Unmarshal(r.Decisions, &out)
	}
	return out
}

// Rejection is the rejection of this run, nil when there is none. It holds from the moment
// it is recorded, while the run is still live, and after the run fails on its cluster; a
// rejected run is not counted or filtered as a failure. A step that started waiting after
// the rejection (a retry) outdates it.
func (r Run) Rejection() *RunDecision {
	live := strings.EqualFold(r.Phase, "RUNNING") || strings.EqualFold(r.Phase, "PENDING")
	if !live && !isTerminalFailure(r.Phase) {
		return nil
	}
	ds := r.DecisionList()
	if len(ds) == 0 || ds[len(ds)-1].Kind != RunRejected {
		return nil
	}
	d := &ds[len(ds)-1]
	if d.Unconfirmed && r.Covers(*d) {
		return nil
	}
	for _, s := range awaitingSteps(r.Phase, r.Nodes) {
		if d.At.Before(s.startedAt) {
			return nil
		}
	}
	return d
}

// failedByRejection reports whether the failure r holds was a rejection, which nobody was
// alerted to. A retry of it, in rows from when that was allowed, was recorded before or after
// the cluster reported the run going again, so one recorded since the failure is looked past.
func (r Run) failedByRejection() bool {
	ds := r.DecisionList()
	if n := len(ds); n > 0 && ds[n-1].Kind == RunRetried && (r.FinishedAt == nil || ds[n-1].At.After(*r.FinishedAt)) {
		ds = ds[:n-1]
	}
	return isTerminalFailure(r.Phase) && len(ds) > 0 && ds[len(ds)-1].Kind == RunRejected
}

// RunDecisionStore keeps who approved or rejected a run on the run itself, so reading it
// needs no audit trail. Its own interface, like RunStopStore.
type RunDecisionStore interface {
	// AddRunDecision appends one. ErrNotFound for a run the owner does not have.
	AddRunDecision(id, ownerID string, d RunDecision) error
	// ClaimRunDecision asks decide about the run as it is now and appends what it returns,
	// unless that names no steps, with nothing able to decide in between. decide's error is returned.
	ClaimRunDecision(id, ownerID string, decide func(Run) (RunDecision, error)) (RunDecision, error)
	// DropRunDecision takes back a claimed decision whose command was never taken.
	DropRunDecision(id, ownerID string, d RunDecision) error
	// UnconfirmRunDecision marks a claimed decision whose command was never acknowledged.
	UnconfirmRunDecision(id, ownerID string, d RunDecision) error
}

func unconfirmed(ds []RunDecision, d RunDecision) []RunDecision {
	for i := len(ds) - 1; i >= 0; i-- {
		if ds[i].Kind == d.Kind && ds[i].At.Equal(d.At) {
			ds[i].Unconfirmed = true
			break
		}
	}
	return ds
}

func without(ds []RunDecision, d RunDecision) []RunDecision {
	for i := len(ds) - 1; i >= 0; i-- {
		if ds[i].Kind == d.Kind && ds[i].At.Equal(d.At) {
			return slices.Delete(ds, i, i+1)
		}
	}
	return ds
}

func (m *Memory) AddRunDecision(id, ownerID string, d RunDecision) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok || r.OwnerID != ownerID {
		return ErrNotFound
	}
	b, err := json.Marshal(append(r.DecisionList(), d))
	if err != nil {
		return err
	}
	r.Decisions = b
	m.runs[id] = r
	return nil
}

func (m *Memory) ClaimRunDecision(id, ownerID string, decide func(Run) (RunDecision, error)) (RunDecision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok || r.OwnerID != ownerID {
		return RunDecision{}, ErrNotFound
	}
	d, err := decide(r)
	if err != nil || d.Steps == "" {
		return d, err
	}
	b, err := json.Marshal(append(r.DecisionList(), d))
	if err != nil {
		return d, err
	}
	r.Decisions = b
	m.runs[id] = r
	return d, nil
}

func (m *Memory) DropRunDecision(id, ownerID string, d RunDecision) error {
	return m.changeDecisions(id, ownerID, func(ds []RunDecision) []RunDecision { return without(ds, d) })
}

func (m *Memory) UnconfirmRunDecision(id, ownerID string, d RunDecision) error {
	return m.changeDecisions(id, ownerID, func(ds []RunDecision) []RunDecision { return unconfirmed(ds, d) })
}

func (m *Memory) changeDecisions(id, ownerID string, change func([]RunDecision) []RunDecision) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok || r.OwnerID != ownerID {
		return ErrNotFound
	}
	b, err := json.Marshal(change(r.DecisionList()))
	if err != nil {
		return err
	}
	r.Decisions = b
	m.runs[id] = r
	return nil
}

// sqlNotRejected is Run.Rejection() == nil.
const sqlNotRejected = `(coalesce(decisions->-1->>'kind', '') <> 'rejected'
	OR upper(phase) NOT IN ('PENDING', 'RUNNING', 'FAILED', 'ERROR')
	OR (upper(phase) IN ('PENDING', 'RUNNING') AND EXISTS (
		SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(nodes) = 'array' THEN nodes ELSE '[]'::jsonb END) n
		 WHERE n->>'type' = 'Suspend' AND upper(n->>'phase') = 'RUNNING' AND coalesce(n->>'suspendDuration', '') = ''
		   AND (n->>'startedAt')::timestamptz > (decisions->-1->>'at')::timestamptz))
	OR (upper(phase) IN ('PENDING', 'RUNNING') AND coalesce(decisions->-1->>'unconfirmed', '') = 'true'
		AND awaiting_step = decisions->-1->>'steps'))`

// lockedDecisions runs change on the run's row, held against every other decision. A nil list changes nothing.
func (p *Postgres) lockedDecisions(id, ownerID string, change func(Run) ([]RunDecision, error)) error {
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r := Run{ID: id, OwnerID: ownerID}
	err = tx.QueryRow(ctx, `SELECT phase, awaiting_step, nodes, decisions FROM runs WHERE id = $1 AND owner_id = $2 FOR UPDATE`,
		id, ownerID).Scan(&r.Phase, &r.AwaitingStep, &r.Nodes, &r.Decisions)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	ds, err := change(r)
	if err != nil || ds == nil {
		return err
	}
	b, err := json.Marshal(ds)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE runs SET decisions = $2::jsonb WHERE id = $1`, id, b); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) ClaimRunDecision(id, ownerID string, decide func(Run) (RunDecision, error)) (RunDecision, error) {
	var d RunDecision
	err := p.lockedDecisions(id, ownerID, func(r Run) (_ []RunDecision, err error) {
		d, err = decide(r)
		if err != nil || d.Steps == "" {
			return nil, err
		}
		return append(r.DecisionList(), d), nil
	})
	return d, err
}

func (p *Postgres) DropRunDecision(id, ownerID string, d RunDecision) error {
	return p.lockedDecisions(id, ownerID, func(r Run) ([]RunDecision, error) {
		return append([]RunDecision{}, without(r.DecisionList(), d)...), nil
	})
}

func (p *Postgres) UnconfirmRunDecision(id, ownerID string, d RunDecision) error {
	return p.lockedDecisions(id, ownerID, func(r Run) ([]RunDecision, error) {
		return unconfirmed(r.DecisionList(), d), nil
	})
}

func (p *Postgres) AddRunDecision(id, ownerID string, d RunDecision) error {
	b, err := json.Marshal([]RunDecision{d})
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE runs SET decisions = coalesce(decisions, '[]'::jsonb) || $3::jsonb WHERE id = $1 AND owner_id = $2`,
		id, ownerID, b)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
