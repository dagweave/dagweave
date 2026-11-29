package store

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"sort"
	"time"
)

// ErrReplayedAssertion is returned by ConsumeAssertionJTI when the jti has
// already been spent, which means the same signed assertion is being presented
// twice.
var ErrReplayedAssertion = errors.New("assertion already used")

// Connector status values. A connector is "pending" from creation until its
// first successful enrollment, then "online" once it has enrolled / heart-beat.
// The reaper stores "offline" when the heartbeats stop, and a connector that
// says it is stopping stores "disconnected", which the reaper never alerts on.
// Readers get both as offline from connectorStatus in api/connectors.go.
const (
	ConnectorStatusPending      = "pending"
	ConnectorStatusOnline       = "online"
	ConnectorStatusOffline      = "offline"
	ConnectorStatusDisconnected = "disconnected"
)

// ServedInstance is one Argo instance a connector is currently serving, with its
// namespace and reachability. Mirrors the connector.v1.ServedInstance proto and
// is the shape stored in the connector's served_instances JSON.
type ServedInstance struct {
	ArgoInstanceID string `json:"argoInstanceId"`
	Namespace      string `json:"namespace"`
	Healthy        bool   `json:"healthy"`
	// ArgoInstallScope is ArgoScopeCluster, ArgoScopeNamespaced or empty for
	// unknown, as the operator declared it on the ArgoConnection. A namespace per
	// run only works on cluster: a namespaced controller cannot watch a namespace
	// that did not exist when it started. Unknown is refused like namespaced,
	// because guessing wrong leaves every run hanging with nobody able to see why.
	ArgoInstallScope string `json:"argoInstallScope,omitempty"`
	// TraceURLTemplate deep-links this instance's run nodes to the operator's own
	// OTel backend, with {namespace}, {name} and {nodeId} left to substitute.
	// Either hand-written on the ArgoConnection or, usually, written by dagweave
	// from TraceBackend and TraceBackendURL. Empty means the operator named no
	// trace backend, so no link is shown.
	TraceURLTemplate string `json:"traceUrlTemplate,omitempty"`
	// WorkflowTraceURLTemplate is the same for the run as a whole, taking
	// {namespace} and {name} only. Argo's workflow span carries no node id.
	WorkflowTraceURLTemplate string `json:"workflowTraceUrlTemplate,omitempty"`
	// TraceBackendURL is the root of the operator's trace UI and TraceBackend is
	// which UI it is (TraceBackendJaeger, TraceBackendTempo, or empty for none).
	// The two templates above are derived from this pair; it is kept as the
	// operator set it so a reader can see the setting rather than its output.
	TraceBackendURL string `json:"traceBackendUrl,omitempty"`
	TraceBackend    string `json:"traceBackend,omitempty"`
	// TraceBackendDatasource is the Grafana datasource uid holding the Tempo
	// traces. Tempo gets no links without one, because Grafana Explore would
	// otherwise run TraceQL against whatever the org's default datasource is.
	TraceBackendDatasource string `json:"traceBackendDatasource,omitempty"`
	// TracingState is TracingEnabled, TracingDisabled, or empty for no verdict:
	// the connector saw nothing finished to judge from, or is too old to report
	// it. Empty must never be read as off, or every older connector would be
	// told its cluster is not tracing.
	TracingState string `json:"tracingState,omitempty"`

	// ArgoVersion and KubernetesVersion are what the connector found on the
	// cluster, or empty for no verdict. Empty is never "old": an older connector
	// reports nothing here, and gating a control on that would tell a user
	// running 4.1 that they are not.
	ArgoVersion       string `json:"argoVersion,omitempty"`
	KubernetesVersion string `json:"kubernetesVersion,omitempty"`
	// ArgoVersionSource says how ArgoVersion was established: "controller-metric"
	// (Argo's own metric, authoritative), "image-tag" (only as true as the
	// operator's image tagging), "pre-metric" (a controller answered and served
	// no version metric, so it predates v3.6.0 and ArgoVersion is empty), or ""
	// for nothing read at all.
	ArgoVersionSource string `json:"argoVersionSource,omitempty"`
	// Features are this instance's toggles as the connector reports them, one
	// entry per feature it knows. Empty is what a connector older than the field
	// sends, and it means no verdict: read as "all off" it would warn about every
	// cluster in a healthy fleet.
	Features []FeatureState `json:"features,omitempty"`

	// DRAAPIState is DRAServed, DRAAbsent, or empty for nothing read: an older
	// connector, or a discovery call that failed. Empty must never be read as the
	// group being off, or a cluster whose device claims work would be refused.
	// DRAAPIVersion is which resource.k8s.io it serves: "v1" from 1.34, "v1beta1"
	// or "v1beta2" where an operator turned the beta API on. Empty whenever
	// DRAAPIState is not DRAServed.
	DRAAPIState   string `json:"draApiState,omitempty"`
	DRAAPIVersion string `json:"draApiVersion,omitempty"`
}

