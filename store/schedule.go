// The record of what dagweave applied to an operator's cluster as a standing
// schedule. A CronWorkflow states its own cadence, so with a record of the installs
// the cost of the next one is answerable before it is applied. The record also lets
// a team see what schedules it has and remove one.
package store

import (
	"sort"
	"strings"
	"time"
)

// InstalledSchedule is one CronWorkflow dagweave applied to a cluster target.
//
// Schedules is the cron expressions as applied, and RunsPerMonth is what they
// project to over a fixed 30-day window. Both are kept because they answer
// different questions: the expressions are what the user wrote and what would
// be re-applied, while the projection is the number the install-time gate sums and
// is settled once, at install, against the parser of the day.
type InstalledSchedule struct {
	OwnerID        string
	ArgoInstanceID string
	Namespace      string
	// Name is the CronWorkflow object's metadata.name on the cluster.
	Name string
	// ConnectorID is the connector the apply went through. Not part of the key:
	// the object lives on an Argo instance, and which connector carried it there can
	// change without a second CronWorkflow existing.
	ConnectorID string
	// WorkflowID is the dagweave workflow this was compiled from, so a schedule
	// can be traced back to the canvas that produced it.
	WorkflowID   string
	Schedules    []string
	RunsPerMonth int
	// Timezone and Suspended are as applied, an empty timezone meaning UTC. Nil on a
	// row from before they were recorded, where they are unknown.
	Timezone    *string
	Suspended   *bool
	InstalledAt time.Time
}

// ScheduleStore records the standing schedules dagweave has installed. Owner-scoped
// like the rest of the store.
type ScheduleStore interface {
	// RecordSchedule writes one install, replacing any earlier row for the same
	// cluster object. The key is (owner, argo instance, namespace, name), which is
	// what identifies a CronWorkflow on a cluster, so re-deploying a schedule after
	// editing its cadence moves the recorded number instead of adding a second row
	// nothing on the cluster corresponds to.
	RecordSchedule(s InstalledSchedule) error
	// ListSchedules returns every schedule recorded for the owner, deterministically
	// ordered. It backs the install-time cadence gate, which sums what a team has
	// already committed to before deciding whether it may commit to more.
	ListSchedules(ownerID string) ([]InstalledSchedule, error)
	// DeleteSchedule forgets one install, by the key RecordSchedule writes, so the
	// cadence gate stops counting it. ErrNotFound when there is no such row.
	DeleteSchedule(ownerID, argoInstanceID, namespace, name string) error
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ ScheduleStore = (*Memory)(nil)
	_ ScheduleStore = (*Postgres)(nil)
)

// scheduleKey identifies one CronWorkflow on one cluster target.
type scheduleKey struct {
	owner          string
	argoInstanceID string
	namespace      string
	name           string
}

func newScheduleKey(s InstalledSchedule) scheduleKey {
	return scheduleKey{owner: s.OwnerID, argoInstanceID: s.ArgoInstanceID, namespace: s.Namespace, name: s.Name}
}

// RecordSchedule implements ScheduleStore over the in-memory store.
func (m *Memory) RecordSchedule(s InstalledSchedule) error {
	if err := m.requireOwner(s.OwnerID); err != nil {
		return err
	}
	if s.InstalledAt.IsZero() {
		s.InstalledAt = time.Now()
	}
	s.Schedules = append([]string(nil), s.Schedules...)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.schedules[newScheduleKey(s)] = s
	return nil
}

// ListSchedules implements ScheduleStore over the in-memory store.
func (m *Memory) ListSchedules(ownerID string) ([]InstalledSchedule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []InstalledSchedule{}
	for k, s := range m.schedules {
		if k.owner != ownerID {
			continue
		}
		s.Schedules = append([]string(nil), s.Schedules...)
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ArgoInstanceID != out[j].ArgoInstanceID {
			return out[i].ArgoInstanceID < out[j].ArgoInstanceID
		}
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// DeleteSchedule implements ScheduleStore over the in-memory store.
func (m *Memory) DeleteSchedule(ownerID, argoInstanceID, namespace, name string) error {
	k := scheduleKey{owner: ownerID, argoInstanceID: argoInstanceID, namespace: namespace, name: name}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.schedules[k]; !ok {
		return ErrNotFound
	}
	delete(m.schedules, k)
	return nil
}

// cronChildOf reports whether workflowName is the name Argo's cron controller gives
// a child of the CronWorkflow cronName: the parent's name, a dash, and the
// scheduled time in Unix seconds. A manual `argo submit --from` gets random letters
// instead, and is not a scheduled run.
func cronChildOf(workflowName, cronName string) bool {
	rest, ok := strings.CutPrefix(workflowName, cronName+"-")
	if !ok || rest == "" {
		return false
	}
	for _, c := range rest {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// scheduleOwns reports whether s is the recorded schedule a reported run came from.
// A record made without an instance id was resolved by the connector that applied
// it, so that connector stands in for the instance.
func scheduleOwns(s InstalledSchedule, r Run) bool {
	if s.OwnerID != r.OwnerID || s.Namespace != r.ArgoNamespace || !cronChildOf(r.ArgoName, s.Name) {
		return false
	}
	if s.ArgoInstanceID == "" {
		return s.ConnectorID == r.ConnectorID
	}
	return s.ArgoInstanceID == r.ArgoInstanceID
}

// scheduleWorkflowLocked names the workflow whose deployed schedule started r, or ""
// when no schedule of ours explains it. Callers hold m.mu.
func (m *Memory) scheduleWorkflowLocked(r Run) string {
	for _, s := range m.schedules {
		if scheduleOwns(s, r) {
			return s.WorkflowID
		}
	}
	return ""
}
