package store

import (
	"encoding/json"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

// Run is one dispatched workflow execution the connector drives against an Argo
// instance. dagweave assigns id/command_id at dispatch; the connector fills in
// the argo_* identity and status fields as the run progresses.
type Run struct {
	ID             string
	OwnerID        string
	ConnectorID    string
	WorkflowID     string
	TriggerID      string
	CommandID      string
	ArgoNamespace  string
	ArgoName       string
	ArgoUID        string
	ArgoInstanceID string
	TraceID        string // the trace Argo put the workflow's span in; empty until reported
	Phase          string
	Message        string
	Progress       string
	Nodes          json.RawMessage
	Artifacts      json.RawMessage
	Logs           json.RawMessage
	StartedAt      *time.Time
	FinishedAt     *time.Time
	CreatedAt      time.Time

	// Execution-UX fields. Source is how the run was fired (manual/cron/
	// webhook/api); ActorID is the user who fired a manual run and empty for
	// automated sources. Resources holds per-node requested-vs-actual samples the
	// connector fills later. RootCauseNode/RootCauseMessage denormalise the
	// first failed node once the run reaches a terminal FAILED/ERROR phase, so the
	// history list can render a failure without decoding the nodes JSON per row.
	Source           string
	ActorID          string
	Resources        json.RawMessage
	RootCauseNode    string
	RootCauseMessage string
	// AwaitingStep names the Suspend steps a live run waits at for an approval, joined by ", ",
	// and is empty otherwise. A step with a duration is not one. It is derived from Nodes
	// whenever a report lands, so the run list can say which runs need an approval without
	// decoding nodes JSON per row.
	AwaitingStep string
	// Decisions is the JSON list of RunDecision: who approved or rejected the run.
	Decisions json.RawMessage
	// StopRequested says a stop or terminate was accepted, and StoppedBy who asked (empty with auth off).
	StopRequested bool
	StoppedBy     string
	// Suspended says a suspend was accepted and no resume since. Read it through IsSuspended.
	Suspended bool
	// NodeStarts is every start reported for each node, kept by UpdateRunStatus.
	NodeStarts json.RawMessage

	// Params carries the runtime parameters (name->value) this run was dispatched
	// with, merged into the submitted Workflow's spec.arguments.parameters. It is
	// persisted so a re-run can reproduce the run with the same parameters without
	// the author re-entering them; nil/empty for a param-free run.
	Params json.RawMessage

	// InputArtifacts carries the files attached when this run was started, artifact
	// name -> the file's text, merged into the submitted Workflow's
	// spec.arguments.artifacts as Argo raw artifacts. Persisted for the same reasons
	// as Params: a queued run is released minutes later with no request behind it,
	// and a re-run reproduces the original without the author re-attaching anything.
	// Nil for a run with no upload. Kept apart from Params because a parameter is
	// echoed back on the run view and in the audit detail, and an uploaded file is not.
	InputArtifacts json.RawMessage

	// UploadArtifacts carries the attached files that could not ride the manifest
	// (binary, or bigger than spec.arguments.artifacts will carry), artifact name ->
	// the file's bytes. They are put into the user's own object store at dispatch and
	// the submitted Workflow reads the key. Unlike InputArtifacts these bytes are only
	// here because the store that will hold them is not chosen until the run goes out.
	// Nil for a run whose files rode the manifest.
	UploadArtifacts json.RawMessage

	// Manifest is the Workflow YAML this run was actually submitted with, byte for
	// byte, recorded by SetRunManifest once dispatchRun has finished rewriting it.
	// It is the only record of what a past run ran: workflows.ir is overwritten in
	// place on every edit, and the connector command carrying the manifest is
	// deleted on delivery. Empty when none was recorded, which the run diff must
	// treat as "cannot compare", never as "no change".
	Manifest string

	// IRHash is the content hash of the workflow IR this run was compiled from,
	// written in the same statement as Manifest so the two cannot disagree. It makes
	// "someone edited the workflow between these two runs" answerable: workflows.ir
	// is overwritten in place, and the manifest carries each run's own identity and
	// parameters, so neither can be compared run to run. Equal hashes mean the same
	// definition, different hashes mean it was edited, and empty means none was
	// recorded: uncomparable, never to be read as unchanged. Not backfilled, since
	// guessing that an old run used today's IR would be unsupportable.
	IRHash string

	// Test marks a "test with sample data" run. This bool, not the free-text Source,
	// excludes a test run from the health metrics (WorkflowMetrics/OwnerMetrics) and
	// hides it from the Executions history list by default. Source may still be
	// "test" for display, but only this bool governs metrics/history, so a test can
	// never skew real health.
	Test bool

	// Adopted marks a run dagweave never dispatched. The connector watches the whole
	// cluster, so it reports Workflows we hold no command for (CronWorkflow children,
	// `argo submit`, argo-events), and UpdateRunStatus records them instead of
	// dropping them. Such a run has no CommandID, no ActorID, no TriggerID and, until
	// the template correlation label exists, no WorkflowID; its owner is the reporting
	// connector's owner and nothing else. Like Test, this bool rather than the
	// free-text Source is the marker: adopted runs stay out of the health aggregates,
	// the ordinary history and the stuck-run sweep, so they add a population without
	// moving an existing number.
	Adopted bool

	// Archived marks an adopted run read out of Argo's workflow archive: its
	// Workflow may be gone from the cluster. It is never set on a dispatched run.
	Archived bool

	// ParentRunID is the run whose step started this one. Empty for a run no step started.
	ParentRunID string

	// StartFingerprint is the sha256 of what the run would have submitted, taken when
	// it was queued: the workflow graph and settings, any registry template it
	// references and its Git link. Release compares it with the same reading and
	// refuses the run if the workflow changed while it waited. Empty on a run that was
	// never queued and on one queued before this existed, which release refuses.
	StartFingerprint string

	// JustFailed is a transient signal, not a persisted column. UpdateRunStatus sets
	// it true on the returned run only when this patch was the first transition into
	// a terminal FAILED/ERROR phase (prior phase was non-terminal-failure). It lets
	// the connector path fire a run-failure notification exactly once; a redelivered
	// status for an already-failed run leaves it false. The value stored in the
	// backend is always false.
	JustFailed bool

	// JustAwaiting names the Suspend steps this patch was the first to find waiting for an
	// approval. Each step of a run is named once ever. Transient like JustFailed.
	JustAwaiting []string

	// JustTerminal is the same signal widened to every terminal phase, succeeded
	// included, and it is what a per-run namespace is deleted on. JustFailed cannot
	// serve: a run that succeeds has to have its namespace taken away just as much
	// as one that fails, and rather more often. Transient exactly like JustFailed.
	JustTerminal bool

	// JustOverturned is true when this patch replaced a terminal verdict with a
	// different phase. JustTerminal is false there, because the run was already
	// terminal: it is not arriving at its end, it is changing its answer, and the two
	// need different consequences. The check run on the commit has to be posted again
	// because it says the wrong thing now; the per-run namespace was taken away when
	// the run first ended and must not go a second time. Read off the same
	// overturnedMessage the repair uses, so there is one predicate rather than two.
	// Transient exactly like JustFailed.
	JustOverturned bool

	// JustUnfailed is the inverse of JustFailed: this patch moved the run off a
	// terminal FAILED/ERROR onto a phase that is not one. Somebody was emailed and
	// Slacked that this run failed, and nothing else in dagweave goes back to them. False
	// when the failure was a rejection, which alerted nobody.
	// Transient exactly like JustFailed.
	JustUnfailed bool

	// TeamIDs is the caller's team ids as they stood when the run was accepted. It
	// is for the queue: a held run is dispatched minutes later with no session
	// behind it, and resolving a team-visible WorkflowTemplate needs the same list
	// the request would have carried. Empty on every path that had no caller.
	TeamIDs []string

	// DispatchedAt is when the run was actually handed to a connector, which is
	// not CreatedAt once a run can wait in the queue first. The stuck-run sweep
	// ages a PENDING run from this, so a run that waited twenty minutes for a slot
	// is not reaped the instant it goes out. Nil on a run that has not been
	// dispatched, which falls back to CreatedAt.
	DispatchedAt *time.Time

	// Placement is the ranked list of clusters the submitter would rather this
	// run went to, and once it has gone, which of them took it and what the
	// higher choices were doing instead. Nil on a run submitted without a
	// ranking, which includes every trigger fire. See RunPlacement.
	Placement json.RawMessage

	// LocalOwnerUserID is the user whose own machine ran this, copied off a
	// kind=local connector when the row is written unless the caller set it;
	// empty for a team cluster.
	// Such a run is unmetered and seen only by that user until SharedAt is set.
	LocalOwnerUserID string
	SharedAt         *time.Time

	// TriggeredBy is who or what started the run, as the dispatch path saw it:
	// the principal the run stamp's dagweave.com/triggered-by keys are written
	// from. Kept on the row because a queued run is stamped at release, with no
	// request left to ask. Nil when none was recorded.
	TriggeredBy json.RawMessage

	// Annotations is the caller's own free-form annotations for this run, key ->
	// value, already checked against the reserved prefix and the limits. They go
	// onto the submitted Workflow beside the run stamp. Nil when none were sent.
	Annotations json.RawMessage

	// Outputs is the output parameters the connector last reported, the
	// workflow's own and each node's. Nil until a connector new enough to read
	// them reports some, and forever on a run an older connector served.
	Outputs json.RawMessage

	// GitSource is {repo, ref, path, sha} of the Git link the workflow had when the
	// run went out. Nil for a workflow not linked to Git.
	GitSource json.RawMessage
}

// localPrivate reports a run on somebody's machine that they have not shared.
// Team-wide figures leave it out whoever is asking.
func localPrivate(r Run) bool {
	return r.LocalOwnerUserID != "" && r.SharedAt == nil
}

// visibleTo reports whether viewerID may see r as far as machine ownership goes.
func visibleTo(r Run, viewerID string) bool {
	return !localPrivate(r) || r.LocalOwnerUserID == viewerID
}

// NodeWaitUnschedulable is the wait kind api/runs.go writes into Run.Nodes when
// the scheduler could not find a pod a node. Spelt once and shared, because a
// writer and a reader that disagree about it fail as a count of zero rather than
// as an error.
const NodeWaitUnschedulable = "unschedulable"

// RunTarget is one cluster a run can go to: the connector that reaches it, the
// Argo instance and the namespace. It is the unit a ranked preference is a list
// of, and the triple the dispatch path takes as three separate arguments.
type RunTarget struct {
	ConnectorID    string `json:"connectorId"`
	ArgoInstanceID string `json:"argoInstanceId,omitempty"`
	Namespace      string `json:"namespace"`
}

// RunPlacementSkip is a cluster the run was ranked against and did not go to,
// with the reason it could not take it at the moment the choice was made.
type RunPlacementSkip struct {
	RunTarget
	Reason string `json:"reason"`
	// PodWaitSeconds is the median a pod waited for a node here, and is set only
	// on a cluster passed over for a quicker one. Every other reason is a state
	// the reader can go and look at; being busier is a comparison against a
	// number nobody can see afterwards, so the number travels with it.
	//
	// Absent is unambiguous here, unlike on the picker: it means load did not
	// pass this cluster over, never that nobody measured it.
	PodWaitSeconds *int `json:"podWaitSeconds,omitempty"`
}

// RunPlacement is what the submitter asked for and what happened. Ranked is the
// preference, first choice first. Choice is the 1-based rank that actually took
// the run, 0 while it is still waiting. Skipped names every higher choice that
// was passed over and why: without it "why did this run on staging" has no
// answer, because the row alone only says staging.
//
// The ranking is a preference and never a constraint. A run whose every ranked
// cluster is unavailable stays queued rather than landing on one nobody named.
type RunPlacement struct {
	Ranked  []RunTarget        `json:"ranked,omitempty"`
	Choice  int                `json:"choice,omitempty"`
	Skipped []RunPlacementSkip `json:"skipped,omitempty"`
	// PodWaitSeconds is the chosen cluster's own median pod wait, set only when
	// that wait is why it was chosen over a higher-ranked cluster that could
	// have taken the run. The skip carries the number that lost, and this is the
	// one that won; either alone is half a comparison.
	PodWaitSeconds *int `json:"podWaitSeconds,omitempty"`
}

// RunDispatch is where a claimed run is going and the record of why that
// cluster. ClaimQueuedRun writes it in the same statement as the claim so the
// row can never be PENDING while still naming the cluster it is not going to.
type RunDispatch struct {
	ConnectorID    string
	ArgoInstanceID string
	Namespace      string
	Placement      json.RawMessage
}

// DecodePlacement reads a run's placement column. Unreadable JSON decodes to the
// zero value rather than an error: a run whose ranking we cannot parse still has
// to be viewable, and the zero value reads as "no ranking".
func DecodePlacement(raw json.RawMessage) RunPlacement {
	var p RunPlacement
	if len(raw) == 0 {
		return p
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return RunPlacement{}
	}
	return p
}

// PhaseQueued is the phase of a run dagweave is holding: accepted, recorded, and
// not sent anywhere. It is the first phase dagweave invents rather than copies
// off a cluster, so it is the one phase whose runs have no Workflow object, no
// Argo identity and no command behind them. Everything that reads a run has to
// survive that.
const PhaseQueued = "QUEUED"

// PhaseSuperseded is the end of a run a newer push to the same branch replaced
// before any step started. Like QUEUED it is dagweave's own word, not Argo's, and
// it is terminal: not a failure, so no failure count or notice includes it. A
// report from the cluster about the run afterwards changes neither phase nor
// message.
const PhaseSuperseded = "SUPERSEDED"

// SupersededMessage is the message a superseded run carries.
func SupersededMessage(byRunID string) string { return "superseded by " + byRunID }

// supersedable is the phases a run can be superseded from. FAILED and ERROR are in
// because stopping a pending Workflow makes Argo report it failed, and that report
// can land before the supersede does.
func supersedable(phase string) bool {
	switch strings.ToUpper(phase) {
	case "", "PENDING", "FAILED", "ERROR":
		return true
	}
	return false
}

// isQueued reports whether a run is still waiting at dagweave.
func isQueued(phase string) bool {
	return strings.EqualFold(phase, PhaseQueued)
}

// RunStatusUpdate is a patch applied to an existing run by UpdateRunStatus. The
// run is matched by CommandID when set, otherwise by ArgoUID: the first status
// report matches the command dagweave dispatched (and may bind the argo_uid),
// while later reports from the Argo watch key on argo_uid. Empty scalar fields
// and nil JSON/timestamps leave the stored value unchanged (patch semantics).
//
// One patch is not additive: a Phase that moves the run off a terminal phase takes
// the message, the finish time and the denormalised root cause of that phase with
// it, since all three describe an ending that has just been contradicted. Whatever
// this patch carries of its own is then applied over the cleared row, so a report
// with a real message or a real finish time still wins. See overturnedMessage.
type RunStatusUpdate struct {
	// OwnerID and ConnectorID scope the match to the reporting connector's owner
	// and its own connector_id. UpdateRunStatus only patches a run whose owner_id
	// and connector_id both equal these, so a connector can never patch another
	// owner's (or another connector's) run. Set by ReportStatus from the
	// authenticated connector identity, never from the wire message.
	OwnerID     string
	ConnectorID string

	CommandID string
	ArgoUID   string

	Phase    string
	Message  string
	Progress string

	// Argo identity a first (command-keyed) report can bind onto the run.
	SetArgoUID       string
	SetArgoName      string
	SetArgoNamespace string
	SetArgoInstance  string
	TraceID          string

	Nodes      json.RawMessage
	Artifacts  json.RawMessage
	Logs       json.RawMessage
	Outputs    json.RawMessage
	StartedAt  *time.Time
	FinishedAt *time.Time

	// Adopt turns a miss into a new adopted run instead of ErrNotFound. The caller
	// sets it only for an update carrying no CommandID and a non-empty ArgoUID: a
	// command id we do not recognise is a stale dispatch rather than a foreign run,
	// and an update with no Argo identity correlates to nothing at all. The store
	// inserts the bare identity and then applies this same patch to it, so an adopted
	// run earns JustFailed/JustTerminal on its first terminal report exactly as a
	// dispatched one does, which makes the failure email fire for a run nobody
	// started here.
	Adopt bool

	// Archived marks the adopted run an Adopt creates as read from the archive, and
	// dates it by StartedAt so the list sorts it where it ran, not where it was read.
	Archived bool

	// ParentArgoUID is the Argo uid of the Workflow that owns this one. The store
	// does not read it: ReportStatus links the run to that parent after the patch.
	ParentArgoUID string
}

// RunFilter narrows the global runs lists the way the Runs screen does. The zero
// value narrows nothing.
type RunFilter struct {
	// Phase is a phaseFilterMatches filter.
	Phase string
	// ConnectorID keeps only the runs one cluster or machine served.
	ConnectorID string
	// WorkflowID keeps only one workflow's runs.
	WorkflowID string
	// Since drops runs created before it. The zero time drops nothing.
	Since time.Time
	// Until drops runs created at or after it. The zero time drops nothing.
	Until time.Time
	// Namespace keeps only runs on that Argo namespace.
	Namespace string
	// NamePrefix keeps only runs whose Argo workflow name starts with it.
	NamePrefix string
	// Archived is "only" for archived runs, "none" for everything else, and empty for both.
	Archived string
}

func (f RunFilter) matches(r Run) bool {
	return phaseFilterMatches(r, f.Phase) &&
		(f.ConnectorID == "" || r.ConnectorID == f.ConnectorID) &&
		(f.WorkflowID == "" || r.WorkflowID == f.WorkflowID) &&
		(f.Namespace == "" || r.ArgoNamespace == f.Namespace) &&
		strings.HasPrefix(r.ArgoName, f.NamePrefix) &&
		(f.Archived == "" || (f.Archived == "only") == r.Archived) &&
		!r.CreatedAt.Before(f.Since) &&
		(f.Until.IsZero() || r.CreatedAt.Before(f.Until))
}

// RunLocation is one place an owner's runs sit and the state they sit there in:
// the cluster target, the phase, and whether dagweave dispatched the run at all.
// It is not a run: there is no id here and no way back to one. The template GC
// asks "is anything still live on this target", and these four scalars are the
// whole of its answer.
//
// A thousand runs on one namespace are a handful of these: the set is sized by
// the owner's clusters and phases, not by how long they have been running
// workflows.
type RunLocation struct {
	ArgoInstanceID string
	ArgoNamespace  string
	Phase          string
	Adopted        bool
}

// RunStore persists dispatched runs, owner-scoped. A run is created at dispatch
// and its status updated as the connector reports progress.
type RunStore interface {
	// CreateRun inserts a run and returns its id. A blank r.ID is allocated; a
	// zero r.CreatedAt is set to now.
	CreateRun(r Run) (string, error)
	// GetRun returns a run by id, owner-scoped. ErrNotFound if absent or not owned.
	GetRun(id, ownerID string) (Run, error)
	// GetRunForNodeLogs returns a run by id, owner-scoped, with Nodes and Logs cut
	// down to the entries that name nodeID: one node's status and one node's log
	// pointer, or an empty list where the run has no entry for it. Every other
	// column is the one GetRun returns, and ErrNotFound means the same thing.
	//
	// The run it returns is not the run. Nodes is not the run's node list and Logs
	// is not the run's pointer list, and nothing in the type says so, so a caller
	// that counts nodes, reads a second node, renders a step list, or writes any of
	// it back is silently wrong. It is for the one log-read handler, where both log
	// sources between them read one node's phase and one node's pointer and nothing
	// else off those two columns. Everything else wants GetRun.
	GetRunForNodeLogs(id, ownerID, nodeID string) (Run, error)
	// ListRuns returns the owner's runs, newest first. Unbounded, and it carries the
	// same scalars-only row the paged lists do, and is reserved for callers that genuinely
	// need every run rather than a window of them. No production caller does today;
	// ask a narrower question if you can, because this one is a table scan whose
	// answer grows forever. The user-facing global Executions list must use
	// ListRunsPaged instead.
	ListRuns(ownerID string) ([]Run, error)
	// RunWorkflowIDs is run id -> workflow id for those of ids that owner has, in one read.
	RunWorkflowIDs(ownerID string, ids []string) (map[string]string, error)
	// ListRunLocations returns the distinct (instance, namespace, phase, adopted)
	// combinations across the owner's runs, ordered bytewise on those four by the
	// store rather than by the database. It is the question the template GC was
	// asking ListRuns, with none of the rows: duplicates are collapsed before the
	// wire, so the result is sized by the owner's clusters and phases rather than
	// by the length of their history.
	//
	// The filtering stays with the caller. Terminality is api's
	// isTerminalRunPhase and there is one of it; a WHERE clause here would be a
	// second definition in SQL and a third in Memory.
	ListRunLocations(ownerID string) ([]RunLocation, error)
	// ListRunsPaged returns a window of the owner's runs, newest first, backing the
	// global Executions list. limit/offset paginate; a limit <= 0
	// applies a default page size and any limit is capped at maxRunPageSize, so a
	// caller can never request an unbounded window. includeTest false (the default)
	// hides test runs so they don't clutter the real run history.
	// Adopted runs are never here: they have no workflow and nobody asked for them,
	// so they get their own list behind their own gate (ListAdoptedRuns).
	// A row carries the scalars only. Nodes, artifacts, logs, resources, params,
	// input_artifacts, manifest and placement come back nil: no list renders them,
	// and 200 rows of them is megabytes.
	// A run on somebody's machine is here only for viewerID when it is theirs,
	// and for everyone once shared.
	ListRunsPaged(ownerID, viewerID string, limit, offset int, includeTest bool, f RunFilter) ([]Run, error)
	// ListAdoptedRuns returns a window of the owner's adopted runs (the ones
	// dagweave never dispatched), newest first, restricted to
	// runs reported by one of connectorIDs. An empty connectorIDs returns no
	// cluster's runs: the caller resolves which clusters the reader may see, and
	// "no clusters" is a real answer rather than a missing filter. limit/offset paginate on the same
	// clamp as ListRunsPaged, and a row carries the same columns.
	//
	// A run from somebody's machine ignores connectorIDs: it is here for viewerID
	// when it is theirs and for everyone once shared, and for nobody else, admins
	// included.
	ListAdoptedRuns(ownerID, viewerID string, connectorIDs []string, limit, offset int, f RunFilter) ([]Run, error)
	// SetRunParent records which run's step started this one. ErrNotFound when the
	// run is not the owner's. The caller has already checked the parent is too.
	SetRunParent(id, ownerID, parentID string) error
	// LinkRunParentByArgoUID makes id a child of the run the same connector reports
	// as Argo workflow parentArgoUID. It leaves a run that already has a parent, and
	// does nothing when no such run exists yet.
	LinkRunParentByArgoUID(id, ownerID, connectorID, parentArgoUID string) error
	// ListChildRuns returns the owner's runs started by parentID, oldest first, in
	// list-row form. A run on somebody's machine is here only for viewerID when it
	// is theirs, and for everyone once shared.
	ListChildRuns(ownerID, viewerID, parentID string) ([]Run, error)
	// ShareRun sets or, with a nil at, clears when a machine's run was shared
	// with the team. Only userID's own machine runs match; anything else is
	// ErrNotFound.
	ShareRun(id, ownerID, userID string, at *time.Time) (Run, error)
	// ListRunsByWorkflow returns one workflow's runs for an owner, newest first,
	// backing the per-workflow Executions history. A non-empty phase filters
	// to that phase (case-insensitive). A non-zero since drops runs created before
	// it, so the caller pages over the window it is summarising rather than over
	// every run and throwing the rest away; the zero time is no bound at all.
	// limit/offset paginate on the same clamp as ListRunsPaged, and a row carries
	// the same columns. includeTest false (the default) hides test runs.
	// Adopted runs linked to the workflow are included only when reported by one of
	// adoptedFrom, the connectors the caller may read adopted runs from.
	ListRunsByWorkflow(ownerID, workflowID, phase string, includeTest bool, since time.Time, limit, offset int, adoptedFrom []string) ([]Run, error)
	// WorkflowMetrics aggregates one workflow's runs created at or after since into
	// the health/trend numbers behind GET /api/workflows/{id}/metrics. Test
	// runs (r.Test) are excluded so testing never skews a workflow's real health.
	// Queued runs land in Queued and in nothing else.
	WorkflowMetrics(ownerID, workflowID string, since time.Time) (RunMetrics, error)
	// OwnerMetrics aggregates all of one owner's runs created at or after since into
	// the same health/trend numbers as WorkflowMetrics, but across every workflow,
	// backing the global GET /api/metrics view. Owner-scoped, never cross-team.
	// Test runs (r.Test) are excluded, like WorkflowMetrics.
	OwnerMetrics(ownerID string, since time.Time) (RunMetrics, error)
	// WorkflowsHealth aggregates the owner's runs created at or after since into one
	// row per workflow, backing the global Executions view's per-workflow health
	// table. mid splits the window for the trend counts: a run created at or after
	// it lands in the recent half. Workflows with no runs in the window are absent
	// (the caller knows the full workflow list and fills them in). Test runs are
	// excluded, like the other two aggregates. Ordered by workflow id.
	//
	// A queued run lands in Queued and in nothing else, so a workflow whose window
	// holds only queued runs is present with zeros and that one count.
	WorkflowsHealth(ownerID string, since, mid time.Time) ([]WorkflowHealth, error)
	// WorkflowsRunSeries lays the owner's runs on a fixed grid of `count` buckets of
	// width `bucket` starting at since, one series per workflow: the time dimension
	// WorkflowsHealth flattens away. It counts the same population as WorkflowsHealth
	// over the same since (test and adopted runs excluded), so a workflow's buckets
	// sum to its Total there and the strip cannot contradict the count beside it.
	// Bucket i covers [since+i*bucket, since+(i+1)*bucket); a run created at or after
	// the end of the last bucket lands in it rather than being dropped, because the
	// window's end is the caller's clock and a run can beat it. Workflows with no runs
	// in the window are absent, like WorkflowsHealth. Ordered by workflow id.
	WorkflowsRunSeries(ownerID string, since time.Time, bucket time.Duration, count int) ([]WorkflowRunSeries, error)
	// AnalysisRuns returns the owner's finished-or-running runs created at or after
	// since, newest first and at most limit of them, each with its node list and none
	// of the other heavy columns. It is the population WorkflowsHealth counts (test,
	// adopted, queued and private-local runs excluded), so the analysis page and the
	// Runs table cannot describe two different sets of runs. The caller asks for
	// limit+1 to learn whether the window held more.
	AnalysisRuns(ownerID string, since time.Time, limit int) ([]Run, error)
	// PreviousSuccess returns the newest succeeded non-test run of this workflow that ran strictly
	// before `before`, owner-scoped. Runs are ordered by RunTime (StartedAt, else
	// CreatedAt), so an archived run read back later does not sort as the newest.
	// ErrNotFound means we hold no earlier success for the workflow. It is an
	// answer, not a failure.
	PreviousSuccess(ownerID, workflowID string, before time.Time) (Run, error)
	// UpdateRunStatus applies a patch to the run matched by command_id or argo_uid,
	// denormalises the root cause on a terminal FAILED/ERROR phase, and returns the
	// updated run so the caller can fan it out to live subscribers. ErrNotFound if
	// no run matches and u.Adopt is unset; with u.Adopt the miss creates an adopted
	// run and the patch lands on that instead.
	UpdateRunStatus(u RunStatusUpdate) (Run, error)
	// SetRunManifest records the manifest a run was submitted with and the content
	// hash of the IR it was compiled from, owner-scoped. Separate from CreateRun
	// because the run id has to exist before the identity and namespace named in the
	// manifest can be provisioned: the final bytes are only settled after the row is
	// written. One call for both so a run can never hold a manifest without the hash
	// of what produced it. ErrNotFound if no run matches.
	SetRunManifest(id, ownerID, manifest, irHash string) error
	// StuckPendingRuns returns every run across all owners still at PENDING that
	// was dispatched at or before `before`. It does not filter on an ack, so a
	// run queued behind a cluster-side lock comes back here too; the reaper reads
	// argo_uid to tell an acked run from an abandoned one. It is unscoped because
	// the background run reaper sweeps all teams, and backs the stuck-run timeout
	// that transitions abandoned PENDING runs to FAILED so they surface and fire the
	// failure notification instead of hanging silently. Adopted runs are excluded:
	// nothing was dispatched to be abandoned, and a pending cluster Workflow is the
	// cluster's business, not evidence of a dead connector.
	//
	// The age is measured from DispatchedAt, falling back to CreatedAt when it is
	// unset. A run that waited in the queue was created long before it was sent, and
	// ageing it from creation would fail it for being slow to get a slot.
	StuckPendingRuns(before time.Time) ([]Run, error)
	// ListQueuedRuns returns every run held at PhaseQueued across all owners,
	// oldest first. Unscoped like StuckPendingRuns because the release sweep serves
	// every team, and re-read in full on every sweep rather than mirrored in
	// memory, which is what makes the queue survive a restart: the order runs go out
	// in is a property of the rows, not of the process that happens to be up.
	//
	// Oldest first is FIFO, which is the ordering weighted fair share replaces.
	// This is the only place the order is decided.
	ListQueuedRuns() ([]Run, error)
	// CountUnschedulableRunsOnCluster returns how many live runs on one Argo
	// instance are holding at least one pod the Kubernetes scheduler has refused
	// to place. It is the only load signal dagweave has.
	//
	// Unschedulable arrives per node on every status update and is Argo's copy of
	// the scheduler's own verdict, so this measures what an allocatable number
	// could only estimate. It is present tense: the connector drops the wait as
	// soon as the pod is scheduled, and terminal runs are excluded so a run that
	// died unschedulable stops blaming the cluster once it is over.
	//
	// It counts runs, not pods, and takes no ownerID: a node that will not take
	// somebody else's pod will not take yours, and scoping this per owner would
	// rebuild the confusion between a team's allowance and a cluster's capacity.
	CountUnschedulableRunsOnCluster(connectorID, argoInstanceID string) (int, error)
	// ClusterPodWait reports how long pods waited for a node on one Argo instance,
	// over runs created since a cutoff. The count above only fires on a cluster
	// already in trouble; this is the number that separates two clusters where
	// nothing is wrong.
	//
	// Past tense, unlike the count above. A wait can only be measured once the
	// container has started, so this reads waits that ended, on finished runs as
	// readily as live ones. That gives an idle cluster an answer at all, and is why
	// the caller passes the cutoff rather than the store picking one.
	//
	// No ownerID, for the reason CountUnschedulableRunsOnCluster has none: the
	// queue a neighbour's pod sat in is the queue yours will sit in.
	ClusterPodWait(connectorID, argoInstanceID string, since time.Time) (ClusterPodWait, error)
	// LastRankedTargets returns the cluster ranking off the owner's most recent
	// run that carried one, or nil when no run of theirs ever has. It is the
	// default the picker opens on, so a team that ranked three clusters yesterday
	// is not asked to rank them again today.
	LastRankedTargets(ownerID string) ([]RunTarget, error)
	// ClaimQueuedRun moves one queued run to PENDING, stamping the command id it
	// will be dispatched under, the time it went out and the cluster it is going
	// to, and returns the claimed row. It is a compare-and-swap on the phase: a
	// run another instance already claimed, or that was cancelled between the
	// sweep and here, returns ErrNotFound rather than being dispatched twice.
	//
	// The target rides along because a ranked run's cluster is chosen at release,
	// not at submit: it is whichever of the ranked choices could take it at the
	// moment a slot freed, and recording that in a second statement would leave a
	// window where the row names the wrong one.
	ClaimQueuedRun(id, ownerID, commandID string, at time.Time, to RunDispatch) (Run, error)
	// DeleteQueuedRun removes a run that is still queued, owner-scoped, and reports
	// ErrNotFound for anything else. It is how a queued run is cancelled: the run
	// has no Workflow object, no command and no cluster contact, so there is nothing
	// to terminate and nothing that executed to keep a record of. Who
	// cancelled it is the audit log's business.
	DeleteQueuedRun(id, ownerID string) error
	// SupersedeRun ends a run that has not started as superseded by byRunID, and
	// reports ErrNotFound when the run is gone or is no longer in a phase it can be
	// superseded from. The phase predicate is the gate, as it is for DeleteQueuedRun.
	SupersedeRun(id, ownerID, byRunID string, at time.Time) (Run, error)
	// LiveTriggerRuns is a trigger's unfinished runs, queued included, oldest first.
	LiveTriggerRuns(ownerID, triggerID string) ([]Run, error)
	// LiveWorkflowRuns is a workflow's unfinished runs, queued included, oldest first.
	LiveWorkflowRuns(ownerID, workflowID string) ([]Run, error)
	// LatestTriggerRuns maps each of triggerIDs that has fired a run to the id of
	// its newest one, so the triggers list can open it.
	LatestTriggerRuns(ownerID string, triggerIDs []string) (map[string]string, error)
}

// Both backends implement it, asserted here so a signature drift is a compile error rather than a wiring-time surprise.
var (
	_ RunStore = (*Memory)(nil)
	_ RunStore = (*Postgres)(nil)
)

// RunMetrics is the aggregate health/trend view of one workflow's runs over a
// window. Runtime percentiles are over succeeded runs with both timestamps
// set; SuccessRate is succeeded over all terminal runs. It is returned straight to
// the metrics endpoint, hence the JSON tags.
type RunMetrics struct {
	Total     int `json:"total"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Errored   int `json:"errored"`
	// Running and NeedsApproval are counted as on WorkflowHealth.
	Running       int `json:"running"`
	NeedsApproval int `json:"needsApproval"`
	// Queued is the runs still waiting at dagweave. It is not part of Total, for
	// the reason spelled out on WorkflowHealth.Queued.
	Queued        int     `json:"queued"`
	SuccessRate   float64 `json:"successRate"`
	RuntimeAvgSec float64 `json:"runtimeAvgSec"`
	RuntimeP50Sec float64 `json:"runtimeP50Sec"`
	RuntimeP95Sec float64 `json:"runtimeP95Sec"`
	// RuntimeSamples is how many runs the three figures above were taken over, so
	// a caller can name the population instead of implying it is every run.
	RuntimeSamples       int              `json:"runtimeSamples"`
	FailedRuntimeP50Sec  float64          `json:"failedRuntimeP50Sec"`
	FailedRuntimeSamples int              `json:"failedRuntimeSamples"`
	Daily                []RunDayBucket   `json:"daily"`
	Sources              []RunSourceCount `json:"sources"`
}

// WorkflowHealth is one workflow's health over a window: the row the global
// Executions view ranks by. Every number is taken over this workflow's own runs
// and never blended with another's, because a percentile mixing a 41-minute
// warehouse load with a 90-second export describes neither of them.
type WorkflowHealth struct {
	WorkflowID string `json:"workflowId"`
	Total      int    `json:"total"`
	Succeeded  int    `json:"succeeded"`
	Failed     int    `json:"failed"`
	Errored    int    `json:"errored"`
	// Running counts the runs still in flight, meaning any non-terminal phase,
	// less the ones in NeedsApproval.
	Running int `json:"running"`
	// NeedsApproval is the runs in flight that wait at a Suspend step for an approval.
	NeedsApproval int `json:"needsApproval"`
	// Queued is the runs waiting at dagweave, and it is not part of Total or of
	// any figure above. The drill-down under the row lists them because they
	// exist; the aggregates cannot hold them because a run that has been sent
	// nowhere has no outcome and no duration. The row publishes both numbers so
	// that opening it cannot produce a longer list than the total beside it with
	// nothing on screen to say why.
	Queued        int     `json:"queued"`
	SuccessRate   float64 `json:"successRate"`
	RuntimeP50Sec float64 `json:"runtimeP50Sec"`
	RuntimeP95Sec float64 `json:"runtimeP95Sec"`
	// RuntimeSamples is how many runs the percentiles were taken over. Read it
	// before printing RuntimeP95Sec: over a handful of values percentile_cont
	// interpolates between the top two, so the answer is the slowest run wearing
	// a percentile's name.
	RuntimeSamples int `json:"runtimeSamples"`
	// How long the failures ran before failing, kept apart from the percentiles
	// above rather than folded into them or dropped. A timing regression surfaces
	// as timeouts first and timeouts are failures, so the runs that got slower are
	// the ones RuntimeP95Sec drops: without this the screen cannot tell a workflow
	// whose failures die in 8 seconds from one whose failures time out at 40
	// minutes. Median and not a p95, because over a handful of failures the 95th
	// percentile is the slowest failure under another name.
	FailedRuntimeP50Sec  float64 `json:"failedRuntimeP50Sec"`
	FailedRuntimeSamples int     `json:"failedRuntimeSamples"`
	// The window cut in half, terminal runs only, so a caller can answer "is it
	// getting worse". The store counts; the caller picks the threshold and the
	// wording.
	RecentTerminal int        `json:"recentTerminal"`
	RecentFailed   int        `json:"recentFailed"`
	PriorTerminal  int        `json:"priorTerminal"`
	PriorFailed    int        `json:"priorFailed"`
	LastRunAt      *time.Time `json:"lastRunAt,omitempty"`
}

// RunBucket is one slice of the window in WorkflowsRunSeries: how many runs were
// created inside it and how they ended. Counts, not a rate: the row's strip draws
// no magnitude off these, but it needs the numbers to say what a mark stands for.
type RunBucket struct {
	Total  int `json:"total"`
	Failed int `json:"failed"`
	// Running is the runs in the bucket that have not finished, so a bucket whose
	// runs are all still going is not drawn as one that ran clean.
	Running int `json:"running"`
}

// WorkflowRunSeries is one workflow's runs over the window's buckets. Buckets is
// dense and always the length the caller asked for, so a quiet stretch is a run of
// empty buckets rather than a gap the caller has to reconstruct from indices.
type WorkflowRunSeries struct {
	WorkflowID string      `json:"workflowId"`
	Buckets    []RunBucket `json:"buckets"`
}

// RunDayBucket is one day's run and failure count in the runs-over-time series.
type RunDayBucket struct {
	Day      time.Time `json:"day"`
	Count    int       `json:"count"`
	Failures int       `json:"failures"`
}

// RunSourceCount is one trigger-source's run count in the source breakdown.
type RunSourceCount struct {
	Source string `json:"source"`
	Count  int    `json:"count"`
}

// defaultRunPageSize caps an unbounded per-workflow listing page.
const defaultRunPageSize = 50

// maxRunPageSize is the hard ceiling on a single run-listing page, so a caller
// cannot request an unbounded window even by passing a huge limit.
const maxRunPageSize = 200

// normRunPage clamps a run-listing page window: a limit <= 0 becomes the default
// page size, any limit is capped at maxRunPageSize, and a negative offset becomes 0.
func normRunPage(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = defaultRunPageSize
	}
	if limit > maxRunPageSize {
		limit = maxRunPageSize
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// RunSourceTest is the Source value a "test with sample data" run records for
// display/provenance. It is not the marker the metrics or history queries filter
// on; that is the first-class Run.Test bool. A test executes for real against the
// cluster but is excluded from the health metrics, so it must not skew a
// workflow's real success rate / percentiles. Test runs are also hidden from the
// Executions history list by default (includeTest opts them back in).
const RunSourceTest = "test"

// isTerminalFailure reports whether a phase string is a terminal failure
// (FAILED/ERROR), case-insensitively, for root-cause denormalisation and the
// failed-run metric.
func isTerminalFailure(phase string) bool {
	return strings.EqualFold(phase, "FAILED") || strings.EqualFold(phase, "ERROR")
}

// isTerminalPhase reports whether a run has finished, however it finished. It
// backs Run.JustTerminal, which is what a per-run namespace is deleted on: the
// namespace has to go when the run ends, and most runs end by succeeding.
func isTerminalPhase(phase string) bool {
	return isTerminalFailure(phase) || strings.EqualFold(phase, "SUCCEEDED") || strings.EqualFold(phase, PhaseSuperseded)
}

// overturnedMessage is what a run's message becomes when a later report moves it
// off a terminal phase, and is empty for every patch that is not that: a blank
// prior phase, a phase that was never terminal, and a redelivery of the same one.
// Both stores use the emptiness as the flag as well as the wording.
//
// A terminal phase brings a message and a finish time with it, and both stop being
// true once the phase they belong to is replaced. For example, the stuck-run reaper
// fails an unacknowledged run and stamps "no response from the connector" and a
// finish; a connector that comes back and reports the same run corrects the phase
// alone, which would leave a green run saying its connector never answered and a
// finish stamped before its own start.
//
// The row says so rather than falling silent, because nothing else in dagweave
// records that a verdict was reversed: the audit trail holds run.cancel and
// workflow.run and no status transition at all.
func overturnedMessage(prevPhase, newPhase string) string {
	if newPhase == "" || !isTerminalPhase(prevPhase) || strings.EqualFold(prevPhase, newPhase) {
		return ""
	}
	return overturnNote + strings.ToUpper(prevPhase) + " verdict on this run"
}

// overturnNote opens every string overturnedMessage builds, and is how a later patch
// tells dagweave's own note about the row apart from a status copied off a cluster.
// endsWithoutSaying leaves the note alone for that reason: it is kept for the
// rest of the run's life.
const overturnNote = "a later report replaced an earlier "

// endsWithoutSaying reports whether a patch ends a run and brings no account of its
// own. What is left on the row was written for a phase the run has since left, so it
// describes a state that is over, and nothing else ever takes it off.
//
// A run queued behind a cluster mutex carries Argo's lock notice, so a PENDING row
// says why it is waiting instead of looking stalled. Keeping it during the wait is
// right. Keeping it afterwards is the defect: a succeeded run would go on claiming
// to be waiting for a lock, and since the message is what failureDetail carries, a
// run that queued and then failed for a reason of its own could alert with the lock
// notice as the reason.
//
// Only the first arrival at a terminal phase qualifies, which keeps this from being
// an unconditional wipe: a redelivered FAILED carries no message either and must not
// erase the one the first FAILED brought. A patch with no phase at all clears
// nothing.
//
// It does not ride the overturn trigger. That one is a terminal phase replaced by a
// different phase, and widening it would re-fire the per-run namespace release, which
// already has its own flag. The two cannot both hold for one patch: this needs a prior
// phase that was not terminal, and that one needs a prior phase that was.
func endsWithoutSaying(prevPhase, newPhase, patchMessage string) bool {
	return patchMessage == "" && isTerminalPhase(newPhase) && !isTerminalPhase(prevPhase)
}

// phaseFilterMatches reports whether a run's phase satisfies a run-list phase
// filter. The special filter "failed" (case-insensitive) matches both terminal-
// failure phases (FAILED and ERROR), so the Executions "Failed" tab surfaces an
// errored run too, and "running" matches PENDING as well as RUNNING, less the runs
// waiting for approval, as the Running count does; any other non-empty filter is an
// exact case-insensitive phase match. "approval" matches a run that waits at a Suspend
// step for an approval, which "running" leaves out. "rejected" matches a run someone
// rejected, which "failed" leaves out. An empty filter matches every run.
func phaseFilterMatches(r Run, filter string) bool {
	runPhase := r.Phase
	if filter == "" {
		return true
	}
	if strings.EqualFold(filter, "failed") {
		return isTerminalFailure(runPhase) && r.Rejection() == nil
	}
	if strings.EqualFold(filter, "rejected") {
		return r.Rejection() != nil
	}
	if strings.EqualFold(filter, "running") {
		return (strings.EqualFold(runPhase, "RUNNING") || strings.EqualFold(runPhase, "PENDING")) && r.Waiting() == ""
	}
	if strings.EqualFold(filter, "approval") {
		return r.Waiting() != ""
	}
	return strings.EqualFold(runPhase, filter)
}

// awaitingFromNodes names the Suspend steps a run is paused at: nodes of type Suspend
// that are RUNNING and have no duration, joined by ", ". A run that is not RUNNING or
// PENDING returns "", so a terminal run with a stale RUNNING node never reads as
// waiting. A suspend with a duration only waits on its timer; a connector too old to
// send one leaves it reading as an approval.
func awaitingFromNodes(phase string, nodes json.RawMessage) string {
	var names []string
	for _, step := range awaitingSteps(phase, nodes) {
		names = append(names, step.name)
	}
	return strings.Join(names, ", ")
}

type awaitingStep struct {
	id, name  string
	startedAt time.Time
}

// awaitingSteps is awaitingFromNodes with each step's node id beside its name.
func awaitingSteps(phase string, nodes json.RawMessage) []awaitingStep {
	if len(nodes) == 0 || !(strings.EqualFold(phase, "RUNNING") || strings.EqualFold(phase, "PENDING")) {
		return nil
	}
	var ns []struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Phase string `json:"phase"`
		Type  string `json:"type"`
		// Not parsed: it can be a parameter, and any text means a timer.
		SuspendDuration string    `json:"suspendDuration"`
		StartedAt       time.Time `json:"startedAt"`
	}
	if json.Unmarshal(nodes, &ns) != nil {
		return nil
	}
	var steps []awaitingStep
	for _, n := range ns {
		if n.Type == "Suspend" && n.SuspendDuration == "" && strings.EqualFold(n.Phase, "RUNNING") {
			steps = append(steps, awaitingStep{n.ID, nodeLabel(n.Name, n.ID), n.StartedAt})
		}
	}
	return steps
}

// rootCauseFromNodes returns the name and message of the first failed node in a
// run's nodes JSON, used to denormalise the root cause onto a terminal failure. It
// tolerates any non-array shape by returning empties.
func rootCauseFromNodes(nodes json.RawMessage) (node, message string) {
	if len(nodes) == 0 {
		return "", ""
	}
	var ns []struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Phase   string `json:"phase"`
		Message string `json:"message"`
	}
	if json.Unmarshal(nodes, &ns) != nil {
		return "", ""
	}
	// A failed node that says nothing is usually propagation rather than a cause:
	// the workflow's own root node fails because a child did, and carries no
	// message, while the step that actually broke carries "main: Error (exit code
	// 2)". So the node that explains itself wins, and array order only breaks a tie.
	first := -1
	for i, n := range ns {
		if !isTerminalFailure(n.Phase) {
			continue
		}
		if first < 0 {
			first = i
		}
		if strings.TrimSpace(n.Message) != "" {
			return nodeLabel(n.Name, n.ID), n.Message
		}
	}
	if first >= 0 {
		return nodeLabel(ns[first].Name, ns[first].ID), ns[first].Message
	}
	return "", ""
}

// nodeLabel is what a reader should see for a node: its name, or its id when the
// name never arrived.
func nodeLabel(name, id string) string {
	if name == "" {
		return id
	}
	return name
}

// runSeconds is a run's wall time, and whether it has one at all: a run can reach
// any phase without timestamps, and a duration needs both ends.
func runSeconds(r Run) (float64, bool) {
	if r.StartedAt == nil || r.FinishedAt == nil {
		return 0, false
	}
	return r.FinishedAt.Sub(*r.StartedAt).Seconds(), true
}

// percentileCont computes the linear-interpolated percentile of sorted values,
// matching Postgres percentile_cont so the Memory and Postgres metrics agree. p is
// in [0,1]; an empty slice yields 0.
func percentileCont(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return sorted[0]
	}
	rank := p * float64(n-1)
	lo := int(math.Floor(rank))
	hi := int(math.Ceil(rank))
	if lo == hi {
		return sorted[lo]
	}
	frac := rank - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

// --- Memory implementation ---

func (m *Memory) CreateRun(r Run) (string, error) {
	if err := m.requireOwner(r.OwnerID); err != nil {
		return "", err
	}
	if r.ID == "" {
		id, err := newID()
		if err != nil {
			return "", err
		}
		r.ID = id
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.LocalOwnerUserID == "" {
		r.LocalOwnerUserID = m.localOwnerLocked(r.ConnectorID)
	}
	m.runs[r.ID] = r
	return r.ID, nil
}

// localOwnerLocked is the owner of connectorID when it is somebody's machine. Callers hold m.mu.
func (m *Memory) localOwnerLocked(connectorID string) string {
	if c, ok := m.connectors[connectorID]; ok && c.Kind == ConnectorKindLocal {
		return c.OwnerUserID
	}
	return ""
}

func (m *Memory) SetRunManifest(id, ownerID, manifest, irHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok || r.OwnerID != ownerID {
		return ErrNotFound
	}
	r.Manifest, r.IRHash = manifest, irHash
	m.runs[id] = r
	return nil
}

func (m *Memory) GetRun(id, ownerID string) (Run, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.runs[id]
	if !ok || r.OwnerID != ownerID {
		return Run{}, ErrNotFound
	}
	return r, nil
}

func (m *Memory) GetRunForNodeLogs(id, ownerID, nodeID string) (Run, error) {
	r, err := m.GetRun(id, ownerID)
	if err != nil {
		return Run{}, err
	}
	return runNodeLogRow(r, nodeID), nil
}

func (m *Memory) ListRuns(ownerID string) ([]Run, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Run{}
	for _, r := range m.runs {
		if r.OwnerID == ownerID {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return runListRows(out), nil
}

// The dedupe Postgres does with DISTINCT.
func (m *Memory) ListRunLocations(ownerID string) ([]RunLocation, error) {
	m.mu.RLock()
	seen := map[RunLocation]bool{}
	for _, r := range m.runs {
		if r.OwnerID != ownerID {
			continue
		}
		seen[RunLocation{
			ArgoInstanceID: r.ArgoInstanceID,
			ArgoNamespace:  r.ArgoNamespace,
			Phase:          r.Phase,
			Adopted:        r.Adopted,
		}] = true
	}
	m.mu.RUnlock()

	out := make([]RunLocation, 0, len(seen))
	for l := range seen {
		out = append(out, l)
	}
	sortRunLocations(out)
	return out, nil
}

// Both stores order the set here rather than one of them doing it in SQL. A phase
// is whatever the connector reported, `Running` and `RUNNING` are two of them, and
// Go compares those two bytewise while a database compares them however its
// collation says. Sorting the (small, already deduplicated) result in one place
// means the two stores cannot answer in different orders.
func sortRunLocations(ls []RunLocation) {
	sort.Slice(ls, func(i, j int) bool {
		a, b := ls[i], ls[j]
		if a.ArgoInstanceID != b.ArgoInstanceID {
			return a.ArgoInstanceID < b.ArgoInstanceID
		}
		if a.ArgoNamespace != b.ArgoNamespace {
			return a.ArgoNamespace < b.ArgoNamespace
		}
		if a.Phase != b.Phase {
			return a.Phase < b.Phase
		}
		return !a.Adopted && b.Adopted
	})
}

func (m *Memory) ListRunsPaged(ownerID, viewerID string, limit, offset int, includeTest bool, f RunFilter) ([]Run, error) {
	all, err := m.ListRuns(ownerID) // already newest-first
	if err != nil {
		return nil, err
	}
	// Test runs are out by default; adopted runs are never in this list at all.
	kept := all[:0]
	for _, r := range all {
		if r.Adopted || (!includeTest && r.Test) || !visibleTo(r, viewerID) || !f.matches(r) {
			continue
		}
		kept = append(kept, r)
	}
	all = kept
	limit, offset = normRunPage(limit, offset)
	if offset >= len(all) {
		return []Run{}, nil
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	return runListRows(all[offset:end]), nil
}

func (m *Memory) ListAdoptedRuns(ownerID, viewerID string, connectorIDs []string, limit, offset int, f RunFilter) ([]Run, error) {
	visible := map[string]bool{}
	for _, id := range connectorIDs {
		visible[id] = true
	}
	m.mu.RLock()
	out := []Run{}
	for _, r := range m.runs {
		if r.Adopted && r.OwnerID == ownerID && adoptedVisible(r, viewerID, visible) && f.matches(r) {
			out = append(out, r)
		}
	}
	m.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	limit, offset = normRunPage(limit, offset)
	if offset >= len(out) {
		return []Run{}, nil
	}
	end := offset + limit
	if end > len(out) {
		end = len(out)
	}
	return runListRows(out[offset:end]), nil
}

// adoptedVisible is ListAdoptedRuns' row filter: a machine's runs go by who owns
// them and whether they were shared, a cluster's by the connectors the caller may read.
func adoptedVisible(r Run, viewerID string, connectors map[string]bool) bool {
	if r.LocalOwnerUserID != "" {
		return visibleTo(r, viewerID)
	}
	return connectors[r.ConnectorID]
}

func (m *Memory) ShareRun(id, ownerID, userID string, at *time.Time) (Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok || r.OwnerID != ownerID || r.LocalOwnerUserID == "" || r.LocalOwnerUserID != userID {
		return Run{}, ErrNotFound
	}
	r.SharedAt = at
	m.runs[id] = r
	return r, nil
}

func (m *Memory) ListRunsByWorkflow(ownerID, workflowID, phase string, includeTest bool, since time.Time, limit, offset int, adoptedFrom []string) ([]Run, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Run{}
	for _, r := range m.runs {
		if r.OwnerID != ownerID || r.WorkflowID != workflowID || localPrivate(r) {
			continue
		}
		if r.Adopted && (r.LocalOwnerUserID != "" || !slices.Contains(adoptedFrom, r.ConnectorID)) {
			continue
		}
		if !includeTest && r.Test {
			continue
		}
		// The zero time is before every run, so an unset bound drops nothing.
		if r.CreatedAt.Before(since) {
			continue
		}
		if !phaseFilterMatches(r, phase) {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	limit, offset = normRunPage(limit, offset)
	if offset >= len(out) {
		return []Run{}, nil
	}
	end := offset + limit
	if end > len(out) {
		end = len(out)
	}
	return runListRows(out[offset:end]), nil
}

func (m *Memory) WorkflowMetrics(ownerID, workflowID string, since time.Time) (RunMetrics, error) {
	m.mu.RLock()
	rows := []Run{}
	queued := 0
	for _, r := range m.runs {
		if r.OwnerID != ownerID || r.WorkflowID != workflowID || !listed(r) || r.CreatedAt.Before(since) {
			continue
		}
		if isQueued(r.Phase) {
			queued++
			continue
		}
		rows = append(rows, r)
	}
	m.mu.RUnlock()
	met := computeRunMetrics(rows)
	met.Queued = queued
	return met, nil
}

func (m *Memory) OwnerMetrics(ownerID string, since time.Time) (RunMetrics, error) {
	m.mu.RLock()
	rows := []Run{}
	queued := 0
	for _, r := range m.runs {
		if r.OwnerID != ownerID || !listed(r) || r.CreatedAt.Before(since) {
			continue
		}
		if isQueued(r.Phase) {
			queued++
			continue
		}
		rows = append(rows, r)
	}
	m.mu.RUnlock()
	met := computeRunMetrics(rows)
	met.Queued = queued
	return met, nil
}

func (m *Memory) WorkflowsHealth(ownerID string, since, mid time.Time) ([]WorkflowHealth, error) {
	m.mu.RLock()
	byWorkflow := map[string][]Run{}
	queued := map[string]int{}
	for _, r := range m.runs {
		if r.OwnerID != ownerID || !listed(r) || r.CreatedAt.Before(since) {
			continue
		}
		if isQueued(r.Phase) {
			queued[r.WorkflowID]++
			// A workflow whose window holds nothing else still needs the row to hang this on.
			if _, ok := byWorkflow[r.WorkflowID]; !ok {
				byWorkflow[r.WorkflowID] = nil
			}
			continue
		}
		byWorkflow[r.WorkflowID] = append(byWorkflow[r.WorkflowID], r)
	}
	m.mu.RUnlock()

	out := make([]WorkflowHealth, 0, len(byWorkflow))
	for id, rows := range byWorkflow {
		h := computeWorkflowHealth(id, rows, mid)
		h.Queued = queued[id]
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WorkflowID < out[j].WorkflowID })
	return out, nil
}

func (m *Memory) WorkflowsRunSeries(ownerID string, since time.Time, bucket time.Duration, count int) ([]WorkflowRunSeries, error) {
	if count <= 0 || bucket <= 0 {
		return []WorkflowRunSeries{}, nil
	}
	m.mu.RLock()
	series := map[string][]RunBucket{}
	for _, r := range m.runs {
		// Exactly WorkflowsHealth's exclusions; drift and the strip stops describing the count beside it.
		if r.OwnerID != ownerID || !aggregated(r) || r.CreatedAt.Before(since) {
			continue
		}
		buckets, ok := series[r.WorkflowID]
		if !ok {
			buckets = make([]RunBucket, count)
			series[r.WorkflowID] = buckets
		}
		i := int(r.CreatedAt.Sub(since) / bucket)
		if i >= count {
			i = count - 1
		}
		buckets[i].Total++
		switch {
		case isTerminalFailure(r.Phase) && r.Rejection() == nil:
			buckets[i].Failed++
		case !isTerminalPhase(r.Phase):
			buckets[i].Running++
		}
	}
	m.mu.RUnlock()

	out := make([]WorkflowRunSeries, 0, len(series))
	for id, buckets := range series {
		out = append(out, WorkflowRunSeries{WorkflowID: id, Buckets: buckets})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WorkflowID < out[j].WorkflowID })
	return out, nil
}

// RunTime is when a run happened: when it started, else when it was recorded. An archived
// run is written back long after it ran, so its CreatedAt says nothing about its place in
// the workflow's history.
func RunTime(r Run) time.Time {
	if r.StartedAt != nil {
		return *r.StartedAt
	}
	return r.CreatedAt
}

func (m *Memory) PreviousSuccess(ownerID, workflowID string, before time.Time) (Run, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var best Run
	found := false
	for _, r := range m.runs {
		// What a failed run is compared with has to be one that worked.
		if r.OwnerID != ownerID || r.WorkflowID != workflowID || r.Test || r.Adopted || !strings.EqualFold(r.Phase, "SUCCEEDED") || localPrivate(r) {
			continue
		}
		if !RunTime(r).Before(before) {
			continue
		}
		if !found || RunTime(r).After(RunTime(best)) {
			best, found = r, true
		}
	}
	if !found {
		return Run{}, ErrNotFound
	}
	return best, nil
}

// aggregated reports whether a run belongs in the health and metrics population,
// which is the runs that actually executed. A test run skews a workflow's real
// numbers, an adopted run was never ours to measure, and a queued run has not run
// at all: it has no outcome to succeed or fail with, so counting it can only move
// a rate for a reason that has nothing to do with the workflow. A run released
// from the queue re-enters on its own CreatedAt, so nothing is counted twice.
//
// The queued ones are not thrown away, they go to WorkflowHealth.Queued, because
// the drill-down list under the row does show them. See `listed`.
func aggregated(r Run) bool {
	return !r.Test && !r.Adopted && !isQueued(r.Phase) && !localPrivate(r)
}

// listed reports whether a run can appear in the drill-down under a health row,
// which is ListRunsByWorkflow's population: aggregated's runs plus the queued ones
// it drops. Every run this admits has to end up in one of the two counts the row
// publishes, or the list and the total contradict each other on screen.
func listed(r Run) bool {
	return !r.Test && !r.Adopted && !localPrivate(r)
}

// computeWorkflowHealth is the Go aggregation the Memory store uses and the
// Postgres GROUP BY mirrors, so the two backends answer alike.
func computeWorkflowHealth(workflowID string, rows []Run, mid time.Time) WorkflowHealth {
	h := WorkflowHealth{WorkflowID: workflowID, Total: len(rows)}
	durations := []float64{}
	failedDurations := []float64{}
	for _, r := range rows {
		terminal := true
		sec, timed := runSeconds(r)
		switch {
		case r.Rejection() != nil && isTerminalFailure(r.Phase):
		case strings.EqualFold(r.Phase, "SUCCEEDED"):
			h.Succeeded++
			if timed {
				durations = append(durations, sec)
			}
		case strings.EqualFold(r.Phase, "FAILED"):
			h.Failed++
			if timed {
				failedDurations = append(failedDurations, sec)
			}
		case strings.EqualFold(r.Phase, "ERROR"):
			h.Errored++
			if timed {
				failedDurations = append(failedDurations, sec)
			}
		default:
			if r.Waiting() != "" {
				h.NeedsApproval++
			} else {
				h.Running++
			}
			terminal = false
		}
		if terminal && r.Rejection() == nil {
			switch {
			case r.CreatedAt.Before(mid):
				h.PriorTerminal++
				if isTerminalFailure(r.Phase) {
					h.PriorFailed++
				}
			default:
				h.RecentTerminal++
				if isTerminalFailure(r.Phase) {
					h.RecentFailed++
				}
			}
		}
		if h.LastRunAt == nil || r.CreatedAt.After(*h.LastRunAt) {
			at := r.CreatedAt
			h.LastRunAt = &at
		}
	}
	if terminal := h.Succeeded + h.Failed + h.Errored; terminal > 0 {
		h.SuccessRate = float64(h.Succeeded) / float64(terminal)
	}
	h.RuntimeSamples = len(durations)
	if len(durations) > 0 {
		sort.Float64s(durations)
		h.RuntimeP50Sec = percentileCont(durations, 0.5)
		h.RuntimeP95Sec = percentileCont(durations, 0.95)
	}
	h.FailedRuntimeSamples = len(failedDurations)
	if len(failedDurations) > 0 {
		sort.Float64s(failedDurations)
		h.FailedRuntimeP50Sec = percentileCont(failedDurations, 0.5)
	}
	return h
}

// computeRunMetrics is the Go aggregation shared by the Memory store (and the
// reference the Postgres query mirrors): counts by terminal phase, success rate,
// runtime avg/p50/p95 over successes, daily buckets, and a source breakdown.
func computeRunMetrics(rows []Run) RunMetrics {
	var m RunMetrics
	m.Total = len(rows)
	durations := []float64{}
	failedDurations := []float64{}
	daily := map[time.Time]*RunDayBucket{}
	sources := map[string]int{}
	for _, r := range rows {
		sec, timed := runSeconds(r)
		switch {
		case r.Rejection() != nil:
		case strings.EqualFold(r.Phase, "SUCCEEDED"):
			m.Succeeded++
			if timed {
				durations = append(durations, sec)
			}
		case strings.EqualFold(r.Phase, "FAILED"):
			m.Failed++
			if timed {
				failedDurations = append(failedDurations, sec)
			}
		case strings.EqualFold(r.Phase, "ERROR"):
			m.Errored++
			if timed {
				failedDurations = append(failedDurations, sec)
			}
		}

		switch {
		case isTerminalPhase(r.Phase):
		case r.Waiting() != "":
			m.NeedsApproval++
		default:
			m.Running++
		}

		day := r.CreatedAt.UTC().Truncate(24 * time.Hour)
		b := daily[day]
		if b == nil {
			b = &RunDayBucket{Day: day}
			daily[day] = b
		}
		b.Count++
		if isTerminalFailure(r.Phase) && r.Rejection() == nil {
			b.Failures++
		}

		sources[r.Source]++
	}

	if terminal := m.Succeeded + m.Failed + m.Errored; terminal > 0 {
		m.SuccessRate = float64(m.Succeeded) / float64(terminal)
	}
	m.RuntimeSamples = len(durations)
	if len(durations) > 0 {
		sum := 0.0
		for _, d := range durations {
			sum += d
		}
		m.RuntimeAvgSec = sum / float64(len(durations))
		sort.Float64s(durations)
		m.RuntimeP50Sec = percentileCont(durations, 0.5)
		m.RuntimeP95Sec = percentileCont(durations, 0.95)
	}
	m.FailedRuntimeSamples = len(failedDurations)
	if len(failedDurations) > 0 {
		sort.Float64s(failedDurations)
		m.FailedRuntimeP50Sec = percentileCont(failedDurations, 0.5)
	}

	m.Daily = make([]RunDayBucket, 0, len(daily))
	for _, b := range daily {
		m.Daily = append(m.Daily, *b)
	}
	sort.Slice(m.Daily, func(i, j int) bool { return m.Daily[i].Day.Before(m.Daily[j].Day) })

	m.Sources = make([]RunSourceCount, 0, len(sources))
	for src, n := range sources {
		m.Sources = append(m.Sources, RunSourceCount{Source: src, Count: n})
	}
	sort.Slice(m.Sources, func(i, j int) bool { return m.Sources[i].Source < m.Sources[j].Source })
	return m
}

func (m *Memory) StuckPendingRuns(before time.Time) ([]Run, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Run{}
	for _, r := range m.runs {
		if r.Adopted {
			continue
		}
		if strings.EqualFold(r.Phase, "PENDING") && !dispatchedAt(r).After(before) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// dispatchedAt is when a run was handed to a connector: DispatchedAt when the
// row has one, its creation otherwise. The Postgres side spells this COALESCE.
func dispatchedAt(r Run) time.Time {
	if r.DispatchedAt != nil {
		return *r.DispatchedAt
	}
	return r.CreatedAt
}

func (m *Memory) ListQueuedRuns() ([]Run, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Run{}
	for _, r := range m.runs {
		if isQueued(r.Phase) {
			out = append(out, r)
		}
	}
	// Ties break on id so two runs recorded in the same instant still have an order.
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (m *Memory) LatestTriggerRuns(ownerID string, triggerIDs []string) (map[string]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	newest := map[string]Run{}
	for _, r := range m.runs {
		if r.OwnerID != ownerID || r.TriggerID == "" || !slices.Contains(triggerIDs, r.TriggerID) {
			continue
		}
		if cur, ok := newest[r.TriggerID]; !ok || r.CreatedAt.After(cur.CreatedAt) {
			newest[r.TriggerID] = r
		}
	}
	out := make(map[string]string, len(newest))
	for id, r := range newest {
		out[id] = r.ID
	}
	return out, nil
}

func (m *Memory) LiveTriggerRuns(ownerID, triggerID string) ([]Run, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Run{}
	for _, r := range m.runs {
		if r.OwnerID == ownerID && triggerID != "" && r.TriggerID == triggerID && !isTerminalPhase(r.Phase) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *Memory) LiveWorkflowRuns(ownerID, workflowID string) ([]Run, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Run{}
	for _, r := range m.runs {
		if r.OwnerID == ownerID && workflowID != "" && r.WorkflowID == workflowID && !isTerminalPhase(r.Phase) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *Memory) CountUnschedulableRunsOnCluster(connectorID, argoInstanceID string) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, r := range m.runs {
		if r.ConnectorID != connectorID || isQueued(r.Phase) || isTerminalPhase(r.Phase) {
			continue
		}
		if argoInstanceID != "" && r.ArgoInstanceID != argoInstanceID {
			continue
		}
		if hasUnschedulableNode(r.Nodes) {
			n++
		}
	}
	return n, nil
}

// waitingNodes is the sliver of the nodes blob this package reads. api/runs.go
// owns the full shape (runNode, runNodeWait) and store must not import it, so the
// two agree by the json tags alone; TestPickerCountsClustersThatCannotGetANode is
// what fails if either side renames one.
type waitingNodes []struct {
	Wait *struct {
		Kind string `json:"kind"`
	} `json:"wait"`
}

// hasUnschedulableNode reports whether any node of a run is waiting for a node
// the scheduler could not find. Unparseable JSON counts as no: a blob we cannot
// read is not evidence of anything, and the Postgres side's containment test
// silently agrees.
func hasUnschedulableNode(nodes json.RawMessage) bool {
	var ns waitingNodes
	if err := json.Unmarshal(nodes, &ns); err != nil {
		return false
	}
	for _, n := range ns {
		if n.Wait != nil && n.Wait.Kind == NodeWaitUnschedulable {
			return true
		}
	}
	return false
}

func (m *Memory) LastRankedTargets(ownerID string) ([]RunTarget, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var newest Run
	var found bool
	for _, r := range m.runs {
		if r.OwnerID != ownerID || len(DecodePlacement(r.Placement).Ranked) == 0 {
			continue
		}
		if !found || r.CreatedAt.After(newest.CreatedAt) {
			newest, found = r, true
		}
	}
	if !found {
		return nil, nil
	}
	return DecodePlacement(newest.Placement).Ranked, nil
}

func (m *Memory) ClaimQueuedRun(id, ownerID, commandID string, at time.Time, to RunDispatch) (Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok || r.OwnerID != ownerID || !isQueued(r.Phase) {
		return Run{}, ErrNotFound
	}
	r.Phase = "PENDING"
	r.CommandID = commandID
	stamp := at
	r.DispatchedAt = &stamp
	r.ConnectorID = to.ConnectorID
	r.ArgoInstanceID = to.ArgoInstanceID
	r.ArgoNamespace = to.Namespace
	r.Placement = to.Placement
	m.runs[id] = r
	return r, nil
}

// RunStopStore remembers what a person asked of a run that Argo does not report back: a stop
// or terminate, and a suspend. Its own interface, which Memory and Postgres both implement, so a
// RunStore stand-in need not. Each method is ErrNotFound for a run the owner does not have.
type RunStopStore interface {
	// MarkRunStopRequested records the request and who made it, which ends any suspend.
	MarkRunStopRequested(id, ownerID, by string) error
	RunStopRequested(id, ownerID string) (bool, error)
	// ClearRunStop forgets the stop and the suspend, for a run that is put back to work.
	ClearRunStop(id, ownerID string) error
	SetRunSuspended(id, ownerID string, suspended bool) error
}

// Stop is who stopped this run, nil unless a person's stop is how it failed.
func (r Run) Stop() *RunStop {
	if !r.StopRequested || !isTerminalFailure(r.Phase) || r.Rejection() != nil {
		return nil
	}
	return &RunStop{By: r.StoppedBy}
}

// RunStop is a person's stop of a run.
type RunStop struct {
	// By is their email, empty with auth off.
	By string `json:"by"`
}

// Words is the stop as notifications say it.
func (s RunStop) Words() string {
	if s.By == "" {
		return "Stopped"
	}
	return "Stopped by " + s.By
}

// IsSuspended reports a live run that was suspended and not resumed.
func (r Run) IsSuspended() bool {
	return r.Suspended && (strings.EqualFold(r.Phase, "RUNNING") || strings.EqualFold(r.Phase, "PENDING"))
}

func (m *Memory) changeRun(id, ownerID string, change func(*Run)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok || r.OwnerID != ownerID {
		return ErrNotFound
	}
	change(&r)
	m.runs[id] = r
	return nil
}

func (m *Memory) MarkRunStopRequested(id, ownerID, by string) error {
	return m.changeRun(id, ownerID, func(r *Run) { r.StopRequested, r.StoppedBy, r.Suspended = true, by, false })
}

func (m *Memory) ClearRunStop(id, ownerID string) error {
	return m.changeRun(id, ownerID, func(r *Run) { r.StopRequested, r.StoppedBy, r.Suspended = false, "", false })
}

func (m *Memory) SetRunSuspended(id, ownerID string, suspended bool) error {
	return m.changeRun(id, ownerID, func(r *Run) { r.Suspended = suspended })
}

func (m *Memory) RunStopRequested(id, ownerID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.runs[id]
	if !ok || r.OwnerID != ownerID {
		return false, ErrNotFound
	}
	return r.StopRequested, nil
}

func (m *Memory) DeleteQueuedRun(id, ownerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok || r.OwnerID != ownerID || !isQueued(r.Phase) {
		return ErrNotFound
	}
	delete(m.runs, id)
	return nil
}

func (m *Memory) SupersedeRun(id, ownerID, byRunID string, at time.Time) (Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok || r.OwnerID != ownerID || !supersedable(r.Phase) {
		return Run{}, ErrNotFound
	}
	r.Phase, r.Message, r.FinishedAt = PhaseSuperseded, SupersededMessage(byRunID), &at
	m.runs[id] = r
	return r, nil
}

func (m *Memory) UpdateRunStatus(u RunStatusUpdate) (Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.patchRunLocked(u); ok {
		return r, nil
	}
	if !adoptable(u) {
		return Run{}, ErrNotFound
	}
	id, err := newID()
	if err != nil {
		return Run{}, err
	}
	// Identity only, so the patch below sees a blank prior phase and this first report reads as the transition it is.
	m.runs[id] = Run{
		ID:          id,
		OwnerID:     u.OwnerID,
		ConnectorID: u.ConnectorID,
		ArgoUID:     u.ArgoUID,
		Adopted:     true,
		Archived:    u.Archived,
		CreatedAt:   adoptedAt(u),

		LocalOwnerUserID: m.localOwnerLocked(u.ConnectorID),
	}
	r, ok := m.patchRunLocked(u)
	if !ok {
		return Run{}, ErrNotFound
	}
	// A child of a schedule we deployed belongs to that schedule's workflow.
	if wf := m.scheduleWorkflowLocked(r); wf != "" {
		r.WorkflowID = wf
		m.runs[r.ID] = r
	}
	return r, nil
}

// RunWorkflowIDs is run id -> workflow id for those of ids that owner has.
func (m *Memory) RunWorkflowIDs(ownerID string, ids []string) (map[string]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]string{}
	for _, id := range ids {
		if r, ok := m.runs[id]; ok && r.OwnerID == ownerID {
			out[id] = r.WorkflowID
		}
	}
	return out, nil
}

// patchRunLocked applies u to the one run it matches, reporting whether it found one. Callers hold m.mu.
func (m *Memory) patchRunLocked(u RunStatusUpdate) (Run, bool) {
	for id, r := range m.runs {
		if !runMatches(r, u) {
			continue
		}
		// Capture the pre-patch phase so we can detect the first transition into a
		// terminal failure below (and fire a notification exactly once).
		prevPhase, prevUID, prevRejected := r.Phase, r.ArgoUID, r.failedByRejection()
		if strings.EqualFold(prevPhase, PhaseSuperseded) {
			u.Phase, u.Message, u.FinishedAt = "", "", nil
		}
		// Cleared before the patch applies, so anything this report brings of its own still wins.
		if over := overturnedMessage(prevPhase, u.Phase); over != "" {
			r.Message, r.FinishedAt = over, nil
			r.RootCauseNode, r.RootCauseMessage = "", ""
		}
		if u.Phase != "" {
			r.Phase = u.Phase
		}
		if u.Message != "" {
			r.Message = u.Message
		}
		// The overturn note is dagweave's own and outlives the run; a copied status does not.
		if endsWithoutSaying(prevPhase, u.Phase, u.Message) && !strings.HasPrefix(r.Message, overturnNote) {
			r.Message = ""
		}
		if u.Progress != "" {
			r.Progress = u.Progress
		}
		if u.SetArgoUID != "" {
			r.ArgoUID = u.SetArgoUID
		}
		if u.SetArgoName != "" {
			r.ArgoName = u.SetArgoName
		}
		if u.SetArgoNamespace != "" {
			r.ArgoNamespace = u.SetArgoNamespace
		}
		if u.SetArgoInstance != "" {
			r.ArgoInstanceID = u.SetArgoInstance
		}
		if u.TraceID != "" {
			r.TraceID = u.TraceID
		}
		if u.Nodes != nil {
			r.Nodes = carryPodTimes(r.Nodes, u.Nodes)
			r.NodeStarts = addNodeStarts(r.NodeStarts, u.Nodes)
		}
		if u.Artifacts != nil {
			r.Artifacts = u.Artifacts
		}
		if u.Logs != nil {
			r.Logs = u.Logs
		}
		if u.Outputs != nil {
			r.Outputs = u.Outputs
		}
		// A retry reports its own start: the run keeps its first.
		if u.StartedAt != nil && (r.StartedAt == nil || u.StartedAt.Before(*r.StartedAt)) {
			r.StartedAt = u.StartedAt
		}
		if u.FinishedAt != nil {
			r.FinishedAt = u.FinishedAt
		}
		// Denormalise the root cause once the merged run is a terminal failure, so
		// the history list can render the failing node without decoding nodes JSON.
		if isTerminalFailure(r.Phase) && r.RootCauseNode == "" {
			r.RootCauseNode, r.RootCauseMessage = rootCauseFromNodes(r.Nodes)
		}
		r.AwaitingStep = awaitingFromNodes(r.Phase, r.Nodes)
		m.runs[id] = r
		var justAwaiting []string
		for _, step := range awaitingSteps(r.Phase, r.Nodes) {
			if key := id + "\x00" + step.id; !m.approvalAlerted[key] {
				if m.approvalAlerted == nil {
					m.approvalAlerted = map[string]bool{}
				}
				m.approvalAlerted[key] = true
				justAwaiting = append(justAwaiting, step.name)
			}
		}
		// The watcher can report a Workflow before the submit that made it does, adopting a run we dispatched; the dispatch claiming the uid settles which row is true.
		if u.CommandID != "" && prevUID == "" && r.ArgoUID != "" {
			for twinID, twin := range m.runs {
				if twin.Adopted && twinID != id && twin.OwnerID == r.OwnerID && twin.ConnectorID == r.ConnectorID && twin.ArgoUID == r.ArgoUID {
					delete(m.runs, twinID)
				}
			}
		}
		// JustFailed is transient: set it on the returned copy after storing, so the
		// map keeps it false. True only on the first terminal-failure transition.
		r.JustAwaiting = justAwaiting
		r.JustFailed = isTerminalFailure(r.Phase) && !isTerminalFailure(prevPhase)
		r.JustTerminal = isTerminalPhase(r.Phase) && !isTerminalPhase(prevPhase)
		r.JustOverturned = overturnedMessage(prevPhase, u.Phase) != ""
		r.JustUnfailed = isTerminalFailure(prevPhase) && !isTerminalFailure(r.Phase) && !prevRejected
		return r, true
	}
	return Run{}, false
}

// adoptable reports whether an update that matched nothing should mint a run
// instead. A command id we hold no run for is a stale or replayed dispatch, not a
// foreign workflow, so only an update with no command id at all qualifies, and it
// still needs the Argo UID that will key every later report about the same run.
func adoptable(u RunStatusUpdate) bool {
	return u.Adopt && u.CommandID == "" && u.ArgoUID != ""
}

// adoptedAt is when a newly adopted run is dated from: the moment it was first seen,
// except an archived one, which ran long before dagweave read it.
func adoptedAt(u RunStatusUpdate) time.Time {
	if u.Archived && u.StartedAt != nil {
		return *u.StartedAt
	}
	return time.Now()
}

// runMatches reports whether a stored run is the one an update targets. The run
// must first belong to the reporting connector's owner (owner_id) and to that
// connector (connector_id); only then is it matched by command_id when the update
// carries one, otherwise by argo_uid. An update with neither correlation key
// matches nothing (an empty argo_uid must never fan out to every unbound run).
func runMatches(r Run, u RunStatusUpdate) bool {
	if r.OwnerID != u.OwnerID || r.ConnectorID != u.ConnectorID {
		return false
	}
	if u.CommandID != "" {
		return r.CommandID == u.CommandID
	}
	return u.ArgoUID != "" && r.ArgoUID == u.ArgoUID
}

// GitHubRunStarts is the newest run start per GitHub repository, for the update
// watch. Our own rows are asked rather than GitHub because a row records when a
// run started and GitHub only hears when one finished, so a CI that fires and
// starts nothing would go unnoticed.
type GitHubRunStarts interface {
	// LatestGitHubRunStarts maps "owner/name" to the newest start of a run the
	// GitHub webhook dispatched for it, over rows created at or after since. A repo
	// with no row in that window is absent from the map rather than zero.
	LatestGitHubRunStarts(since time.Time) (map[string]time.Time, error)
}

// LatestGitHubRunStarts walks the rows in memory; see GitHubRunStarts.
func (m *Memory) LatestGitHubRunStarts(since time.Time) (map[string]time.Time, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]time.Time{}
	for _, r := range m.runs {
		if r.CreatedAt.Before(since) || len(r.Params) == 0 {
			continue
		}
		var p map[string]string
		if err := json.Unmarshal(r.Params, &p); err != nil {
			continue
		}
		repo := p["githubRepo"]
		if repo == "" {
			continue
		}
		at := r.CreatedAt
		if r.StartedAt != nil && r.StartedAt.After(at) {
			at = *r.StartedAt
		}
		if cur, ok := out[repo]; !ok || at.After(cur) {
			out[repo] = at
		}
	}
	return out, nil
}