// ArgoVersionPreMetric is the ArgoVersionSource of a controller that answered and
// served no version metric. It predates v3.6.0, which is a bound without a number.
const ArgoVersionPreMetric = "pre-metric"

// FeatureState is one feature toggle off a heartbeat. Name is the chart's
// values.yaml key ("logs", "artifacts"), so the UI can name the setting an
// operator has to flip. A feature the connector did not send has no entry here,
// and no entry is silence rather than "off".
type FeatureState struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

// The connector's verdict on whether Argo is exporting spans for an instance.
// Empty is a third state, not a default: see ServedInstance.TracingState.
const (
	TracingEnabled  = "enabled"
	TracingDisabled = "disabled"
)

// Whether the cluster's API server serves resource.k8s.io, which is what decides
// a device claim. Empty is a third state: see ServedInstance.DRAAPIState.
const (
	DRAServed = "served"
	DRAAbsent = "absent"
)

// Which trace UI a connection's links open. Empty is the default install.
const (
	TraceBackendJaeger = "jaeger"
	TraceBackendTempo  = "tempo"
)

// RunIdentityTemplate is one entry on the operator's permission menu, as the
// connector reports it at heartbeat. dagweave sees the id, the label and the
// parameter names it must ask for. It never sees the PolicyRules those render
// to: the connector holds them, and the builder is a form over this much.
type RunIdentityTemplate struct {
	ID     string                     `json:"id"`
	Label  string                     `json:"label"`
	Params []RunIdentityTemplateParam `json:"params,omitempty"`
}

// RunIdentityTemplateParam is one field on a template's form.
type RunIdentityTemplateParam struct {
	Name     string `json:"name"`
	Label    string `json:"label,omitempty"`
	Required bool   `json:"required,omitempty"`
}

// Connector is an operator's in-cluster connector registration. The
// enrollment_token is never stored, only its SHA-256 hash, and neither that hash
// nor the key bytes leave over the REST API. A short fingerprint of the public
// key does, so two clusters can be told apart.
// A connector is a team's cluster or one person's machine running Dagweave Local.
const (
	ConnectorKindCluster = "cluster"
	ConnectorKindLocal   = "local"
)

type Connector struct {
	ID      string
	OwnerID string
	// ConnectorKindCluster or ConnectorKindLocal. A local one is its OwnerUserID's alone.
	Kind                string
	OwnerUserID         string
	Name                string
	EnrollmentTokenHash string
	Enrolled            bool
	PublicKey           []byte
	ConnectorVersion    string
	ClusterID           string
	ServedInstances     []ServedInstance
	// Empty means the operator enabled no permission templates, which is the default install.
	RunIdentityTemplates []RunIdentityTemplate
	Status               string
	CreatedAt            time.Time
	LastSeenAt           *time.Time
	EnrolledAt           *time.Time
	// Nil means the token has no expiry.
	EnrollmentExpiresAt *time.Time
	// When this machine was first seen connecting beyond the local-machine limit; nil while within it.
	LocalGraceFrom *time.Time

	// Which replica is serving the Commands stream, and until when; Postgres keeps
	// these in stream_holder/stream_expires_at. Unexported for the reason
	// PendingCommand's lease fields are: nothing outside the store may read a lease
	// without going through the expiry check.
	streamHolder string
	streamExpiry time.Time

	// When a report from this connector was last refused for size; Postgres keeps
	// it in oversized_report_at. Unexported like the lease: a reader outside the
	// store would have to know what window makes it mean anything.
	oversizedReportAt time.Time

	// The runs heart-beating as this connector, which only a goodbye reads. Postgres keeps them in heartbeat_sessions.
	sessions map[string]beatSession
}

