// Package store persists workflow graph IRs behind the Store interface, with an
// in-memory implementation (NewMemory) and a Postgres one (NewPostgres).
package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrNotFound is returned when an id does not exist.
var ErrNotFound = errors.New("workflow not found")

// GlobalOwner is the owner used when auth is disabled: the single owner writes
// with it and reads with it. Despite the name it is not shared. A read matches it
// only when the caller is it, so with auth on a row owned by "" is nobody's.
const GlobalOwner = ""

// ErrNoOwner is a write with an empty owner while auth is on. Such a row
// would belong to no team, so it is refused rather than stored.
var ErrNoOwner = errors.New("store: refusing to write a row with no owner while auth is on")

func checkOwner(required bool, owner string) error {
	if required && owner == GlobalOwner {
		return ErrNoOwner
	}
	return nil
}

// Template visibility scopes. VisibilityPrivate is the
// default owner-only behaviour; VisibilityTeam lets other members of the owning
// team reference a published WFT. Any value other than VisibilityTeam is treated
// as private, so a zero-value ("") row is private.
const (
	VisibilityPrivate = "private"
	VisibilityTeam    = "team"
	// VisibilityMarketplace lists a WFT in the marketplace gallery for the publishing
	// team alone: its own members browse and install it, no other team sees it. A
	// plain "publish to the marketplace" means this, because a template body can carry
	// an internal registry path or hostname. It never widens the owner-scoped
	// GetTemplate read: listings are reached only through browse/install.
	//
	// Older rows may hold a deployment-wide value; they narrow to their own team
	// instead of being migrated wider, and a publish that still names it is refused.
	// The marketplace is for teams inside one organisation, never every team.
	VisibilityMarketplace = "marketplace"
	// VisibilityOrganisation lists a WFT to every member of every team in the
	// publishing team's organisation, and to its own members whatever organisation
	// it is in. A listing only reaches this far when its publisher publishes it here.
	VisibilityOrganisation = "organisation"
)

// Summary is a list-view row. Folder and Namespace are the workspace filter
// facets: Folder is the stored one-level folder string; Namespace is the target
// Kubernetes namespace derived from the IR's settings.namespace. Labels are the
// free-form tags a user attaches to a workflow for filtering.
type Summary struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Folder    string   `json:"folder,omitempty"`
	Namespace string   `json:"namespace,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	// UpdatedAt is the last write to the workflow row; nil for a row that predates
	// the column. NodeCount and Kind come from the IR at read time, like Namespace;
	// an empty Kind stays empty.
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
	NodeCount int        `json:"nodeCount,omitempty"`
	Kind      string     `json:"kind,omitempty"`
	// Git is where a linked workflow's file lives. Set by the API, not the store.
	Git *SummaryGit `json:"git,omitempty"`
	// Can is what the caller may do to this row. Set by the API, not the store.
	Can *SummaryCan `json:"can,omitempty"`
}

// SummaryCan is the caller's access to one workflow row.
type SummaryCan struct {
	Write  bool `json:"write"`
	Run    bool `json:"run"`
	Delete bool `json:"delete"`
}

// SummaryGit is the part of a Git link a list row shows.
type SummaryGit struct {
	Repo string `json:"repo"`
	Path string `json:"path"`
	Ref  string `json:"ref"`
}

// Store holds workflow IRs keyed by id, scoped to an owner. An empty ownerID
// (GlobalOwner) is the single-owner / auth-disabled caller and matches the rows
// written with it. It is not a wildcard: no method widens a read because the owner
// is empty.
type Store interface {
	// List is every workflow of ownerID. A failed read is an error, never a short or empty list.
	List(ownerID string) ([]Summary, error)
	// WorkflowNames is every workflow of ownerID, id to name.
	WorkflowNames(ctx context.Context, ownerID string) (map[string]string, error)
	Get(id, ownerID string) (json.RawMessage, error)
	Create(ir json.RawMessage, name, folder, ownerID string) (string, error)
	Update(id, ownerID string, ir json.RawMessage, name, folder string) error
	Delete(id, ownerID string) error
	// DeletedWorkflowNames is the name, id to name, of each workflow of ownerID that was deleted after it had run.
	DeletedWorkflowNames(ctx context.Context, ownerID string) (map[string]string, error)
	// SetLabels replaces a workflow's labels wholesale (normalised: trimmed,
	// de-duplicated, sorted, empties dropped). Exact-owner match like Update, so a
	// global/example is read-only and a missing/other-owner id is ErrNotFound.
	SetLabels(id, ownerID string, labels []string) error
}

type record struct {
	name   string
	folder string
	ir     json.RawMessage
	owner  string
	labels []string
	// updatedAt is the last write; zero means never written (listed without it).
	updatedAt time.Time
}

type deletedWorkflow struct{ owner, name string }

// nodeCountAndKindFromIR reads the node count and manifest kind, tolerating malformed input.
func nodeCountAndKindFromIR(raw json.RawMessage) (int, string) {
	var v struct {
		Nodes []json.RawMessage `json:"nodes"`
		Kind  string            `json:"kind"`
	}
	_ = json.Unmarshal(raw, &v)
	return len(v.Nodes), v.Kind
}

// namespaceFromIR pulls the target Kubernetes namespace out of a workflow's IR
// (settings.namespace), tolerating malformed input. It is the source of the
// namespace filter facet; absent means "".
// listName is what a list shows for a workflow. One that sets only Argo's
// generateName has no name, so it shows the prefix without its trailing dash.
func listName(name, generateName string) string {
	if name != "" {
		return name
	}
	return strings.TrimSuffix(generateName, "-")
}

// generateNameFromIR reads the IR's generateName, tolerating malformed input.
func generateNameFromIR(raw json.RawMessage) string {
	var v struct {
		GenerateName string `json:"generateName"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.GenerateName
}

