package store

import (
	"maps"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Trigger types. A trigger is a new entry point into the run-dispatch path: it
// binds a workflow to a connector (with namespace/instance) and a firing rule.
const (
	TriggerTypeManual  = "manual"
	TriggerTypeCron    = "cron"
	TriggerTypeWebhook = "webhook"
	TriggerTypeGithub  = "github"
	// TriggerTypeSNS fires on an AWS SNS HTTPS notification. It carries no
	// per-trigger secret: authority is the AWS SNS message signature verified at
	// the receiver. Source-specific config (e.g. the expected topic ARN) lives in
	// the generic Config column, the same extension point TriggerTypeS3 reads its
	// bucket and filters from.
	TriggerTypeSNS = "sns"
	// TriggerTypeS3 fires on an S3 event notification routed through SNS, so it
	// arrives on the same signed receiver as TriggerTypeSNS and likewise stores no
	// credential: S3 publishes to a topic, the topic delivers over HTTPS, and the
	// message signature is the authority. Config carries bucket (required) plus the
	// optional prefix/suffix filters and topicArn binding. Routing S3 straight to
	// SQS would need a poller holding the user's AWS keys, and dagweave holds no
	// cloud credentials.
	TriggerTypeS3 = "s3"
)

// What came of an SNS message a trigger received.
const (
	EventConfirmed = "confirmed"
	EventStarted   = "started"
	EventIgnored   = "ignored"
	EventRefused   = "refused"
)

// A cron trigger's concurrencyPolicy, with Argo CronWorkflow's names and meaning.
const (
	ConcurrencyAllow   = "Allow"
	ConcurrencyForbid  = "Forbid"
	ConcurrencyReplace = "Replace"
)

// ValidConcurrencyPolicy reports whether p is one of the three policies.
func ValidConcurrencyPolicy(p string) bool {
	return p == ConcurrencyAllow || p == ConcurrencyForbid || p == ConcurrencyReplace
}

// GitHub event discriminators for a github trigger's GitEvent field. A github
// trigger means "push to GitBranch" by default; GitEventPush is the default so an
// empty GitEvent keeps that behavior.
const (
	GitEventPush        = "push"
	GitEventPullRequest = "pull_request"
	GitEventTag         = "tag"
)

// gitEventOrDefault normalizes an empty GitEvent to push: a github trigger with
// no GitEvent set means push-to-GitBranch.
func gitEventOrDefault(e string) string {
	if e == "" {
		return GitEventPush
	}
	return e
}

// gitBranchMatches applies the per-event branch semantics for a github trigger:
//   - push: fire on a push to a branch GitBranch names, exactly or as a glob
//     (BranchGlobMatch). Renovate's branches are renovate/<anything>, new with
//     every update, so only a glob can name them.
//   - pull_request: match on the PR base branch; an empty trigger GitBranch means
//     "any base branch", otherwise the base branch must match.
//   - tag: a tag has no branch, so GitBranch is not meaningful; match on repo+event.
func gitBranchMatches(event, triggerBranch, evBranch string) bool {
	switch event {
	case GitEventTag:
		return true
	case GitEventPullRequest:
		return triggerBranch == "" || triggerBranch == evBranch
	default: // push
		return triggerBranch == evBranch || BranchGlobMatch(triggerBranch, evBranch)
	}
}

// ValidBranchGlob reports whether pattern is one BranchGlobMatch can read. A
// malformed one would match nothing, silently, so a trigger naming it is refused.
func ValidBranchGlob(pattern string) error {
	for _, part := range strings.Split(pattern, "**") {
		if _, err := path.Match(part, ""); err != nil {
			return err
		}
	}
	return nil
}

// BranchGlobMatch is path.Match with one addition: "**" matches any run of
// characters, "/" included, so renovate/** takes renovate/a/b as well as
// renovate/a. Git refuses *, ? and [ in a branch name, so a literal branch can
// never read as a pattern. Memoised on (piece, offset), because the pattern is a
// user's and the webhook runs it on every push.
func BranchGlobMatch(pattern, name string) bool {
	parts := strings.Split(pattern, "**")
	if len(parts) == 1 {
		ok, _ := path.Match(pattern, name)
		return ok
	}
	// seen[k][i] answers: with a "**" before parts[k], does name[i:] match the rest?
	seen := make([]map[int]bool, len(parts))
	for k := range seen {
		seen[k] = map[int]bool{}
	}
	var piece, afterStar func(k, i int) bool
	piece = func(k, i int) bool {
		if k == len(parts)-1 {
			ok, _ := path.Match(parts[k], name[i:])
			return ok
		}
		for end := i; end <= len(name); end++ {
			if end < len(name) && !utf8.RuneStart(name[end]) {
				continue
			}
			if ok, _ := path.Match(parts[k], name[i:end]); ok && afterStar(k+1, end) {
				return true
			}
		}
		return false
	}
	afterStar = func(k, i int) bool {
		if v, ok := seen[k][i]; ok {
			return v
		}
		v := piece(k, i)
		if !v && i < len(name) {
			_, size := utf8.DecodeRuneInString(name[i:])
			v = afterStar(k, i+size)
		}
		seen[k][i] = v
		return v
	}
	return piece(0, 0)
}

// GitPathFilter narrows a push github trigger to the files a push touched: the
// "skip a docs-only push" a GitHub Actions workflow spells with paths and
// paths-ignore. The two lists compose per file rather than per list. A file counts
// when Include is empty or matches it and Exclude does not match it, so both lists
// may be set at once. Both empty is no filter.
type GitPathFilter struct {
	Include []string `json:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
}

// Empty reports a filter that narrows nothing, the state of every trigger that
// never asked for one.
func (f GitPathFilter) Empty() bool { return len(f.Include) == 0 && len(f.Exclude) == 0 }

// Trigger fires a stored workflow on a connector. It is owner-scoped with no
// GlobalOwner fallback, exactly like Connector and Run. The webhook secret is
// never stored, only its SHA-256 hash (SecretHash), and the hash is never
// surfaced over the REST API. Signed webhook triggers additionally store a
// plaintext SigningKey (the raw HMAC key), also never surfaced over REST. Cron
// triggers carry a spec plus the persisted NextFireAt/LastFiredAt the scheduler
// advances via ClaimCronFire.
type Trigger struct {
	ID             string
	OwnerID        string
	WorkflowID     string
	ConnectorID    string
	Namespace      string
	ArgoInstanceID string
	Type           string
	Enabled        bool
	CronSpec       string
	// ConcurrencyPolicy is one of the Concurrency* constants, cron triggers only.
	ConcurrencyPolicy string
	NextFireAt        *time.Time
	LastFiredAt       *time.Time
	// LastError is the outcome of the most recent fire attempt: '' after a clean
	// fire, otherwise the dispatch error. Paired with LastFiredAt so the triggers UI
	// can show "last fired 3m ago / last error: …", making a trigger that silently
	// stopped firing (e.g. its connector went offline) visible. Set by
	// RecordTriggerFire on every fire path (cron, webhook, github).
	LastError string
	// The last validly signed SNS message an sns or s3 trigger got, and what came of it.
	// One of the Event* outcomes; LastEventAt nil means none was recorded.
	LastEventAt      *time.Time
	LastEventOutcome string
	LastEventDetail  string
	SecretHash       string
	// SigningKey, when non-empty, is the raw per-trigger HMAC-SHA256 key for
	// replay-protected (signed) webhooks. Unlike SecretHash it is stored in
	// plaintext because HMAC verification needs the raw key; it is set only for
	// triggers that opted into signing and is never surfaced over the REST view.
	SigningKey string
	// GitRepo/GitBranch/GitEvent match a GitHub delivery (github triggers only):
	// GitRepo is the "owner/name" full_name; GitEvent discriminates the delivery
	// (push|pull_request|tag, "" == push); GitBranch is
	// interpreted per GitEvent: the pushed branch for push, the PR base branch (or
	// "" for any) for pull_request, and ignored for tag. A github trigger stores only
	// what to match on; authority is the shared App webhook secret verified at the
	// receiver, so there is no per-trigger secret.
	GitRepo   string
	GitBranch string
	GitEvent  string
	// GitPaths is the push-only path filter (see GitPathFilter), a typed column
	// beside the three matching fields above rather than a key in Config, which is
	// map[string]string and has nowhere to put a list of globs.
	GitPaths GitPathFilter
	// Config is the generic per-source JSONB config bag (nullable). It is the
	// extension point for sources that need settings the typed columns above do not
	// cover: an SNS trigger stores its expected topic ARN here, and an S3 trigger its
	// bucket and filters. Nil for trigger types that need no extra config.
	Config map[string]string
	// Its standing dispatch authorization, since a fire has no logged-in actor.
	DispatchScopeID string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// TriggerStore persists triggers, owner-scoped, paralleling ConnectorStore and
// RunStore. The by-id lookup (GetTriggerByID) is unscoped: it backs
// the webhook receiver, where the caller proves authority with a per-trigger
// secret rather than a session. DueCronTriggers/ClaimCronFire back the scheduler.
type TriggerStore interface {
	// CreateTrigger inserts a trigger and returns its id. A blank t.ID is
	// allocated; zero CreatedAt/UpdatedAt are set to now.
	CreateTrigger(t Trigger) (string, error)
	// GetTrigger returns a trigger by id, owner-scoped. ErrNotFound if absent or
	// owned by someone else.
	GetTrigger(id, ownerID string) (Trigger, error)
	// ListTriggers returns the owner's triggers, newest first.
	ListTriggers(ownerID string) ([]Trigger, error)
	// ListTriggersByWorkflow returns the owner's triggers for one workflow, newest
	// first.
	ListTriggersByWorkflow(workflowID, ownerID string) ([]Trigger, error)
	// UpdateTrigger applies the editable fields (enabled, namespace, instance,
	// cron spec, next-fire, secret hash, path filter, config, updated_at) to the trigger
	// matched by id+owner. ErrNotFound if no such trigger. The secret hash is written as
	// given, empty included, so an edit can take a bearer credential away and a
	// caller has to read before it writes. An empty signing key still means keep:
	// signing is one-way and no omitted field may undo it. A changed config clears
	// the last event.
	UpdateTrigger(t Trigger) error
	// DeleteTrigger removes a trigger by id, owner-scoped.
	DeleteTrigger(id, ownerID string) error
	// GetTriggerByID resolves a trigger id, unscoped (the webhook presents a
	// secret, not a session). ErrNotFound if absent.
	GetTriggerByID(id string) (Trigger, error)
	// GithubTriggersFor returns the enabled github triggers of one owner matching
	// repo full_name, event (push|pull_request|tag), and branch. The owner is
	// required and is the team that claimed the delivery's App installation: the
	// shared webhook secret proves the delivery came from GitHub, never whose
	// delivery it is, so without the predicate a repo full name alone would fire
	// another team's trigger. Branch semantics vary by event (see
	// gitBranchMatches); for a tag the branch argument is ignored.
	GithubTriggersFor(repoFullName, branch, event, ownerID string) ([]Trigger, error)
	// DueCronTriggers returns enabled cron triggers whose NextFireAt is at or
	// before now.
	DueCronTriggers(now time.Time) ([]Trigger, error)
	// ClaimCronFire atomically advances a cron trigger's NextFireAt from
	// expectedNext to newNext (and records firedAt as LastFiredAt), returning true
	// iff this caller won the compare-and-swap. Two schedulers racing the same
	// window: exactly one gets true, so the workflow fires once.
	ClaimCronFire(id string, expectedNext, newNext, firedAt time.Time) (bool, error)
	// ClaimCronFireAlone is ClaimCronFire that also takes the trigger's fire lease; migration 0088 says why.
	ClaimCronFireAlone(id string, expectedNext, newNext, firedAt, leaseUntil time.Time) (bool, error)
	// RecordTriggerFire records the outcome of a fire attempt on a trigger: it sets
	// LastFiredAt to firedAt and LastError to fireErr (empty clears a prior error).
	// It is unscoped like GetTriggerByID: the fire paths (cron scheduler, webhook,
	// github receiver) authenticate the delivery, not a session, and best-effort:
	// an ErrNotFound (trigger deleted mid-fire) is the caller's to ignore.
	// It also releases the ClaimCronFireAlone lease.
	RecordTriggerFire(id string, firedAt time.Time, fireErr string) error
	// RecordTriggerEvent replaces the last-event record. Unscoped like RecordTriggerFire.
	RecordTriggerEvent(id string, at time.Time, outcome, detail string) error
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ TriggerStore = (*Memory)(nil)
	_ TriggerStore = (*Postgres)(nil)
)

// --- Memory implementation ---

func (m *Memory) CreateTrigger(t Trigger) (string, error) {
	if err := m.requireOwner(t.OwnerID); err != nil {
		return "", err
	}
	if t.ID == "" {
		id, err := newID()
		if err != nil {
			return "", err
		}
		t.ID = id
	}
	now := time.Now()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	if t.UpdatedAt.IsZero() {
		t.UpdatedAt = now
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.triggers[t.ID] = t
	return t.ID, nil
}

func (m *Memory) GetTrigger(id, ownerID string) (Trigger, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.triggers[id]
	if !ok || t.OwnerID != ownerID {
		return Trigger{}, ErrNotFound
	}
	return t, nil
}

func (m *Memory) ListTriggers(ownerID string) ([]Trigger, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Trigger{}
	for _, t := range m.triggers {
		if t.OwnerID == ownerID {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *Memory) ListTriggersByWorkflow(workflowID, ownerID string) ([]Trigger, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Trigger{}
	for _, t := range m.triggers {
		if t.OwnerID == ownerID && t.WorkflowID == workflowID {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *Memory) UpdateTrigger(t Trigger) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.triggers[t.ID]
	if !ok || existing.OwnerID != t.OwnerID {
		return ErrNotFound
	}
	existing.Enabled = t.Enabled
	existing.Namespace = t.Namespace
	existing.ArgoInstanceID = t.ArgoInstanceID
	existing.CronSpec = t.CronSpec
	existing.ConcurrencyPolicy = t.ConcurrencyPolicy
	existing.NextFireAt = t.NextFireAt
	// Rewritten with the target, since an edit can move the trigger to a namespace the old scope never covered.
	existing.DispatchScopeID = t.DispatchScopeID
	existing.SecretHash = t.SecretHash
	existing.GitPaths = t.GitPaths
	// The last event was about the old source, so a changed one starts blank.
	if !maps.Equal(existing.Config, t.Config) {
		existing.LastEventAt, existing.LastEventOutcome, existing.LastEventDetail = nil, "", ""
	}
	existing.Config = t.Config
	if t.SigningKey != "" {
		existing.SigningKey = t.SigningKey
	}
	existing.UpdatedAt = time.Now()
	m.triggers[t.ID] = existing
	return nil
}

func (m *Memory) DeleteTrigger(id, ownerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.triggers[id]
	if !ok || t.OwnerID != ownerID {
		return ErrNotFound
	}
	delete(m.triggers, id)
	return nil
}

func (m *Memory) GetTriggerByID(id string) (Trigger, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.triggers[id]
	if !ok {
		return Trigger{}, ErrNotFound
	}
	return t, nil
}

func (m *Memory) GithubTriggersFor(repoFullName, branch, event, ownerID string) ([]Trigger, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Trigger{}
	for _, t := range m.triggers {
		if t.OwnerID != ownerID {
			continue
		}
		if t.Type != TriggerTypeGithub || !t.Enabled || t.GitRepo != repoFullName {
			continue
		}
		if gitEventOrDefault(t.GitEvent) != event {
			continue
		}
		if !gitBranchMatches(event, t.GitBranch, branch) {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

func (m *Memory) DueCronTriggers(now time.Time) ([]Trigger, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Trigger{}
	for _, t := range m.triggers {
		if t.Type != TriggerTypeCron || !t.Enabled || t.NextFireAt == nil {
			continue
		}
		if !t.NextFireAt.After(now) {
			out = append(out, t)
		}
	}
	return out, nil
}

func (m *Memory) ClaimCronFire(id string, expectedNext, newNext, firedAt time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.triggers[id]
	if !ok {
		return false, ErrNotFound
	}
	// CAS: only the caller whose expectedNext matches the stored NextFireAt wins.
	if t.NextFireAt == nil || !t.NextFireAt.Equal(expectedNext) {
		return false, nil
	}
	nn := newNext
	fa := firedAt
	t.NextFireAt = &nn
	t.LastFiredAt = &fa
	m.triggers[id] = t
	return true, nil
}

func (m *Memory) ClaimCronFireAlone(id string, expectedNext, newNext, firedAt, leaseUntil time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.triggers[id]
	if !ok {
		return false, ErrNotFound
	}
	if t.NextFireAt == nil || !t.NextFireAt.Equal(expectedNext) {
		return false, nil
	}
	if until, held := m.triggerLeases[id]; held && until.After(firedAt) {
		return false, nil
	}
	nn := newNext
	fa := firedAt
	t.NextFireAt = &nn
	t.LastFiredAt = &fa
	m.triggers[id] = t
	m.triggerLeases[id] = leaseUntil
	return true, nil
}

func (m *Memory) RecordTriggerFire(id string, firedAt time.Time, fireErr string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.triggers[id]
	if !ok {
		return ErrNotFound
	}
	delete(m.triggerLeases, id)
	fa := firedAt
	t.LastFiredAt = &fa
	t.LastError = fireErr
	m.triggers[id] = t
	return nil
}

func (m *Memory) RecordTriggerEvent(id string, at time.Time, outcome, detail string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.triggers[id]
	if !ok {
		return ErrNotFound
	}
	t.LastEventAt, t.LastEventOutcome, t.LastEventDetail = &at, outcome, detail
	m.triggers[id] = t
	return nil
}