// ConnectorStore persists connector registrations, owner-scoped. Unlike the
// workflow Store there is no GlobalOwner fallback: a connector belongs to exactly
// one owner. The by-hash and by-id lookups are unscoped, because they back
// enrollment and bearer auth, where the caller has proven possession of the token
// or a signed assertion rather than a session.
type ConnectorStore interface {
	// CreateConnector registers a pending connector for ownerID and returns its id
	// and the one-time plaintext enrollment token. Only the token's SHA-256 hash is
	// stored, so the plaintext is returned exactly once here.
	CreateConnector(ownerID, name string) (id, plaintextToken string, err error)
	// CreateMachine is CreateConnector for a kind=local connector that belongs to userID inside ownerID's team.
	CreateMachine(ownerID, userID, name string) (id, plaintextToken string, err error)
	// RenewMachine puts a kind=local connector back to pending under a fresh
	// enrolment token, so a machine signing in again keeps its row and its runs.
	// ErrNotFound if id is not a local connector.
	RenewMachine(id string) (plaintextToken string, err error)
	// RevokeMachines deletes every kind=local connector userID owns in ownerID's team and returns their ids.
	RevokeMachines(ownerID, userID string) ([]string, error)
	// GetConnector returns a connector by id, owner-scoped. ErrNotFound if absent
	// or owned by someone else.
	GetConnector(id, ownerID string) (Connector, error)
	// ListConnectors returns the owner's connectors, newest first.
	ListConnectors(ownerID string) ([]Connector, error)
	// DeleteConnector removes a connector by id, owner-scoped.
	DeleteConnector(id, ownerID string) error
	// GetConnectorByTokenHash resolves an enrollment-token hash to its connector,
	// unscoped (enrollment presents the token, not a session). ErrNotFound if no
	// connector carries that hash.
	GetConnectorByTokenHash(hash string) (Connector, error)
	// GetConnectorByID resolves a connector id, unscoped (bearer auth presents a
	// signed assertion, not a session). ErrNotFound if absent.
	GetConnectorByID(id string) (Connector, error)
	// GetConnectorByPublicKey resolves the connector an ed25519 public key is bound to, unscoped. ErrNotFound if the key is bound to nothing.
	GetConnectorByPublicKey(publicKey []byte) (Connector, error)
	// BindEnrollment binds the key/cluster/version, marks the connector enrolled+online and spends the enrollment token, so an already-enrolled connector, or one whose token outlived its window, gets ErrNotFound and the token resolves to nothing afterwards.
	BindEnrollment(id string, publicKey []byte, clusterID, version string) error
	// TouchHeartbeat updates the liveness fields from a heartbeat: version, served
	// instances, the operator's permission menu, status, and last_seen_at. It names
	// no session, so no goodbye outranks it.
	TouchHeartbeat(id, version string, served []ServedInstance, menu []RunIdentityTemplate, status string) error
	// TouchHeartbeatInSession is TouchHeartbeat for a beat that names its heartbeat
	// session. While a goodbye names the same session, an ordinary beat changes
	// nothing. A goodbye leaves the connector online while another session that has
	// not said goodbye is on record.
	TouchHeartbeatInSession(id, session, version string, served []ServedInstance, menu []RunIdentityTemplate, status string) error
	// MarkOfflineConnectors flips every enrolled connector whose stored status is
	// still "online" but whose last_seen_at is older than `before` to the stored
	// status "offline", and returns just the connectors that transitioned. It is the
	// edge detector behind offline alerting (see api ConnectorReaper): the stored
	// "offline" is the idempotency marker, so a connector that is already offline is
	// not returned again on the next sweep, and a reconnect (TouchHeartbeat resets it
	// to "online") re-arms it. The transition is persisted, so a restart does not
	// re-alert. Only online->offline transitions are returned. It also forgets the
	// sessions on record.
	MarkOfflineConnectors(before time.Time) ([]Connector, error)

	// StartLocalGrace records at as when this machine's grace began, unless one is already recorded, and returns the recorded start.
	StartLocalGrace(id string, at time.Time) (time.Time, error)

	// ConsumeAssertionJTI spends a bearer assertion's jti until notAfter, returning ErrReplayedAssertion if some replica already spent it; call it only once the signature verifies.
	ConsumeAssertionJTI(jti, connectorID string, notAfter time.Time) error
	// PruneAssertionJTIs drops spent jtis past their notAfter, bounding the replay record by assertion TTL rather than by traffic.
	PruneAssertionJTIs() error

	DeviceAuthStore
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ ConnectorStore = (*Memory)(nil)
	_ ConnectorStore = (*Postgres)(nil)
)