func namespaceFromIR(raw json.RawMessage) string {
	var v struct {
		Settings struct {
			Namespace string `json:"namespace"`
		} `json:"settings"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.Settings.Namespace
}

// normalizeLabels trims, drops empties, de-duplicates and sorts a label set so
// storage and the filter facet see one canonical form.
func normalizeLabels(labels []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(labels))
	for _, l := range labels {
		l = strings.TrimSpace(l)
		if l == "" || seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	sort.Strings(out)
	return out
}

// TemplateSummary is a list-view row for one WorkflowTemplate version.
type TemplateSummary struct {
	Name        string `json:"name"`
	Base        string `json:"base"`
	Version     int    `json:"version"`
	ContentHash string `json:"contentHash"`
	Vetted      bool   `json:"vetted"`
	// Published is author intent: the template is referenceable in My Templates and
	// is what unpublish clears. Distinct from Vetted, which is
	// dagweave curation + GC-protection.
	Published bool `json:"published"`
}

// TeamTemplate is one team-visible WFT version owned by a team, for the shared
// read path. Owner identifies the owning team so the caller
// can group/label a teammate's referenceable template distinctly from its own.
type TeamTemplate struct {
	Owner string
	TemplateSummary
}

// MarketplaceListing is one marketplace listing: the latest version of a base a team
// has published at VisibilityMarketplace or VisibilityOrganisation. Owner is the
// publishing team id, carried for gallery attribution and for scoping.
type MarketplaceListing struct {
	Owner      string
	Visibility string
	TemplateSummary
}

// InstalledTemplate is one installed_templates row: a WFT (wftName at contentHash)
// that dagweave has applied to a cluster target (argoInstanceID + namespace). It
// backs the catalog GC sweep, which enumerates what dagweave
// installed on the owner's behalf so it can clean up the now-unreferenced ones.
type InstalledTemplate struct {
	ArgoInstanceID string
	Namespace      string
	WFTName        string
	ContentHash    string
	// ClusterScope marks a ClusterWorkflowTemplate install. Such an object is not
	// in any namespace, so Namespace is empty and carries no meaning for it.
	ClusterScope bool
}

// TemplateStore is the WorkflowTemplate registry: a vN-versioned,
// content-deduped store of the child templates a decomposed compile emits. It is
// owner-scoped exactly like Store: an empty ownerID (GlobalOwner) is the
// single-owner / auth-off caller.
//
// It is a separate interface from Store so a runtime can offer the registry
// without every Store having to; both Memory and Postgres implement both.
type TemplateStore interface {
	// ResolveOrMint is the dedup + version choke point. If a template with the
	// same (ownerID, base, contentHash) already exists, its name and version are
	// returned and nothing is written. Otherwise a new version is minted
	// (version = max(version for owner,base) + 1, first is 1; name = base-vN), the
	// row is inserted, and that name/version returned. A UNIQUE-constraint race
	// (two callers minting the same body at once) is resolved by re-reading the
	// winner, so callers always converge on one name.
	ResolveOrMint(ownerID, base, contentHash string, body, inputSchema json.RawMessage) (name string, version int, err error)
	// GetTemplate returns a template body by minted name, owner-scoped.
	// ErrNotFound if absent.
	GetTemplate(ownerID, name string) (json.RawMessage, error)
	// GetTemplateRef is GetTemplate with the row's unique id, which names the
	// template where its name, unique only per owner, cannot.
	GetTemplateRef(ownerID, name string) (id string, body json.RawMessage, err error)
	// ListVersions returns every version of a base for the owner, ordered by
	// version ascending.
	ListVersions(ownerID, base string) ([]TemplateSummary, error)
	// ListVersionsForBases is ListVersions asked about a set of bases at once,
	// ordered by base then version ascending, so a caller holding a fixed list of
	// bases pays one round trip instead of one per base. A base with no versions
	// is absent. Empty bases -> nil.
	ListVersionsForBases(ownerID string, bases []string) ([]TemplateSummary, error)
	// RecordRefs replaces the reverse-index entries for a workflow: after the call
	// the workflow references exactly wftNames (duplicates collapsed).
	RecordRefs(workflowID, ownerID string, wftNames []string) error
	// UsedBy returns the ids of workflows that reference a WFT name, owner-scoped.
	UsedBy(ownerID, wftName string) ([]string, error)
	// ListReferencedTemplateNames returns the distinct WFT names the owner's workflows
	// reference: the whole reverse index, not one name's slice of it. The GC sweep
	// reads it once rather than calling UsedBy per install record. UsedBy stays for
	// the callers that want the ids. Owner-scoped and sorted, never nil.
	ListReferencedTemplateNames(ownerID string) ([]string, error)
	// UsedByBase returns the ids of workflows that reference any version of a base,
	// owner-scoped and sorted: the union UsedBy would produce over every version, in
	// a single query. It lets the workspace view aggregate usage per base without the
	// per-version fan-out. Never nil.
	UsedByBase(ownerID, base string) ([]string, error)
	// ListBases returns the distinct WFT base names the owner has at least one
	// version of, sorted. Backs the workspace view of all a user's templates.
	ListBases(ownerID string) ([]string, error)
	// ListBasesPaged returns a window of the owner's distinct base names, sorted,
	// bounding the workspace listing. limit/offset paginate; a
	// limit <= 0 applies a default page size and any limit is capped.
	ListBasesPaged(ownerID string, limit, offset int) ([]string, error)
	// SetVetted flips the vetted flag on one minted template version, owner-scoped.
	// ErrNotFound if the (owner, name) row does not exist.
	SetVetted(ownerID, name string, vetted bool) error
	// SetPublished flips the published flag on one minted template version,
	// owner-scoped. Published is author intent: it makes the
	// template referenceable in My Templates, and clearing it is "unpublish".
	// ErrNotFound if the (owner, name) row does not exist.
	SetPublished(ownerID, name string, published bool) error
	// SetVisibility sets the sharing scope of one minted WFT version, owner-scoped.
	// VisibilityPrivate is owner-only; VisibilityTeam lets
	// other members of the owning team reference it. ErrNotFound if the (owner,
	// name) row does not exist. The write path stays owner-exact; only reads widen.
	SetVisibility(ownerID, name, visibility string) error
	// ListTeamTemplates returns every team-visible (VisibilityTeam) WFT version
	// owned by any team in teamIDs, each tagged with its owning team. It backs the
	// shared "Team Templates" read: a caller passes the teams it belongs to and gets
	// back the versions teammates published team-visible. Empty teamIDs -> nil.
	ListTeamTemplates(teamIDs []string) ([]TeamTemplate, error)
	// GetTeamTemplate returns a team-visible WFT body by minted name owned by any
	// team in teamIDs. ErrNotFound if no such shared row exists. It is the shared
	// counterpart to GetTemplate for referencing a teammate's published WFT.
	GetTeamTemplate(name string, teamIDs []string) (json.RawMessage, error)
	// GetTeamTemplateRef is GetTeamTemplate with the id of the row whose body it returns.
	GetTeamTemplateRef(name string, teamIDs []string) (id string, body json.RawMessage, err error)
	// ListMarketplaceListings returns a bounded window of the marketplace listings
	// the viewer may see: the latest published version per (owner, base) at either
	// listing visibility and owned by one of viewerIDs, or at VisibilityOrganisation
	// and owned by one of orgTeamIDs. An unpublished row is nobody's listing, so
	// unpublish unlists. Each is tagged with its publishing team for attribution.
	// viewerIDs is the caller's own owner plus its teams, and orgTeamIDs every team
	// in an organisation with one of those, so another team's listings never
	// appear. Ordered by (owner, base) for a stable
	// gallery. limit/offset paginate; a limit <= 0 applies a default page size and any
	// limit is capped, so the gallery can never be an unbounded full scan.
	ListMarketplaceListings(viewerIDs, orgTeamIDs []string, limit, offset int) ([]MarketplaceListing, error)
	// GetMarketplaceTemplate returns the publishing owner, base, and body of a
	// marketplace listing by minted name, under the same scope rule as
	// ListMarketplaceListings. It backs install: the body is copied into the caller's
	// own registry, so a name the caller cannot see must be ErrNotFound here or the
	// scoping is a gallery filter and not a boundary. Ambiguous names (two teams
	// publishing the same base-vN) resolve to the lowest owner id deterministically.
	GetMarketplaceTemplate(name string, viewerIDs, orgTeamIDs []string) (owner, base string, body json.RawMessage, err error)
	// TemplateInstalled reports whether the WFT (wftName at contentHash) is already
	// recorded as applied to the cluster target (owner + argoInstanceID +
	// namespace). It is the idempotency check for the catalog deploy path:
	// a true result means the ApplyWorkflowTemplate enqueue
	// can be skipped.
	//
	// clusterScope selects the ClusterWorkflowTemplate keyspace, where namespace is
	// empty and means nothing. It is part of the key, not a variant of namespace: a
	// cluster-scoped install and a namespaced one of the same name are two different
	// objects on the cluster and must never answer each other's lookup.
	TemplateInstalled(ownerID, argoInstanceID, namespace, wftName, contentHash string, clusterScope bool) (bool, error)
	// RecordTemplateInstall records that the WFT (wftName at contentHash) has been
	// applied to the cluster target. Idempotent: re-recording the same key is a
	// no-op, so a repeated dispatch never errors on the duplicate. clusterScope is
	// keyed exactly as in TemplateInstalled.
	RecordTemplateInstall(ownerID, argoInstanceID, namespace, wftName, contentHash string, clusterScope bool) error
	// ListInstalledTemplates returns every install record for the owner, backing the
	// catalog GC sweep: the cluster WFTs dagweave has applied on
	// the owner's behalf and may need to clean up once no workflow references them.
	// Deterministic order.
	ListInstalledTemplates(ownerID string) ([]InstalledTemplate, error)
	// DeleteTemplateInstall removes one install record after its cluster WFT has been
	// GC'd (a DeleteResource enqueued to the connector). Idempotent: deleting an
	// absent key is a no-op. clusterScope is keyed exactly as in TemplateInstalled.
	DeleteTemplateInstall(ownerID, argoInstanceID, namespace, wftName, contentHash string, clusterScope bool) error
	// TemplateVetted reports whether a minted WFT name is protected from GC: the
	// owner's own version carries the vetted or published flag (an
	// author-published template is protected the same as a curated one), or a
	// global (GlobalOwner) catalog row of that name exists (catalog templates stay
	// resident). An absent name is false. Used by the GC sweep to never delete
	// protected WFTs.
	TemplateVetted(ownerID, name string) (bool, error)
	// ListTemplateRefs returns every registered template of every owner, for the pass
	// at server start that moves stored shares. Never for a request.
	ListTemplateRefs(ctx context.Context) ([]TemplateRef, error)
	// ListOwnerTemplateRefs returns every registered template of one owner.
	ListOwnerTemplateRefs(ctx context.Context, ownerID string) ([]TemplateRef, error)
	// WithTemplateShareLock runs fn while no other server on the same database can be
	// running its own. An error means fn did not run.
	WithTemplateShareLock(ctx context.Context, fn func()) error
}

// TemplateRef names one template row: its unique id, and the owner and name that locate it.
type TemplateRef struct {
	ID      string
	OwnerID string
	Name    string
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ TemplateStore = (*Memory)(nil)
	_ TemplateStore = (*Postgres)(nil)
)

// Memory is a concurrency-safe in-memory Store. It also implements TemplateStore
// (the WFT registry); those maps live alongside the workflow data under
// the same mutex.
type Memory struct {
	MemoryConnectorHealth

	// stopRequested is the run ids a stop or terminate was accepted for, guarded by mu.
	stopRequested map[string]bool

	mu      sync.RWMutex
	deleted map[string]deletedWorkflow
	// Run id and node id of every approval step already seen waiting.
	approvalAlerted map[string]bool
	data            map[string]record

	// templates holds registry rows keyed by (owner, name); refs is the reverse
	// index keyed by workflowID -> set of wft names, with refOwners recording the
	// owner of each workflow's ref set so UsedBy stays owner-scoped. Guarded by mu.
	templates map[templateKey]templateRow
	refs      map[string]map[string]bool
	refOwners map[string]string

	// installed records which WFT@content-hash has been applied to which cluster
	// target, the idempotency source of truth for the catalog deploy path.
	// Guarded by mu.
	installed map[installedKey]bool

	// connectors holds connector registrations keyed by id; runs holds dispatched
	// runs keyed by id; triggers holds trigger definitions keyed by id; sources
	// holds data-source registrations keyed by id. All are owner-scoped (no
	// GlobalOwner). Guarded by mu.
	connectors map[string]Connector
	runs       map[string]Run
	triggers   map[string]Trigger
	sources    map[string]Source
	// triggerLeases is ClaimCronFireAlone's lease, keyed by trigger id.
	triggerLeases map[string]time.Time
	// dispatchScopes holds the (connector, instance, namespace) targets a grant can name, keyed by id.
	dispatchScopes map[string]DispatchScope
	// githubInstallations holds the installation-to-team bindings, keyed by GitHub's installation id.
	githubInstallations map[int64]GitHubInstallation
	// saSpecs holds the reviewed run identities, keyed by id.
	saSpecs map[string]SASpec
	// ephemeralNamespaces is the ledger of namespaces dagweave asked a connector to create, keyed by id.
	ephemeralNamespaces map[string]EphemeralNamespace

	// audit is the append-only audit trail. Guarded by mu.
	audit []AuditEvent

	// Undelivered connector commands keyed by command id, with their enqueue order.
	commands   map[string]PendingCommand
	commandSeq int64
	// Connector replies parked for a waiter, keyed by command id.
	commandReplies map[string]commandReply
	// Connectors revoked here, for whichever replica holds their stream.
	connectorRevocations map[string]time.Time
	// Spent bearer-assertion jtis mapped to the instant they stop mattering.
	assertionJTIs map[string]time.Time
	// dagweave login flows in flight, keyed by the device code's hash; see device_auth.go.
	deviceAuths map[string]DeviceAuth
	// Spent signed-webhook nonces, mapped the same way; see webhook_nonce.go.
	webhookNonces map[string]time.Time
	// Live artifact capabilities keyed by the token's hash; see artifact_token.go.
	artifactTokens map[string]ArtifactToken
	// Replies held against the idempotency key the API write was claimed under.
	idempotentWrites map[idempotencyKey]IdempotentWrite

	// Per-team log ingest, keyed by team and month. Guarded by mu.
	logUsage map[logUsageKey]LogUsage

	// Git links keyed by workflow id; see git_link.go. Guarded by mu.
	gitLinks map[string]GitLink

	// Standing schedules dagweave applied, keyed by cluster object. Guarded by mu.
	schedules map[scheduleKey]InstalledSchedule

	// Run-status broadcast listeners, on their own lock so fan-out never blocks reads.
	runEventsMu       sync.Mutex
	runEventListeners map[chan RunEventNotice]struct{}

	// EnrollmentTokenTTL overrides DefaultEnrollmentTokenTTL for tokens this store mints; zero keeps the default.
	EnrollmentTokenTTL time.Duration
	// RequireOwner refuses a row with an empty owner. main sets it when auth is on.
	RequireOwner bool
}

func (m *Memory) requireOwner(owner string) error { return checkOwner(m.RequireOwner, owner) }

// templateKey identifies a registry row by its owner and minted name.
type templateKey struct {
	owner string
	name  string
}

// installedKey identifies one applied WFT on one cluster target: the idempotency
// key for the deploy path (owner + argo instance + namespace + name + content hash
// + cluster scope). clusterScope is its own field rather than a reserved namespace
// value so a ClusterWorkflowTemplate can never share a key with a namespaced
// WorkflowTemplate of the same name.
type installedKey struct {
	owner          string
	argoInstanceID string
	namespace      string
	wftName        string
	contentHash    string
	clusterScope   bool
}

// templateRow is one in-memory registry row.
type templateRow struct {
	id          string
	base        string
	version     int
	name        string
	contentHash string
	body        json.RawMessage
	inputSchema json.RawMessage
	vetted      bool
	published   bool
	visibility  string
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory {
	return &Memory{
		data:       map[string]record{},
		templates:  map[templateKey]templateRow{},
		refs:       map[string]map[string]bool{},
		refOwners:  map[string]string{},
		installed:  map[installedKey]bool{},
		connectors: map[string]Connector{},
		runs:       map[string]Run{},
		triggers:   map[string]Trigger{},
		sources:    map[string]Source{},

		triggerLeases: map[string]time.Time{},
		commands:      map[string]PendingCommand{},

		dispatchScopes:      map[string]DispatchScope{},
		githubInstallations: map[int64]GitHubInstallation{},
		saSpecs:             map[string]SASpec{},
		ephemeralNamespaces: map[string]EphemeralNamespace{},

		commandReplies:       map[string]commandReply{},
		connectorRevocations: map[string]time.Time{},
		assertionJTIs:        map[string]time.Time{},
		deleted:              map[string]deletedWorkflow{},
		deviceAuths:          map[string]DeviceAuth{},
		webhookNonces:        map[string]time.Time{},
		artifactTokens:       map[string]ArtifactToken{},
		idempotentWrites:     map[idempotencyKey]IdempotentWrite{},
		logUsage:             map[logUsageKey]LogUsage{},
		schedules:            map[scheduleKey]InstalledSchedule{},
		gitLinks:             map[string]GitLink{},
		runEventListeners:    map[chan RunEventNotice]struct{}{},
	}
}

// DeletedWorkflowNames implements Store.
func (m *Memory) DeletedWorkflowNames(_ context.Context, ownerID string) (map[string]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]string{}
	for id, d := range m.deleted {
		if d.owner == ownerID {
			out[id] = d.name
		}
	}
	return out, nil
}

// WorkflowNames implements Store.
func (m *Memory) WorkflowNames(_ context.Context, ownerID string) (map[string]string, error) {
	list, err := m.List(ownerID)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, sum := range list {
		out[sum.ID] = sum.Name
	}
	return out, nil
}

func (m *Memory) List(ownerID string) ([]Summary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Summary, 0, len(m.data))
	for id, r := range m.data {
		if r.owner == ownerID {
			n, kind := nodeCountAndKindFromIR(r.ir)
			s := Summary{
				ID:        id,
				Name:      listName(r.name, generateNameFromIR(r.ir)),
				Folder:    r.folder,
				Namespace: namespaceFromIR(r.ir),
				Labels:    append([]string(nil), r.labels...),
				NodeCount: n,
				Kind:      kind,
			}
			if !r.updatedAt.IsZero() {
				t := r.updatedAt
				s.UpdatedAt = &t
			}
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *Memory) Get(id, ownerID string) (json.RawMessage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.data[id]
	// Not-found is returned for someone else's workflow too, so ownership can't
	// be probed by id.
	if !ok || r.owner != ownerID {
		return nil, ErrNotFound
	}
	return r.ir, nil
}

func (m *Memory) Create(ir json.RawMessage, name, folder, ownerID string) (string, error) {
	if err := m.requireOwner(ownerID); err != nil {
		return "", err
	}
	id, err := newID()
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[id] = record{name: name, folder: folder, ir: ir, owner: ownerID, updatedAt: time.Now()}
	return id, nil
}

// Seed writes a row owned by GlobalOwner under a fixed id, like the bundled
// examples. Only tests use it.
func (m *Memory) Seed(id, name string, ir json.RawMessage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[id] = record{name: name, folder: "", ir: ir, owner: GlobalOwner}
}

func (m *Memory) Update(id, ownerID string, ir json.RawMessage, name, folder string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Exact-owner match only: globals (examples) are read-only to logged-in
	// users. With auth off the caller owns "" and so owns its own records.
	r, ok := m.data[id]
	if !ok || r.owner != ownerID {
		return ErrNotFound
	}
	// Labels are metadata managed separately from the IR (SetLabels), so an IR
	// update preserves them rather than clobbering them.
	m.data[id] = record{name: name, folder: folder, ir: ir, owner: r.owner, labels: r.labels, updatedAt: time.Now()}
	return nil
}

// SetLabels implements Store, replacing the workflow's labels wholesale.
func (m *Memory) SetLabels(id, ownerID string, labels []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.data[id]
	if !ok || r.owner != ownerID {
		return ErrNotFound
	}
	r.labels = normalizeLabels(labels)
	r.updatedAt = time.Now()
	m.data[id] = r
	return nil
}

func (m *Memory) Delete(id, ownerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Exact-owner match only, mirroring Update: globals (examples) are read-only
	// to logged-in users, and not-found doubles as not-yours.
	r, ok := m.data[id]
	if !ok || r.owner != ownerID {
		return ErrNotFound
	}
	for _, run := range m.runs {
		if run.OwnerID == ownerID && run.WorkflowID == id {
			m.deleted[id] = deletedWorkflow{owner: ownerID, name: listName(r.name, generateNameFromIR(r.ir))}
			break
		}
	}
	delete(m.data, id)
	delete(m.gitLinks, id)
	return nil
}

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ResolveOrMint implements TemplateStore. It dedups on (owner, base, contentHash)
// and otherwise mints the next version. The single mutex makes the check-then-
// insert atomic, so there is no race to re-read (the Postgres impl handles that);
// this mirrors that contract in memory.
func (m *Memory) ResolveOrMint(ownerID, base, contentHash string, body, inputSchema json.RawMessage) (string, int, error) {
	if err := m.requireOwner(ownerID); err != nil {
		return "", 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Dedup on (owner, base, contentHash) while tracking the max version so a miss
	// mints the next one. Rows are keyed by (owner, name), so filter on the key's
	// owner and the row's base.
	maxVersion := 0
	for k, row := range m.templates {
		if k.owner != ownerID || row.base != base {
			continue
		}
		if row.contentHash == contentHash {
			return row.name, row.version, nil
		}
		if row.version > maxVersion {
			maxVersion = row.version
		}
	}
	version := maxVersion + 1
	name := fmt.Sprintf("%s-v%d", base, version)
	id, err := newID()
	if err != nil {
		return "", 0, err
	}
	m.templates[templateKey{owner: ownerID, name: name}] = templateRow{
		id:          id,
		base:        base,
		version:     version,
		name:        name,
		contentHash: contentHash,
		body:        body,
		inputSchema: inputSchema,
		visibility:  VisibilityPrivate,
	}
	return name, version, nil
}

// GetTemplate implements TemplateStore.
func (m *Memory) GetTemplate(ownerID, name string) (json.RawMessage, error) {
	_, body, err := m.GetTemplateRef(ownerID, name)
	return body, err
}

// GetTemplateRef implements TemplateStore.
func (m *Memory) GetTemplateRef(ownerID, name string) (string, json.RawMessage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if row, ok := m.templates[templateKey{owner: ownerID, name: name}]; ok {
		return row.id, row.body, nil
	}
	return "", nil, ErrNotFound
}

// ListTemplateRefs implements TemplateStore.
func (m *Memory) ListTemplateRefs(_ context.Context) ([]TemplateRef, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]TemplateRef, 0, len(m.templates))
	for key, row := range m.templates {
		out = append(out, TemplateRef{ID: row.id, OwnerID: key.owner, Name: key.name})
	}
	return out, nil
}

// ListOwnerTemplateRefs implements TemplateStore.
func (m *Memory) ListOwnerTemplateRefs(_ context.Context, ownerID string) ([]TemplateRef, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []TemplateRef
	for key, row := range m.templates {
		if key.owner == ownerID {
			out = append(out, TemplateRef{ID: row.id, OwnerID: key.owner, Name: key.name})
		}
	}
	return out, nil
}

// WithTemplateShareLock implements TemplateStore. One process holds this store, so there is no other server to wait for.
func (m *Memory) WithTemplateShareLock(_ context.Context, fn func()) error {
	fn()
	return nil
}

// ListVersions implements TemplateStore, ordered by version ascending.
func (m *Memory) ListVersions(ownerID, base string) ([]TemplateSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []TemplateSummary
	for k, row := range m.templates {
		if k.owner != ownerID || row.base != base {
			continue
		}
		out = append(out, TemplateSummary{
			Name:        row.name,
			Base:        row.base,
			Version:     row.version,
			ContentHash: row.contentHash,
			Vetted:      row.vetted,
			Published:   row.published,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// ListVersionsForBases implements TemplateStore, ordered by base then version
// ascending.
func (m *Memory) ListVersionsForBases(ownerID string, bases []string) ([]TemplateSummary, error) {
	if len(bases) == 0 {
		return nil, nil
	}
	wanted := make(map[string]bool, len(bases))
	for _, b := range bases {
		wanted[b] = true
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []TemplateSummary
	for k, row := range m.templates {
		if k.owner != ownerID || !wanted[row.base] {
			continue
		}
		out = append(out, TemplateSummary{
			Name:        row.name,
			Base:        row.base,
			Version:     row.version,
			ContentHash: row.contentHash,
			Vetted:      row.vetted,
			Published:   row.published,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Base != out[j].Base {
			return out[i].Base < out[j].Base
		}
		return out[i].Version < out[j].Version
	})
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// RecordRefs implements TemplateStore, replacing the workflow's ref set wholesale.
// It is owner-scoped: a caller cannot replace (or clear) the ref set of a workflow
// id owned by someone else, mirroring the Postgres owner-scoped DELETE.
func (m *Memory) RecordRefs(workflowID, ownerID string, wftNames []string) error {
	if err := m.requireOwner(ownerID); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.refOwners[workflowID]; ok && existing != ownerID {
		return nil
	}
	set := make(map[string]bool, len(wftNames))
	for _, n := range wftNames {
		set[n] = true
	}
	if len(set) == 0 {
		delete(m.refs, workflowID)
		delete(m.refOwners, workflowID)
		return nil
	}
	m.refs[workflowID] = set
	m.refOwners[workflowID] = ownerID
	return nil
}

// UsedBy implements TemplateStore, returning referencing workflow ids sorted.
func (m *Memory) UsedBy(ownerID, wftName string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []string
	for wfID, set := range m.refs {
		if m.refOwners[wfID] != ownerID {
			continue
		}
		if set[wftName] {
			out = append(out, wfID)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ListReferencedTemplateNames implements TemplateStore off the same owner-scoped
// reverse index UsedBy reads, deduplicated across workflows.
func (m *Memory) ListReferencedTemplateNames(ownerID string) ([]string, error) {
	m.mu.RLock()
	seen := map[string]bool{}
	for wfID, set := range m.refs {
		if m.refOwners[wfID] != ownerID {
			continue
		}
		for name := range set {
			seen[name] = true
		}
	}
	m.mu.RUnlock()

	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

// defaultBasePageSize is the workspace listing's page size when none is requested;
// maxBasePageSize caps a requested page so the listing can never be unbounded.
const defaultBasePageSize = 100
const maxBasePageSize = 500

// normBasePage clamps a base-listing page window: a limit <= 0 becomes the default
// page size, any limit is capped at maxBasePageSize, and a negative offset becomes 0.
func normBasePage(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = defaultBasePageSize
	}
	if limit > maxBasePageSize {
		limit = maxBasePageSize
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// defaultMarketplacePageSize is the marketplace gallery's page size when none is
// requested; maxMarketplacePageSize caps a requested page so a viewer in many teams
// can never full-scan their marketplace WFTs.
const defaultMarketplacePageSize = 100
const maxMarketplacePageSize = 500

// normMarketplacePage clamps a marketplace-listing page window, mirroring
// normBasePage: a limit <= 0 becomes the default page size, any limit is capped at
// maxMarketplacePageSize, and a negative offset becomes 0.
func normMarketplacePage(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = defaultMarketplacePageSize
	}
	if limit > maxMarketplacePageSize {
		limit = maxMarketplacePageSize
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// UsedByBase implements TemplateStore, returning the ids of workflows referencing
// any version of a base (the union across versions), owner-scoped and sorted. Only
// refs whose wft_name is an existing version of the base count, matching the
// per-version UsedBy aggregation it replaces.
func (m *Memory) UsedByBase(ownerID, base string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	names := map[string]bool{}
	for k, row := range m.templates {
		if k.owner == ownerID && row.base == base {
			names[row.name] = true
		}
	}
	out := []string{}
	for wfID, set := range m.refs {
		if m.refOwners[wfID] != ownerID {
			continue
		}
		for n := range set {
			if names[n] {
				out = append(out, wfID)
				break
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// ListBases implements TemplateStore, returning the owner's distinct base names.
func (m *Memory) ListBases(ownerID string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := map[string]bool{}
	for k, row := range m.templates {
		if k.owner == ownerID {
			seen[row.base] = true
		}
	}
	out := make([]string, 0, len(seen))
	for b := range seen {
		out = append(out, b)
	}
	sort.Strings(out)
	return out, nil
}

// ListBasesPaged implements TemplateStore, returning a bounded window of the sorted
// base names.
func (m *Memory) ListBasesPaged(ownerID string, limit, offset int) ([]string, error) {
	all, err := m.ListBases(ownerID) // already sorted
	if err != nil {
		return nil, err
	}
	limit, offset = normBasePage(limit, offset)
	if offset >= len(all) {
		return []string{}, nil
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	return all[offset:end], nil
}

// SetVetted implements TemplateStore.
func (m *Memory) SetVetted(ownerID, name string, vetted bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := templateKey{owner: ownerID, name: name}
	row, ok := m.templates[key]
	if !ok {
		return ErrNotFound
	}
	row.vetted = vetted
	m.templates[key] = row
	return nil
}

// SetPublished implements TemplateStore, owner-scoped like SetVetted.
func (m *Memory) SetPublished(ownerID, name string, published bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := templateKey{owner: ownerID, name: name}
	row, ok := m.templates[key]
	if !ok {
		return ErrNotFound
	}
	row.published = published
	m.templates[key] = row
	return nil
}

// SetVisibility implements TemplateStore, owner-scoped like SetVetted.
func (m *Memory) SetVisibility(ownerID, name, visibility string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := templateKey{owner: ownerID, name: name}
	row, ok := m.templates[key]
	if !ok {
		return ErrNotFound
	}
	row.visibility = visibility
	m.templates[key] = row
	return nil
}

// ListTeamTemplates implements TeamStore: every team-visible version owned by any
// team in teamIDs, tagged with its owner. Ordered by (owner, base, version) so the
// shared view is stable.
func (m *Memory) ListTeamTemplates(teamIDs []string) ([]TeamTemplate, error) {
	if len(teamIDs) == 0 {
		return nil, nil
	}
	want := make(map[string]bool, len(teamIDs))
	for _, id := range teamIDs {
		want[id] = true
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []TeamTemplate
	for k, row := range m.templates {
		if row.visibility != VisibilityTeam || !want[k.owner] {
			continue
		}
		out = append(out, TeamTemplate{
			Owner: k.owner,
			TemplateSummary: TemplateSummary{
				Name:        row.name,
				Base:        row.base,
				Version:     row.version,
				ContentHash: row.contentHash,
				Vetted:      row.vetted,
				Published:   row.published,
			},
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Owner != out[j].Owner {
			return out[i].Owner < out[j].Owner
		}
		if out[i].Base != out[j].Base {
			return out[i].Base < out[j].Base
		}
		return out[i].Version < out[j].Version
	})
	return out, nil
}

// GetTeamTemplate implements TemplateStore: a team-visible body by minted name
// owned by any team in teamIDs. ErrNotFound if no shared row matches.
func (m *Memory) GetTeamTemplate(name string, teamIDs []string) (json.RawMessage, error) {
	_, body, err := m.GetTeamTemplateRef(name, teamIDs)
	return body, err
}

// GetTeamTemplateRef implements TemplateStore.
func (m *Memory) GetTeamTemplateRef(name string, teamIDs []string) (string, json.RawMessage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, owner := range teamIDs {
		if row, ok := m.templates[templateKey{owner: owner, name: name}]; ok && row.visibility == VisibilityTeam {
			return row.id, row.body, nil
		}
	}
	return "", nil, ErrNotFound
}

// listingVisibleTo reports whether a row is a listing viewers may see: published,
// at either listing visibility and owned by one of them, or at the organisation
// visibility and owned by a team in one of their organisations. Unpublish clears
// only the flag, leaving the scope it was published under intact for a
// re-publish, so the flag is what has to unlist it here.
func listingVisibleTo(published bool, visibility, owner string, viewers, orgTeams map[string]bool) bool {
	if !published {
		return false
	}
	switch visibility {
	case VisibilityMarketplace:
		return viewers[owner]
	case VisibilityOrganisation:
		return viewers[owner] || orgTeams[owner]
	}
	return false
}

// viewerSet indexes the owner ids a marketplace read is scoped to.
func viewerSet(viewerIDs []string) map[string]bool {
	set := make(map[string]bool, len(viewerIDs))
	for _, id := range viewerIDs {
		set[id] = true
	}
	return set
}

// ListMarketplaceListings implements TemplateStore: a bounded window of the latest
// version per (owner, base) viewerIDs may see, tagged with its owner, ordered
// (owner, base).
func (m *Memory) ListMarketplaceListings(viewerIDs, orgTeamIDs []string, limit, offset int) ([]MarketplaceListing, error) {
	viewers, orgTeams := viewerSet(viewerIDs), viewerSet(orgTeamIDs)
	m.mu.RLock()
	defer m.mu.RUnlock()
	// Collapse to the highest version per (owner, base); a marketplace lists the base,
	// not every historical version.
	type ob struct{ owner, base string }
	latest := map[ob]templateRow{}
	for k, row := range m.templates {
		if !listingVisibleTo(row.published, row.visibility, k.owner, viewers, orgTeams) {
			continue
		}
		key := ob{owner: k.owner, base: row.base}
		if cur, ok := latest[key]; !ok || row.version > cur.version {
			latest[key] = row
		}
	}
	out := make([]MarketplaceListing, 0, len(latest))
	for key, row := range latest {
		out = append(out, MarketplaceListing{
			Owner:      key.owner,
			Visibility: row.visibility,
			TemplateSummary: TemplateSummary{
				Name:        row.name,
				Base:        row.base,
				Version:     row.version,
				ContentHash: row.contentHash,
				Vetted:      row.vetted,
				Published:   row.published,
			},
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Owner != out[j].Owner {
			return out[i].Owner < out[j].Owner
		}
		return out[i].Base < out[j].Base
	})
	limit, offset = normMarketplacePage(limit, offset)
	if offset >= len(out) {
		return []MarketplaceListing{}, nil
	}
	end := offset + limit
	if end > len(out) {
		end = len(out)
	}
	return out[offset:end], nil
}

// GetMarketplaceTemplate implements TemplateStore: the owner, base, and body of a
// listing viewerIDs may see, by minted name, lowest owner id winning a name
// collision. ErrNotFound if no such row carries the name.
func (m *Memory) GetMarketplaceTemplate(name string, viewerIDs, orgTeamIDs []string) (string, string, json.RawMessage, error) {
	viewers, orgTeams := viewerSet(viewerIDs), viewerSet(orgTeamIDs)
	m.mu.RLock()
	defer m.mu.RUnlock()
	found := false
	var owner, base string
	var body json.RawMessage
	for k, row := range m.templates {
		if k.name != name || !listingVisibleTo(row.published, row.visibility, k.owner, viewers, orgTeams) {
			continue
		}
		if !found || k.owner < owner {
			found, owner, base, body = true, k.owner, row.base, row.body
		}
	}
	if !found {
		return "", "", nil, ErrNotFound
	}
	return owner, base, body, nil
}

// TemplateInstalled implements TemplateStore.
func (m *Memory) TemplateInstalled(ownerID, argoInstanceID, namespace, wftName, contentHash string, clusterScope bool) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.installed[installedKey{
		owner:          ownerID,
		argoInstanceID: argoInstanceID,
		namespace:      namespace,
		wftName:        wftName,
		contentHash:    contentHash,
		clusterScope:   clusterScope,
	}], nil
}

// RecordTemplateInstall implements TemplateStore. Idempotent: re-recording the
// same key is a no-op.
func (m *Memory) RecordTemplateInstall(ownerID, argoInstanceID, namespace, wftName, contentHash string, clusterScope bool) error {
	if err := m.requireOwner(ownerID); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.installed[installedKey{
		owner:          ownerID,
		argoInstanceID: argoInstanceID,
		namespace:      namespace,
		wftName:        wftName,
		contentHash:    contentHash,
		clusterScope:   clusterScope,
	}] = true
	return nil
}

// ListInstalledTemplates implements TemplateStore, owner-scoped, deterministically
// ordered so the GC sweep is stable.
func (m *Memory) ListInstalledTemplates(ownerID string) ([]InstalledTemplate, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []InstalledTemplate
	for k := range m.installed {
		if k.owner != ownerID {
			continue
		}
		out = append(out, InstalledTemplate{
			ArgoInstanceID: k.argoInstanceID,
			Namespace:      k.namespace,
			WFTName:        k.wftName,
			ContentHash:    k.contentHash,
			ClusterScope:   k.clusterScope,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ArgoInstanceID != out[j].ArgoInstanceID {
			return out[i].ArgoInstanceID < out[j].ArgoInstanceID
		}
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		if out[i].WFTName != out[j].WFTName {
			return out[i].WFTName < out[j].WFTName
		}
		if out[i].ContentHash != out[j].ContentHash {
			return out[i].ContentHash < out[j].ContentHash
		}
		return !out[i].ClusterScope && out[j].ClusterScope
	})
	return out, nil
}

// DeleteTemplateInstall implements TemplateStore. Idempotent: deleting an absent
// key is a no-op.
func (m *Memory) DeleteTemplateInstall(ownerID, argoInstanceID, namespace, wftName, contentHash string, clusterScope bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.installed, installedKey{
		owner:          ownerID,
		argoInstanceID: argoInstanceID,
		namespace:      namespace,
		wftName:        wftName,
		contentHash:    contentHash,
		clusterScope:   clusterScope,
	})
	return nil
}

// TemplateVetted implements TemplateStore. A global (GlobalOwner) catalog row of
// the name protects it regardless of the flag; otherwise the owner's own row's
// vetted flag decides. An absent name is false.
func (m *Memory) TemplateVetted(ownerID, name string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if ownerID != GlobalOwner {
		if _, ok := m.templates[templateKey{owner: GlobalOwner, name: name}]; ok {
			return true, nil
		}
	}
	if row, ok := m.templates[templateKey{owner: ownerID, name: name}]; ok {
		// Protected if curated (vetted) or author-published.
		return row.vetted || row.published, nil
	}
	return false, nil
}