// HashToken returns the hex SHA-256 of a token. Enrollment tokens are
// high-entropy, so a plain fast hash (not a password KDF) is the correct choice,
// matching the session-token scheme.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// DefaultEnrollmentTokenTTL is how long a minted token stays redeemable, matching kubeadm's bootstrap-token default; a leaked copy is dead a day later even if nobody notices.
const DefaultEnrollmentTokenTTL = 24 * time.Hour

// enrollmentExpiry turns a store's configured TTL into a deadline: zero means the default, and a negative one mints an already-stale token, which only tests want.
func enrollmentExpiry(ttl time.Duration) time.Time {
	if ttl == 0 {
		ttl = DefaultEnrollmentTokenTTL
	}
	return time.Now().Add(ttl)
}

// EnrollmentTokenExpired reports whether an unspent token has outlived its window. A nil expiry is a row from before the column and stays redeemable.
func (c Connector) EnrollmentTokenExpired(now time.Time) bool {
	return c.EnrollmentExpiresAt != nil && !now.Before(*c.EnrollmentExpiresAt)
}

// newEnrollmentToken returns a URL-safe, unpadded, 256-bit random token.
func newEnrollmentToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ConnectorSeeder registers a pending cluster connector under an enrolment token
// the operator chose rather than one minted here, so a self-hosted install's own
// connector can enrol from a Secret both sides read. It is idempotent on the
// name alone: an install has one such connector whoever ADMIN_EMAIL names, so a
// row already there is returned with its owner and created false and left alone,
// which is what every restart, every second replica and a changed admin find.
type ConnectorSeeder interface {
	SeedConnector(ownerID, name, token string) (id, owner string, created bool, err error)
}

// --- Memory implementation ---

func (m *Memory) SeedConnector(ownerID, name, token string) (string, string, bool, error) {
	if err := m.requireOwner(ownerID); err != nil {
		return "", "", false, err
	}
	id, err := newID()
	if err != nil {
		return "", "", false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.connectors {
		if c.Kind == ConnectorKindCluster && c.Name == name {
			return c.ID, c.OwnerID, false, nil
		}
	}
	// No expiry: the operator's token sits in a Secret until the connector's first boot spends it.
	m.connectors[id] = Connector{
		ID:                  id,
		OwnerID:             ownerID,
		Kind:                ConnectorKindCluster,
		Name:                name,
		EnrollmentTokenHash: HashToken(token),
		Status:              ConnectorStatusPending,
		CreatedAt:           time.Now(),
	}
	return id, ownerID, true, nil
}

func (m *Memory) CreateConnector(ownerID, name string) (string, string, error) {
	return m.createConnector(ownerID, "", ConnectorKindCluster, name)
}

func (m *Memory) CreateMachine(ownerID, userID, name string) (string, string, error) {
	return m.createConnector(ownerID, userID, ConnectorKindLocal, name)
}

func (m *Memory) RevokeMachines(ownerID, userID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := []string{}
	for id, c := range m.connectors {
		if c.Kind == ConnectorKindLocal && c.OwnerID == ownerID && c.OwnerUserID == userID {
			delete(m.connectors, id)
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

func (m *Memory) RenewMachine(id string) (string, error) {
	token, err := newEnrollmentToken()
	if err != nil {
		return "", err
	}
	exp := enrollmentExpiry(m.EnrollmentTokenTTL)
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.connectors[id]
	if !ok || c.Kind != ConnectorKindLocal {
		return "", ErrNotFound
	}
	c.EnrollmentTokenHash = HashToken(token)
	c.EnrollmentExpiresAt = &exp
	c.Enrolled = false
	c.PublicKey = nil
	c.Status = ConnectorStatusPending
	c.sessions = nil
	m.connectors[id] = c
	return token, nil
}

func (m *Memory) createConnector(ownerID, userID, kind, name string) (string, string, error) {
	if err := m.requireOwner(ownerID); err != nil {
		return "", "", err
	}
	id, err := newID()
	if err != nil {
		return "", "", err
	}
	token, err := newEnrollmentToken()
	if err != nil {
		return "", "", err
	}
	exp := enrollmentExpiry(m.EnrollmentTokenTTL)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.connectors[id] = Connector{
		ID:                  id,
		OwnerID:             ownerID,
		Kind:                kind,
		OwnerUserID:         userID,
		Name:                name,
		EnrollmentTokenHash: HashToken(token),
		Status:              ConnectorStatusPending,
		CreatedAt:           time.Now(),
		EnrollmentExpiresAt: &exp,
	}
	return id, token, nil
}

// MarkConnectorLocal makes a connector userID's own machine. Memory only: it
// stands in for the device sign-in in tests until that writes such rows itself.
func (m *Memory) MarkConnectorLocal(id, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.connectors[id]
	if !ok {
		return ErrNotFound
	}
	c.Kind, c.OwnerUserID = ConnectorKindLocal, userID
	m.connectors[id] = c
	return nil
}

func (m *Memory) GetConnector(id, ownerID string) (Connector, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.connectors[id]
	if !ok || c.OwnerID != ownerID {
		return Connector{}, ErrNotFound
	}
	return c, nil
}

func (m *Memory) ListConnectors(ownerID string) ([]Connector, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Connector{}
	for _, c := range m.connectors {
		if c.OwnerID == ownerID {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *Memory) DeleteConnector(id, ownerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.connectors[id]
	if !ok || c.OwnerID != ownerID {
		return ErrNotFound
	}
	delete(m.connectors, id)
	return nil
}

func (m *Memory) GetConnectorByTokenHash(hash string) (Connector, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	// A spent token is stored as the empty hash, which no real token hashes to.
	if hash == "" {
		return Connector{}, ErrNotFound
	}
	for _, c := range m.connectors {
		if c.EnrollmentTokenHash == hash {
			return c, nil
		}
	}
	return Connector{}, ErrNotFound
}

func (m *Memory) GetConnectorByID(id string) (Connector, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.connectors[id]
	if !ok {
		return Connector{}, ErrNotFound
	}
	return c, nil
}

func (m *Memory) GetConnectorByPublicKey(publicKey []byte) (Connector, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	// A pending connector has no key yet, so an empty argument must not match it.
	if len(publicKey) == 0 {
		return Connector{}, ErrNotFound
	}
	for _, c := range m.connectors {
		if bytes.Equal(c.PublicKey, publicKey) {
			return c, nil
		}
	}
	return Connector{}, ErrNotFound
}

func (m *Memory) BindEnrollment(id string, publicKey []byte, clusterID, version string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.connectors[id]
	// A token that is spent, or past its window, has nothing left to bind.
	if !ok || c.Enrolled || c.EnrollmentTokenExpired(time.Now()) {
		return ErrNotFound
	}
	now := time.Now()
	c.EnrollmentTokenHash = ""
	c.PublicKey = append([]byte(nil), publicKey...)
	c.ClusterID = clusterID
	c.ConnectorVersion = version
	c.Enrolled = true
	c.Status = ConnectorStatusOnline
	c.EnrolledAt = &now
	c.LastSeenAt = &now
	m.connectors[id] = c
	return nil
}

func (m *Memory) TouchHeartbeat(id, version string, served []ServedInstance, menu []RunIdentityTemplate, status string) error {
	return m.TouchHeartbeatInSession(id, "", version, served, menu, status)
}

func (m *Memory) TouchHeartbeatInSession(id, session, version string, served []ServedInstance, menu []RunIdentityTemplate, status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.connectors[id]
	if !ok {
		return ErrNotFound
	}
	now := time.Now()
	status, sessions, apply := applyHeartbeat(c.sessions, session, status, now)
	if !apply {
		return nil
	}
	c.sessions = sessions
	if version != "" {
		c.ConnectorVersion = version
	}
	c.ServedInstances = served
	c.RunIdentityTemplates = menu
	if status != "" {
		c.Status = status
	}
	c.LastSeenAt = &now
	m.connectors[id] = c
	return nil
}

// beatSession is one run heart-beating as a connector: when it last beat, and whether that beat was its goodbye.
type beatSession struct {
	At   time.Time `json:"at"`
	Gone bool      `json:"gone,omitempty"`
}

// goodbyeMemory is how long a goodbye is remembered, which only has to outlast a beat still in flight when it was sent.
const goodbyeMemory = 10 * time.Minute

// applyHeartbeat is what one beat does to a row's status and its runs. A beat from
// a run that already said goodbye changes nothing. A goodbye leaves the row online
// while another run that has not said goodbye is on record, so that run's silence
// is still the reaper's to judge.
func applyHeartbeat(sessions map[string]beatSession, session, status string, now time.Time) (string, map[string]beatSession, bool) {
	next := make(map[string]beatSession, len(sessions)+1)
	for s, b := range sessions {
		if !b.Gone || now.Sub(b.At) <= goodbyeMemory {
			next[s] = b
		}
	}
	goodbye := status == ConnectorStatusDisconnected
	if session == "" {
		if goodbye && stillBeating(next, "") {
			return ConnectorStatusOnline, next, true
		}
		return status, next, true
	}
	if next[session].Gone && !goodbye {
		return "", nil, false
	}
	next[session] = beatSession{At: now, Gone: goodbye}
	if goodbye && stillBeating(next, session) {
		return ConnectorStatusOnline, next, true
	}
	return status, next, true
}

// stillBeating reports whether any run other than except is on record without a goodbye.
func stillBeating(sessions map[string]beatSession, except string) bool {
	for s, b := range sessions {
		if s != except && !b.Gone {
			return true
		}
	}
	return false
}

func (m *Memory) StartLocalGrace(id string, at time.Time) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.connectors[id]
	if !ok {
		return time.Time{}, ErrNotFound
	}
	if c.LocalGraceFrom == nil {
		c.LocalGraceFrom = &at
		m.connectors[id] = c
	}
	return *c.LocalGraceFrom, nil
}

func (m *Memory) ConsumeAssertionJTI(jti, _ string, notAfter time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// A jti held past its notAfter is stale bookkeeping, not a live assertion.
	if until, ok := m.assertionJTIs[jti]; ok && until.After(time.Now()) {
		return ErrReplayedAssertion
	}
	m.assertionJTIs[jti] = notAfter
	return nil
}

func (m *Memory) PruneAssertionJTIs() error {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for jti, until := range m.assertionJTIs {
		if !until.After(now) {
			delete(m.assertionJTIs, jti)
		}
	}
	return nil
}

func (m *Memory) MarkOfflineConnectors(before time.Time) ([]Connector, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Connector{}
	for id, c := range m.connectors {
		if c.Enrolled && c.Status == ConnectorStatusOnline &&
			c.LastSeenAt != nil && c.LastSeenAt.Before(before) {
			c.Status = ConnectorStatusOffline
			// The email covers every run that went quiet, so none of them is left to keep a later goodbye online.
			c.sessions = nil
			m.connectors[id] = c
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}
