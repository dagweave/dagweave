package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	workflowpkg "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow"
	"sigs.k8s.io/yaml"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/catalog"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/store"
)

// runNode, runArtifact and runLog are the JSON shapes dagweave stores on a run
// (in Run.Nodes/Artifacts/Logs) and echoes back on the run-detail view. They are
// the mapped forms of the wire NodeStatus/ArtifactRef/LogRef.
type runNode struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Phase      string            `json:"phase"`
	Message    string            `json:"message"`
	Resources  *runNodeResources `json:"resources,omitempty"`
	StartedAt  *time.Time        `json:"startedAt,omitempty"`
	FinishedAt *time.Time        `json:"finishedAt,omitempty"`
	Wait       *runNodeWait      `json:"wait,omitempty"`
	// The container's own start, which StartedAt is not: Argo starts the node's
	// clock at node creation, so the gap between the two is queue time. Unset
	// whenever the connector could not read it, and the timeline then shows one
	// wall-clock bar and not a split it did not measure.
	ContainerStartedAt *time.Time `json:"containerStartedAt,omitempty"`
	// When the node's pod was created and when the scheduler placed it. Between
	// them and ContainerStartedAt they say where a step's wait for its pod went.
	PodCreatedAt   *time.Time `json:"podCreatedAt,omitempty"`
	PodScheduledAt *time.Time `json:"podScheduledAt,omitempty"`
	// Whether the node ran a pod at all. False for a group, a retry parent, a
	// suspend or a cached result. Absent from a connector too old to say.
	HasPod *bool `json:"hasPod,omitempty"`
	// Where the node's time went, from Argo's own spans via the connector's OTLP
	// receiver. Absent on a run nobody traced, which is most of them.
	Segments *runNodeSegments `json:"segments,omitempty"`
	// The container's exit code as Argo recorded it. A pointer because 0 is a code
	// a container can return and also the zero value, so absent has to stay absent:
	// every DAG and steps group ran no container and has none.
	ExitCode *int32 `json:"exitCode,omitempty"`
	// The run's shape: what runs after this node, and the DAG or steps node it runs
	// inside. Absent from a connector too old to send them, and then nothing is drawn
	// as a graph.
	Children []string `json:"children,omitempty"`
	ParentID string   `json:"parentId,omitempty"`
	Type     string   `json:"type,omitempty"`
	// Set on a Suspend step that resumes by itself: the duration as its template wrote it.
	SuspendDuration string              `json:"suspendDuration,omitempty"`
	TemplateName    string              `json:"templateName,omitempty"`
	TemplateRef     *runNodeTemplateRef `json:"templateRef,omitempty"`
	// What the template this step ran should ask for, from the peaks of recent
	// runs. Set on the run detail and never stored.
	Recommendation *runNodeRecommendation `json:"recommendation,omitempty"`
}

// runNodeTemplateRef names the WorkflowTemplate a node's template came from.
type runNodeTemplateRef struct {
	Name         string `json:"name"`
	Template     string `json:"template"`
	ClusterScope bool   `json:"clusterScope,omitempty"`
}

// runNodeSegments is the named parts of a node's time, in milliseconds because
// that is what the timeline already speaks. Every field is a pointer: absent
// means the connector measured nothing for it, and a caller must leave that part
// of the bar unexplained and not draw a zero. The parts do not have to
// add up to the node's wall clock, and they can overlap it.
type runNodeSegments struct {
	PodCreationMs  *int64 `json:"podCreationMs,omitempty"`
	ArtifactLoadMs *int64 `json:"artifactLoadMs,omitempty"`
	ArtifactSaveMs *int64 `json:"artifactSaveMs,omitempty"`
	LogSaveMs      *int64 `json:"logSaveMs,omitempty"`
}

// runNodeWait is why a pending node has not started, mapped from the wire
// NodeWait. Kind is "mutex", "semaphore" or "unschedulable"; an unrecognised
// wire kind drops the whole thing and does not show a wait with no reason.
type runNodeWait struct {
	Kind   string `json:"kind"`
	Lock   string `json:"lock,omitempty"`
	Holder string `json:"holder,omitempty"`
}

// runQueueWait is a wait in dagweave's own queue, and it hangs off the run, not
// off a node: nothing has been compiled for a held run and nothing has been
// sent, so there is no node to hang it on and no lock and no holder to name.
// What it has instead is a place in the line and a reason. Same line on screen
// as runNodeWait above, different owner in the model, and the two are never
// folded together: a queue wait means capacity, a lock wait means another
// workflow is holding something, and the fixes have nothing in common.
//
// Position and Reason describe a run that is still waiting. ReleasedAt
// takes over once it goes out, and the wait stays on the run afterwards, so a
// run that queued here and then hit an Argo lock shows both in the order they
// happened, and the second does not erase the first.
type runQueueWait struct {
	// Position is 1 for the run that goes out next, counting only this team's
	// waiting runs. We can say this at all because the queue is ours; Argo
	// publishes no ordering for its own locks, which is why runNodeWait has
	// nothing like it and must never grow one.
	Position int `json:"position,omitempty"`
	// Reason is queueWaitTeamCeiling or queueWaitNoCluster, and empty while
	// dagweave is still reading whether a ranked namespace has the run's templates.
	Reason string `json:"reason,omitempty"`
	// Unlimited is a team-ceiling wait, which lasts until the queue's next pass.
	Unlimited bool `json:"unlimited,omitempty"`
	// Clusters is every cluster this run was ranked against that cannot take it,
	// with the reason, and is set only under queueWaitNoCluster. Without it the
	// reader is told the run is waiting on its clusters and not which ones or why.
	Clusters   []runQueueWaitCluster `json:"clusters,omitempty"`
	QueuedAt   time.Time             `json:"queuedAt"`
	ReleasedAt *time.Time            `json:"releasedAt,omitempty"`
}

// runQueueWaitCluster is one ranked cluster the run did not go to and why. The
// name is the connector's, because that is what the picker called it. It serves
// both a run still waiting on its ranking and one that went past a higher choice.
type runQueueWaitCluster struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Reason    string `json:"reason"`
	// PodWaitSeconds is what pods here were waiting for a node, and only a
	// clusterBusier skip has one. Every other reason is a state the reader can go
	// and look at; being passed over is a comparison against a number that is gone
	// by the time anybody asks, so it travels with the skip or the claim is
	// uncheckable. Never set on a waiting run, which was passed over for nothing.
	PodWaitSeconds *int `json:"podWaitSeconds,omitempty"`
}

// queueWaitTeamCeiling is a run a cluster can take now, waiting for the queue's
// next pass to release it. Weighted fair share would want its own value. Until
// then the order is plain FIFO, so nothing shown under this reason may suggest a run
// was overtaken by a more important one.
const queueWaitTeamCeiling = "team-ceiling"

// queueWaitNoCluster is a run waiting on placement: the team has a slot free, and
// not one of the clusters this run was ranked against can take it. It is a
// different wait from the ceiling and must never be shown as the same one: the
// ceiling clears itself as the team's own runs finish, and this clears when
// somebody fixes a cluster.
const queueWaitNoCluster = "no-cluster"

// pastQueueWait is a wait that has ended: when the run was accepted and when it
// went out. DispatchedAt is what says it ever waited; ClaimQueuedRun is the only
// thing that stamps it, so a run that went straight to a cluster has none and
// gets no wait line at all.
func pastQueueWait(run store.Run) *runQueueWait {
	if run.DispatchedAt == nil {
		return nil
	}
	released := *run.DispatchedAt
	return &runQueueWait{QueuedAt: run.CreatedAt, ReleasedAt: &released}
}

// queueWait is a run's time in dagweave's queue: where it sits and what is
// holding it while it waits, and just the span once it is out. Nil for a run
// that never went through the queue.
//
// A failure to read the position or the ceiling costs that part of the sentence
// and nothing else. Neither is worth failing a run view over.
func (s *Server) queueWait(run store.Run) *runQueueWait {
	if !strings.EqualFold(run.Phase, store.PhaseQueued) {
		return pastQueueWait(run)
	}
	w := &runQueueWait{Reason: queueWaitTeamCeiling, QueuedAt: run.CreatedAt}
	if waiting, err := s.Runs.ListQueuedRuns(); err == nil {
		w.Position = queuePosition(waiting, run)
	}
	if _, placement, ok := s.placeRun(run); !ok {
		// One of them is still being read, so nobody knows yet that none can take it.
		if len(placement.Skipped) < len(placement.Ranked) {
			w.Reason = ""
			return w
		}
		w.Reason, w.Clusters = queueWaitNoCluster, s.skippedClusters(run.OwnerID, placement.Skipped)
		return w
	}
	w.Unlimited = true
	return w
}

// skippedClusters names the clusters a run did not go to, for a run still waiting
// on all of them and for one that went past some of them.
func (s *Server) skippedClusters(owner string, skipped []store.RunPlacementSkip) []runQueueWaitCluster {
	out := make([]runQueueWaitCluster, 0, len(skipped))
	for _, sk := range skipped {
		out = append(out, runQueueWaitCluster{
			Name:           s.clusterName(owner, sk.ConnectorID),
			Namespace:      sk.Namespace,
			Reason:         sk.Reason,
			PodWaitSeconds: sk.PodWaitSeconds,
		})
	}
	return out
}

// clusterName is what the picker called a connector. One nobody can read any more
// keeps its id, which is still more use than a blank.
func (s *Server) clusterName(owner, connectorID string) string {
	if s.Connectors == nil {
		return connectorID
	}
	if c, err := s.Connectors.GetConnector(connectorID, owner); err == nil && c.Name != "" {
		return c.Name
	}
	return connectorID
}

// runPlacement is why a run is on the cluster it is on and not on the one its
// submitter put first. Choice is the 1-based rank that took it, named, and Skipped
// is every higher choice with the reason it did not, which is the half no row can
// answer, because the row names one cluster and says nothing about the others.
//
// Both causes come through here. A first choice that was full and one that was
// merely busier are different answers to the same question and must not read as
// one: the first could not have taken the run and the second could have.
type runPlacement struct {
	Choice    int    `json:"choice"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	// PodWaitSeconds is the taking cluster's own median pod wait, set only when
	// that wait is why it took the run. It is what a busier skip's number is
	// against, and either number alone is half a comparison.
	PodWaitSeconds *int                  `json:"podWaitSeconds,omitempty"`
	Skipped        []runQueueWaitCluster `json:"skipped"`
}

// placementOf reads the decision placeRun recorded when the run went out.
//
// Nil for a run that went where it was asked to go, which has nothing to explain
// and can never have skipped anything, and nil for a run still queued, whose
// ranking is the waiting view's story and not this one's.
func (s *Server) placementOf(run store.Run) *runPlacement {
	p := store.DecodePlacement(run.Placement)
	if p.Choice < 2 || p.Choice > len(p.Ranked) {
		return nil
	}
	took := p.Ranked[p.Choice-1]
	return &runPlacement{
		Choice:         p.Choice,
		Name:           s.clusterName(run.OwnerID, took.ConnectorID),
		Namespace:      took.Namespace,
		PodWaitSeconds: p.PodWaitSeconds,
		Skipped:        s.skippedClusters(run.OwnerID, p.Skipped),
	}
}

// queuePosition counts this team's waiting runs up to and including run, in the
// order the store hands them back, which is oldest first. Other teams' runs are
// skipped: they wait against their own ceilings and none of them is ahead of
// this one. Zero when the run is not in the list, which is the sweep having
// released it since it was read.
func queuePosition(waiting []store.Run, run store.Run) int {
	n := 0
	for _, r := range waiting {
		if r.OwnerID != run.OwnerID {
			continue
		}
		n++
		if r.ID == run.ID {
			return n
		}
	}
	return 0
}

// runNodeResources is the per-node requested-vs-actual resource view stored inside
// each runNode and echoed on the run-detail view. It is the mapped form of the
// wire NodeResources; usage/usageObservedAt stay unset until Phase 2 (metrics).
type runNodeResources struct {
	Requests        *runResourceQty `json:"requests,omitempty"`
	Limits          *runResourceQty `json:"limits,omitempty"`
	Usage           *runResourceQty `json:"usage,omitempty"`
	UsageObservedAt *time.Time      `json:"usageObservedAt,omitempty"`
	// The largest of each resource over every sample, where Usage is only the
	// last. Absent from a connector older than the field.
	Peak *runResourceQty `json:"peak,omitempty"`
}

// runResourceQty holds k8s cpu/memory quantities as their canonical strings
// (e.g. "100m", "128Mi"), stored and displayed verbatim without unit conversion.
type runResourceQty struct {
	CPU    string `json:"cpu,omitempty"`
	Memory string `json:"memory,omitempty"`
}

type runArtifact struct {
	Name   string `json:"name"`
	Bucket string `json:"bucket"`
	Key    string `json:"key"`
	URL    string `json:"url"`
	// URLExpired says the stored presigned URL outlived its own signature and was
	// withheld. Decided when the run is read, never stored; see run_artifacts.go.
	URLExpired bool `json:"urlExpired,omitempty"`
	// What the user's store said about the object when the run was reported.
	// Both are absent when it said nothing, which is what every older connector
	// does: a size of zero is an empty file and an absent one is
	// not, and the type is advisory and never the one we serve back.
	SizeBytes   *int64 `json:"sizeBytes,omitempty"`
	ContentType string `json:"contentType,omitempty"`
}

type runLog struct {
	NodeID   string `json:"nodeId"`
	Location string `json:"location"`
}

// runWorkflowRequest is the POST /api/workflows/{id}/run body: which connector to
// dispatch to and where (namespace, optional argo instance). Params carries
// optional runtime parameters merged into the compiled Workflow's
// spec.arguments.parameters at dispatch, so an ad-hoc run can parameterize a
// workflow without editing it. Omitted/empty leaves the
// dispatched manifest byte-identical to a param-free run.
type runWorkflowRequest struct {
	ConnectorID    string            `json:"connectorId"`
	Namespace      string            `json:"namespace"`
	ArgoInstanceID string            `json:"argoInstanceId"`
	Params         map[string]string `json:"params,omitempty"`
	// InputArtifacts attaches a file to each named workflow-level artifact argument,
	// name -> the file's base64 and the caller's own name for it. Small text becomes
	// an Argo raw artifact on the submitted manifest and reaches the cluster on the
	// command we were already sending; anything bigger or binary is written to the
	// cluster's own artifact store first, under the caller's filename, and the
	// manifest carries the key. Base64 and not text because a limit has to be
	// able to count the file and not its JSON escaping; checkInputArtifacts is
	// where the limits live, including which filenames the store will take. A bare
	// base64 string is still accepted and is a file with no name.
	InputArtifacts map[string]runFile `json:"inputArtifacts,omitempty"`
	// InputHandles attaches a file that is already in the cluster's own object
	// store, put there by POST /api/workflows/{id}/inputs before this request was
	// sent, name -> the handle that route signed. It is how a file bigger than the
	// 4/3 an inline base64 upload weighs against maxBody reaches the connector's own
	// 3 MiB per file. dagweave holds none of those bytes, which is what a re-run of
	// such a run is refused over.
	InputHandles map[string]string `json:"inputHandles,omitempty"`
	// Clusters is the caller's ordered preference: first choice first, and the run
	// goes to the highest-ranked one that can take it when it goes out. It is a
	// preference and not a constraint: a run none of them can take waits and does not
	// land somewhere unranked. Omitted keeps the single target.
	Clusters []store.RunTarget `json:"clusters,omitempty"`
	// Test marks an ad-hoc run launched from the builder's "test with sample data"
	// panel: a normal run (same compile, connector, cluster) recorded with source
	// "test" for display and the first-class Run.Test marker.
	// A test run runs for real against the cluster but is excluded from the
	// health metrics and hidden from the Executions history by default, so it does
	// not skew a workflow's success rate. Omitted/false records the run as "manual".
	Test bool `json:"test,omitempty"`
	// The caller's own Workflow annotations; checkRunAnnotations holds the limits.
	Annotations map[string]string `json:"annotations,omitempty"`
	// ParentRunID names the run whose step started this one, so the run viewer can
	// show the two as a tree. It must be a run the caller can read.
	ParentRunID string `json:"parentRunId,omitempty"`
}

// errConnectorNotEnrolled is returned by dispatchRun when the target connector
// exists but has not completed enrollment. It maps to a 400.
var errConnectorNotEnrolled = errors.New("This cluster isn't connected. Finish setting it up and try again.")

// errConnectorOffline is returned by dispatchRun when the target connector is
// enrolled but has gone offline (no recent heartbeat, per connectorStatus). It
// surfaces the dead-connector case immediately at dispatch instead of silently
// queueing a run into the void that would then hang PENDING forever. Maps to 503.
var errConnectorOffline = errors.New("The cluster is offline. Check that its connector is running.")

// errApplyNotConfirmed is returned by ensureTemplatesInstalled when a connector it
// could reach took the backing template's apply and then said nothing. The apply
// may have been swallowed by a socket whose far end has gone, so recording the
// install would make every later run of that body skip it; dispatch is refused
// instead. Maps to 503, the same "come back when the cluster is answering" as an
// offline connector.
var errApplyNotConfirmed = errors.New("The cluster didn't confirm it installed this workflow's WorkflowTemplate")

// errNotCronWorkflow is returned by dispatchCronDeploy when the stored workflow
// does not compile to a CronWorkflow (the deploy-schedule path only applies
// CronWorkflow documents). It is wrapped in badRequest so it maps to a 400.
var errNotCronWorkflow = errors.New("This workflow has no schedule to deploy.")

// errNoSchedule is returned by dispatchCronDeploy for a CronWorkflow that lists no
// schedule, which the Argo CRD requires. Wrapped in badRequest, so a 400.
var errNoSchedule = errors.New("This CronWorkflow has no schedule. Add one, then deploy it again.")

// badRequest wraps a dispatchRun failure that is the caller's fault (a 400), such as a
// compile error over the stored IR, as opposed to an internal failure (500).
// store.ErrNotFound and errConnectorNotEnrolled keep their own status mappings.
type badRequest struct{ err error }

func (e *badRequest) Error() string { return e.err.Error() }
func (e *badRequest) Unwrap() error { return e.err }

// clusterRefused wraps a dispatch failure the cluster answered and did not sleep
// through: the connector came back, said no, and gave a reason. It maps to 502,
// the same code every other handler that reads a connector's ok=false writes,
// and not the 503 a silent connector gets: the next attempt is
// refused identically and 503 invites one. The sentinel underneath is untouched:
// errors.Is still finds it, which is what the run row and the trail read.
type clusterRefused struct{ err error }

func (e *clusterRefused) Error() string { return e.err.Error() }
func (e *clusterRefused) Unwrap() error { return e.err }

// clusterNotFound names the cluster a lookup missed: store.ErrNotFound's own text
// is about a workflow. errors.Is still finds it, so it stays a 404.
type clusterNotFound struct{ id string }

func (e *clusterNotFound) Error() string { return fmt.Sprintf("cluster %q not found", e.id) }
func (e *clusterNotFound) Unwrap() error { return store.ErrNotFound }

// dispatchConnector is GetConnector with a miss reported as a missing cluster.
func (s *Server) dispatchConnector(id, owner string) (store.Connector, error) {
	c, err := s.Connectors.GetConnector(id, owner)
	if errors.Is(err, store.ErrNotFound) {
		err = &clusterNotFound{id}
	}
	return c, err
}

// writeDispatchErr maps a dispatchRun error onto the HTTP status the original
// inline runWorkflow used: not-found -> 404, not-enrolled / compile failure ->
// 400, per-run on an Argo install that cannot host it -> 409, a cluster that
// refused -> 502, a cluster that never answered -> 503, anything else -> 500.
// createEphemeralScope maps its provisionNamespace failure through here too, so
// the same failure cannot answer one thing at dispatch and another in the pane.
func writeDispatchErr(w http.ResponseWriter, err error) {
	var br *badRequest
	var refused *clusterRefused
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, errConnectorNotEnrolled):
		writeError(w, http.StatusBadRequest, err)
	// Above the two below because it is settled before any connector is asked: nobody refused this, dagweave's own config did.
	case errors.Is(err, errPerRunNeedsClusterArgo):
		writeError(w, http.StatusConflict, err)
	// Ahead of the 503s: a refusal wears the same sentinel as the wait it cut short.
	case errors.As(err, &refused):
		writeError(w, http.StatusBadGateway, err)
	case errors.Is(err, errConnectorOffline), errors.Is(err, errNoRankedCluster), errors.Is(err, errApplyNotConfirmed), errors.Is(err, errScheduleRemoveUnanswered),
		errors.Is(err, errEphemeralNamespace), errors.Is(err, errRunIdentity), errors.Is(err, errArtifactUpload),
		errors.Is(err, errStoreUnavailable):
		writeError(w, http.StatusServiceUnavailable, err)
	case errors.Is(err, errNotYourMachine):
		writeError(w, http.StatusForbidden, err)
	case errors.Is(err, errDispatchDenied):
		writeError(w, http.StatusForbidden, err)
	case errors.As(err, &br):
		writeError(w, http.StatusBadRequest, err)
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}

// dispatchRun compiles a stored workflow to a runnable Argo Workflow manifest,
// records a PENDING run, and enqueues a SubmitWorkflow command for the target
// connector. The connector must exist (owner-scoped) and be enrolled. triggerID
// records run provenance (empty for the ad-hoc POST /run path). It is the shared
// core behind the manual-run, manual-fire, webhook, and cron entry points. The
// connector reports progress back over ReportStatus. source records how the run
// was fired (manual/cron/webhook/api) and actorID the user who fired a manual run
// (empty for automated sources); both are set by the calling entry point.
// teamIDs widens deploy-time WFT resolution to team-visible rows the caller can
// see; it is nil on the system/event paths (cron, webhook,
// github) which have no caller session, and empty when TEAMS_ENABLED is off.
// params carries optional runtime parameters (name->value) the manual-run and
// manual-fire paths thread through; they are merged over the compiled Workflow's
// spec.arguments.parameters before submit. It is nil/empty
// on the system/event paths, keeping their dispatch byte-identical. inputArtifacts
// is the same idea for files: name -> content and the caller's filename, already
// decoded and already inside its limits, written onto spec.arguments.artifacts as
// a raw artifact or as the key an upload landed under. Only the two paths a person
// drives can carry one, so every trigger fire passes nil. test marks a
// "test with sample data" run: the run executes for real but
// is recorded with Run.Test true so it is metrics-excluded and hidden
// from the history by default. It is threaded through exactly as params was.
// ranked is the caller's ordered cluster preference, first choice first, and when
// it is set the connectorID/namespace/argoInstanceID triple is only what the run
// starts out labelled with: which of the ranked clusters actually takes it is
// decided at the moment it goes out, here or at release. Every path that ranks
// nothing (every trigger fire, every rerun of an unranked run) passes nil and
// dispatches the same as before.
func (s *Server) dispatchRun(owner, workflowID, connectorID, namespace, argoInstanceID, triggerID, source, actorID string, teamIDs []string, params map[string]string, inputArtifacts map[string]runFile, test bool, ranked []store.RunTarget) (string, error) {
	return s.dispatchRunFrom(runOrigin{}, owner, workflowID, connectorID, namespace, argoInstanceID, triggerID, source, actorID, teamIDs, params, inputArtifacts, test, ranked)
}

// runOrigin is the caller behind a dispatch and their annotations; zero for a trigger fire.
type runOrigin struct {
	principal   *runPrincipal
	annotations map[string]string
}

// dispatchRunFrom is dispatchRun that records the caller on the row the run stamp is written from.
func (s *Server) dispatchRunFrom(origin runOrigin, owner, workflowID, connectorID, namespace, argoInstanceID, triggerID, source, actorID string, teamIDs []string, params map[string]string, inputArtifacts map[string]runFile, test bool, ranked []store.RunTarget) (string, error) {
	// A ranked run asks these of each cluster when it goes out, not of one now.
	deferred := false
	if len(ranked) > 0 {
		if err := s.checkRanked(owner, ranked, actorID, triggerID); err != nil {
			return "", err
		}
	} else {
		c, err := s.dispatchConnector(connectorID, owner)
		if err != nil {
			return "", err
		}
		if !c.Enrolled {
			return "", errConnectorNotEnrolled
		}
		// Ahead of the offline check, so nobody learns whether someone else's laptop is open.
		if err := refuseMachineDispatch(c, actorID, triggerID); err != nil {
			return "", err
		}
		// Refuse to dispatch to a connector that is enrolled but has gone offline (no
		// recent heartbeat). Otherwise the SubmitWorkflow command lands in the
		// dispatcher's in-process buffer for a stream that never attaches and the run
		// hangs PENDING forever. Surfacing it here gives the caller an immediate, clear
		// error (the manual-run path 503s; the cron/webhook paths log and record it as the
		// trigger's last_error) instead of a silent void.
		if connectorStatus(c, time.Now()) == store.ConnectorStatusOffline {
			// A push is not asked again, so a GitHub fire is held for the connector rather than lost.
			if source != runSourceGitHub || s.Queue == nil {
				return "", errConnectorOffline
			}
			deferred = true
		}

		// Checked here because every entry point funnels here.
		if err := s.authorizeDispatch(owner, connectorID, argoInstanceID, namespace, actorID, triggerID); err != nil {
			return "", err
		}
	}

	// Minted here, not by CreateRun, because a namespace named after it comes first.
	runID, err := newCommandID()
	if err != nil {
		return "", err
	}

	// Persist the runtime parameters on the run so a re-run can reproduce it with
	// the same params without the author re-entering them. A
	// param-free dispatch stores nothing (nil), keeping the row unchanged.
	var paramsJSON json.RawMessage
	if len(params) > 0 {
		b, err := json.Marshal(params)
		if err != nil {
			return "", err
		}
		paramsJSON = b
	}

	// Persisted for the same two reasons the parameters are, and one more: these are
	// the only bytes on the submitted manifest that came from a person rather than
	// from the stored workflow, so a release or a re-run that lost them would submit
	// a spec Argo refuses at admission with "inputs.artifacts.x was not supplied".
	// Which column a file lands in is which way it will travel; see splitRunFiles.
	rawArtifacts, uploadArtifacts := splitRunFiles(inputArtifacts)
	artifactsJSON, err := runFilesJSON(rawArtifacts)
	if err != nil {
		return "", err
	}
	uploadsJSON, err := runFilesJSON(uploadArtifacts)
	if err != nil {
		return "", err
	}
	principal := fallbackPrincipal(actorID, triggerID)
	if origin.principal != nil {
		principal = *origin.principal
	}
	triggeredBy, err := json.Marshal(principal)
	if err != nil {
		return "", err
	}
	var annotationsJSON json.RawMessage
	if len(origin.annotations) > 0 {
		if annotationsJSON, err = json.Marshal(origin.annotations); err != nil {
			return "", err
		}
	}

	run := store.Run{
		ID:              runID,
		OwnerID:         owner,
		ConnectorID:     connectorID,
		WorkflowID:      workflowID,
		TriggerID:       triggerID,
		ArgoNamespace:   namespace,
		ArgoInstanceID:  argoInstanceID,
		Phase:           "PENDING",
		Source:          source,
		ActorID:         actorID,
		Params:          paramsJSON,
		InputArtifacts:  artifactsJSON,
		UploadArtifacts: uploadsJSON,
		Test:            test,
		TeamIDs:         teamIDs,
		Placement:       encodePlacement(store.RunPlacement{Ranked: ranked}),
		TriggeredBy:     triggeredBy,
		Annotations:     annotationsJSON,
	}
	l, linked, err := s.linkOf(workflowID, owner)
	if err != nil {
		return "", err
	}
	if linked {
		run.GitSource = gitSourceOf(l)
	}

	// Parked at QUEUED like a run over its ceiling; releaseQueuedRun waits for the connector.
	if deferred {
		return runID, s.waitForRankedCluster(run)
	}

	// Where the ranking is actually honoured on the path that does not queue.
	if len(ranked) > 0 {
		s.awaitTemplates(run, s.needsOf(run), ranked, true)
		target, placement, ok := s.placeRun(run)
		if !ok {
			return runID, s.waitForRankedCluster(run)
		}
		run.ConnectorID, run.ArgoInstanceID, run.ArgoNamespace = target.ConnectorID, target.ArgoInstanceID, target.Namespace
		run.Placement = encodePlacement(placement)
	}

	commandID, err := newCommandID()
	if err != nil {
		return "", err
	}
	run.CommandID = commandID
	if err := s.dispatchToCluster(run, func(r store.Run) error {
		_, err := s.Runs.CreateRun(r)
		return err
	}, nil); err != nil {
		return "", err
	}
	return runID, nil
}

// checkRanked refuses a ranking before anything is recorded, and only for the two
// things waiting can never fix. A cluster belonging to another team is a request
// nobody should be able to make. A caller who may dispatch to none of the
// clusters they ranked is refused once, here, with the denial recorded, and is not
// queued forever while every sweep silently re-asks the same question and
// gets the same no.
//
// Everything else a cluster can be (offline, unhealthy, full) is transient, and
// a transient no is what the ranking exists to route around.
func (s *Server) checkRanked(owner string, ranked []store.RunTarget, actorID, triggerID string) error {
	permitted := false
	for _, t := range ranked {
		c, err := s.dispatchConnector(t.ConnectorID, owner)
		if err != nil {
			return err
		}
		if isMachine(c) {
			return &badRequest{errMachineNeedsAPerson}
		}
		if !permitted {
			refusal, _, err := s.dispatchDecision(owner, t.ConnectorID, t.ArgoInstanceID, t.Namespace, actorID, triggerID)
			if err != nil {
				return err
			}
			permitted = refusal == ""
		}
	}
	if permitted {
		return nil
	}
	first := ranked[0]
	return s.authorizeDispatch(owner, first.ConnectorID, first.ArgoInstanceID, first.Namespace, actorID, triggerID)
}

// waitForRankedCluster parks a run none of its ranked clusters can take. The
// ranking is a preference and the run waits
// for it, and is not silently dropped on a cluster nobody chose. The queue
// re-asks every sweep, so it goes out the moment one of them frees up.
//
// With no queue wired there is nowhere to wait, and the caller is told so
// and the run is not placed somewhere they did not ask for.
func (s *Server) waitForRankedCluster(run store.Run) error {
	if s.Queue == nil {
		return errNoRankedCluster
	}
	// Taken now, so release can tell whether the workflow moved while the run waited.
	ir, err := s.Store.Get(run.WorkflowID, run.OwnerID)
	if err != nil {
		return err
	}
	if run.StartFingerprint, err = s.startFingerprint(run, ir); err != nil {
		return err
	}
	return s.Queue.park(run)
}

// dispatchToCluster carries a run from a row to a SubmitWorkflow command on its
// connector's queue: it settles the namespace, compiles the manifest, installs
// any WorkflowTemplates the manifest references, provisions the run identity and
// enqueues the submit. Everything it needs it reads off the run, which is what
// lets a run held for an hour be dispatched from its row alone.
//
// record is called once, with the run as the
// sequence has settled it. A fresh dispatch inserts the row there, after the
// compile, so a workflow that will not compile still leaves no run behind. A run
// released from the queue already has a row, claimed at PENDING before this was
// called, and records only what release changed.
func (s *Server) dispatchToCluster(run store.Run, record func(store.Run) error, pinned func(ir []byte) error) error {
	owner, connectorID, argoInstanceID := run.OwnerID, run.ConnectorID, run.ArgoInstanceID
	ir, err := s.Store.Get(run.WorkflowID, owner)
	if err != nil {
		return err
	}
	// Asked of the bytes about to be compiled, before anything is created on the cluster
	// for them. Nil for a run that never waited, which has no earlier reading to hold to.
	if pinned != nil {
		if err := pinned(ir); err != nil {
			return err
		}
	}
	namespace, err := s.ephemeralNamespaceFor(owner, connectorID, argoInstanceID, run.ArgoNamespace, run.ActorID, run.ID)
	if err != nil {
		return err
	}
	run.ArgoNamespace = namespace

	// A run must submit a bare Argo Workflow so the connector actually executes it;
	// the compiler otherwise defaults a kindless IR to WorkflowTemplate, which only
	// registers a template and never runs. Override kind on a run-time copy of the
	// IR only; the stored workflow is left untouched.
	runIR, err := forceWorkflowKind(ir)
	if err != nil {
		return err
	}
	// Catch a step with no container image before dispatch, since Argo runs that one and fails it with no useful feedback.
	if err := compiler.ValidateRunnable(runIR); err != nil {
		return &badRequest{err}
	}
	manifest, err := compiler.Compile(runIR)
	if err != nil {
		return &badRequest{err}
	}
	// A run's Workflow is named after the run: unique across runs, so re-running a
	// workflow does not collide, and the same across deliveries of one run, so a
	// redelivered SubmitWorkflow is refused by the API server instead of starting a
	// second run nobody asked for. Safe
	// because the connector correlates status by the Workflow's uid, not its name.
	manifest, err = nameRunManifest(manifest, run.ID)
	if err != nil {
		return err
	}
	// Read off the row, so a run released from the queue is stamped with who queued it.
	stampAnnotations, stampLabels := runStamp(run)
	manifest, err = stampRunManifest(manifest, stampAnnotations, stampLabels, runAnnotationsOf(run))
	if err != nil {
		return err
	}
	// Stamp dagweave identity onto every workflow pod so the log pipeline (Vector ->
	// Loki) labels each stream with the same workflow id + owner (Loki tenant) that
	// LokiLogSource queries by. Argo copies spec.podMetadata.labels onto all pods.
	manifest, err = injectRunPodLabels(manifest, run.WorkflowID, owner)
	if err != nil {
		return err
	}

	// Runtime parameters: merge any caller-supplied params
	// over the compiled Workflow's spec.arguments.parameters (override by name,
	// append new), so a manual run/fire can parameterize the workflow without
	// editing it. A no-op when params is empty, keeping a param-free dispatch
	// byte-identical. This is the run path, which forceWorkflowKind guarantees is a
	// bare Workflow, so parameters live at spec.arguments.parameters.
	// Read back off the row and not passed in, so a released run merges the
	// same parameters it was accepted with.
	var params map[string]string
	if len(run.Params) > 0 {
		if err := json.Unmarshal(run.Params, &params); err != nil {
			return err
		}
	}
	manifest, err = mergeRunParameters(manifest, params)
	if err != nil {
		return err
	}
	manifest, err = setRunPriority(manifest, runPriority(run.Source, params))
	if err != nil {
		return err
	}

	// The files somebody attached when they started this run, written onto the
	// workflow's own artifact arguments: the text ones as Argo raw artifacts, the
	// rest as the s3 key the connector put them under, which is why the upload is
	// sent and acked here rather than at submit. Read off the row for the reason the
	// parameters are: a queued run is released with no request behind it. A name the
	// workflow does not declare is the caller's mistake, so it wears the same
	// badRequest ValidateRunnable above uses, not a 500.
	var rawArtifacts map[string]string
	if len(run.InputArtifacts) > 0 {
		if err := json.Unmarshal(run.InputArtifacts, &rawArtifacts); err != nil {
			return err
		}
	}
	var uploadArtifacts map[string]runFile
	if len(run.UploadArtifacts) > 0 {
		if err := json.Unmarshal(run.UploadArtifacts, &uploadArtifacts); err != nil {
			return err
		}
	}
	// Checked before the send, because a file already in somebody's bucket cannot be taken back by a refusal.
	if err := checkRunArtifactNames(manifest, uploadArtifacts); err != nil {
		return &badRequest{err}
	}
	keys, err := s.uploadRunArtifacts(owner, connectorID, argoInstanceID, namespace, run.ActorID, run.ID, uploadArtifacts)
	if err != nil {
		return err
	}
	manifest, err = mergeRunArtifacts(manifest, rawArtifacts, keys)
	if err != nil {
		return &badRequest{err}
	}
	// Before the admission check, so a missing parameter gets a message that names it plainly.
	if err := compiler.RunParamsSupplied(manifest); err != nil {
		return &badRequest{err}
	}
	// Asked of the bytes about to be sent, once every argument this run carries is on them.
	if err := compiler.ValidateArgoAccepts(manifest); err != nil {
		return &badRequest{err}
	}

	// Catalog deploy path: a run whose manifest references a
	// backing WorkflowTemplate by name (settings.workflowTemplateRef) needs that WFT
	// resident on the target cluster, or Argo rejects the Workflow at admission.
	// Apply each referenced WFT dagweave holds in the registry before the submit is
	// enqueued (same ordered per-connector buffer), skipping any already recorded as
	// installed. No-op when no registry is configured.
	if err := s.ensureTemplatesInstalled(owner, connectorID, argoInstanceID, namespace, manifest, run.TeamIDs); err != nil {
		return err
	}

	// A WorkflowTemplate kept in Git runs as the cluster has it, by reference.
	l, linked, err := s.linkOf(run.WorkflowID, owner)
	if err != nil {
		return err
	}
	if linked && isWorkflowTemplateKind(l.Kind) {
		if err := linkedNamespaceRefusal(ir, l, namespace); err != nil {
			return err
		}
		manifest, err = workflowTemplateRefRun(manifest, l, params, runArtifactNames(rawArtifacts, uploadArtifacts))
		if err != nil {
			return err
		}
	}

	if err := record(run); err != nil {
		return err
	}

	// The identity has to exist before the Workflow naming it does, so this waits
	// for the connector's ack. An empty name is a team that has approved no spec
	// for this target, which leaves the manifest exactly as it was.
	serviceAccount, err := s.provisionRunIdentity(owner, connectorID, argoInstanceID, namespace, run.ActorID, run.ID)
	if err != nil {
		return err
	}
	manifest, err = injectRunIdentity(manifest, serviceAccount, run.ID)
	if err != nil {
		return err
	}

	// Of the stored IR, not the manifest, which carries this run's own name and identity and so differs every time.
	irHash, err := compiler.IRContentHash(ir)
	if err != nil {
		return err
	}
	// Not in CreateRun: the identity injected just above is part of the bytes we send.
	if err := s.Runs.SetRunManifest(run.ID, owner, string(manifest), irHash); err != nil {
		return err
	}

	// The caller only gets a run id once the submit is on the durable queue.
	if err := s.Dispatcher.Enqueue(connectorID, &connectorv1.Command{
		CommandId: run.CommandID,
		Payload: &connectorv1.Command_SubmitWorkflow{
			SubmitWorkflow: &connectorv1.SubmitWorkflow{
				Target: &connectorv1.ResourceTarget{
					Namespace:      namespace,
					ArgoInstanceId: argoInstanceID,
				},
				ManifestYaml:    manifest,
				RunIdentityName: serviceAccount,
				RunAnnotations:  stampAnnotations,
				RunLabels:       stampLabels,
			},
		},
	}); err != nil {
		return err
	}

	return nil
}

// dispatchCronDeploy applies a stored CronWorkflow document to a connector-served
// cluster: it compiles the saved workflow IR kind-preservingly (so a CronWorkflow
// stays a CronWorkflow, unlike dispatchRun which forces a one-shot Workflow),
// applies any backing WorkflowTemplates it references first (so a reference node
// resolves), then enqueues an ApplyCronWorkflow command for Argo's own cron
// controller to schedule. Unlike a run there is no Run record: a CronWorkflow is
// a standing schedule, not a single execution; the runs it spawns arrive later via
// the connector's status reports. The connector must exist (owner-scoped) and be
// enrolled. A workflow that does not compile to a CronWorkflow is rejected as a
// badRequest (-> 400), since ApplyCronWorkflow only carries CronWorkflow manifests.
// teamIDs widens deploy-time WFT resolution to team-visible rows the caller can
// see; it is nil on any non-caller path and empty when
// TEAMS_ENABLED is off.
//
// The schedule is priced and recorded before it is applied. Argo fires the children
// itself and reports them back with nothing tying them to the schedule, so install
// time is the only point at which dagweave can say what this call commits the
// user to. It is the only
// point at which dagweave can refuse the target either, which is why the dispatch
// gate below is here and not on the handler.
func (s *Server) dispatchCronDeploy(owner, workflowID, connectorID, namespace, argoInstanceID, actorID string, teamIDs []string) error {
	c, err := s.dispatchConnector(connectorID, owner)
	if err != nil {
		return err
	}
	if !c.Enrolled {
		return errConnectorNotEnrolled
	}
	if isMachine(c) {
		return &badRequest{errMachineNeedsAPerson}
	}

	// In the order dispatchRun asks the same two questions, so a caller cannot tell a refused namespace from an offline cluster by which error comes back first.
	if err := s.authorizeDispatch(owner, connectorID, argoInstanceID, namespace, actorID, ""); err != nil {
		return err
	}

	ir, err := s.Store.Get(workflowID, owner)
	if err != nil {
		return err
	}

	// Kind-preserving compile: the stored IR's kind drives the manifest kind, so a
	// canvas saved as kind CronWorkflow emits a CronWorkflow (compiler.Compile is
	// kind-agnostic). No forceWorkflowKind here; that is the run path's override.
	manifest, err := compiler.Compile(ir)
	if err != nil {
		return &badRequest{err}
	}
	// The run path overwrites these on every dispatch; here there is nothing true to write.
	manifest, err = stripCronPodIdentity(manifest)
	if err != nil {
		return err
	}
	doc, ok := cronWorkflowDoc(manifest)
	if !ok {
		return &badRequest{errNotCronWorkflow}
	}
	if len(doc.Spec.Schedules) == 0 {
		return &badRequest{errNoSchedule}
	}
	// The run path asks this of the bytes it sends; a cron the cluster would refuse is otherwise stored and never runs.
	if err := compiler.ValidateArgoAccepts(manifest); err != nil {
		return &badRequest{err}
	}
	schedule := store.InstalledSchedule{
		OwnerID: owner, ArgoInstanceID: argoInstanceID, Namespace: namespace,
		Name: doc.Metadata.Name, ConnectorID: connectorID, WorkflowID: workflowID,
		Schedules: doc.Spec.Schedules, Timezone: &doc.Spec.Timezone, Suspended: &doc.Spec.Suspend,
	}
	schedule.RunsPerMonth, err = projectedRunsPerMonth(doc.Spec.Schedules, time.Now())
	if err != nil {
		return &badRequest{err}
	}
	// Apply any backing WorkflowTemplates the cron doc references (by name, via a
	// workflowTemplateRef/templateRef) before the cron doc lands, so Argo does not
	// reject the CronWorkflow for an absent template at admission, the same
	// depth-agnostic deploy path a run uses.
	if err := s.ensureTemplatesInstalled(owner, connectorID, argoInstanceID, namespace, manifest, teamIDs); err != nil {
		return err
	}

	cmdID, err := newCommandID()
	if err != nil {
		return err
	}
	// Before the enqueue: a failed deploy leaving a schedule counted that does not exist beats one existing that nobody counted, and the retry upserts the same key.
	if s.Schedules != nil {
		if err := s.Schedules.RecordSchedule(schedule); err != nil {
			return err
		}
	}
	return s.Dispatcher.Enqueue(connectorID, &connectorv1.Command{
		CommandId: cmdID,
		Payload: &connectorv1.Command_ApplyCronWorkflow{
			ApplyCronWorkflow: &connectorv1.ApplyCronWorkflow{
				Target: &connectorv1.ResourceTarget{
					Namespace:      namespace,
					ArgoInstanceId: argoInstanceID,
				},
				ManifestYaml: manifest,
			},
		},
	})
}

// cronDoc is the part of a compiled manifest the deploy path reads: enough to
// refuse a document that is not a CronWorkflow, and to name and price the one that
// is. The compiler only ever emits the plural spec.schedules, so the singular
// field Argo v4 dropped is not read here either.
type cronDoc struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Schedules []string `json:"schedules"`
		Timezone  string   `json:"timezone"`
		Suspend   bool     `json:"suspend"`
	} `json:"spec"`
}

// cronWorkflowDoc decodes a compiled manifest, reporting false unless its
// top-level kind is CronWorkflow, so the deploy-schedule path only ever enqueues
// ApplyCronWorkflow for an actual CronWorkflow document.
func cronWorkflowDoc(manifest []byte) (cronDoc, bool) {
	var doc cronDoc
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		return cronDoc{}, false
	}
	return doc, doc.Kind == workflowpkg.CronWorkflowKind
}

// applyAckTimeout bounds how long a catalog deploy/GC waits for the connector to
// acknowledge an apply/delete command it just enqueued. The
// connector mutates the cluster and streams the ack back over ReportStatus; a few
// seconds is plenty when it is connected. A var only so a test can sit through it.
var applyAckTimeout = 20 * time.Second

// awaitApplyAck enqueues an apply/delete command and, when the connector has a live
// command stream, waits for its ack. It reports both the ack
// and whether anything was in a position to answer:
//
//   - asked=false: no replica could reach the connector, so the command is only
//     buffered for a later reconnect and blocking would just time out. The caller
//     is as blind as it was before acks existed and behaves as it did then.
//   - asked=true, ack non-nil: the connector answered. ok=false is an observed
//     failure the caller surfaces.
//   - asked=true, ack nil: a live stream took the command and nothing came back
//     within applyAckTimeout. Send returning nil means the kernel accepted the
//     bytes, not that the cluster acted on them, so this says nothing either way
//     and a caller that treats it as success writes down something it does not
//     know.
//
// The waiter is registered before the command is enqueued so an ack can never race
// ahead of the registration, mirroring listClusterResources' AwaitList ordering.
func (s *Server) awaitApplyAck(connectorID, commandID string, cmd *connectorv1.Command) (ack *connectorv1.ApplyResourceResult, asked bool, err error) {
	// An enqueue error means nothing was recorded, so there is nothing to wait for.
	if !s.Dispatcher.CanReachConnector(connectorID) {
		return nil, false, s.Dispatcher.Enqueue(connectorID, cmd)
	}
	ch, release := s.Dispatcher.AwaitApply(connectorID, commandID)
	defer release()
	if err := s.Dispatcher.Enqueue(connectorID, cmd); err != nil {
		return nil, false, err
	}
	timer := time.NewTimer(applyAckTimeout)
	defer timer.Stop()
	select {
	case ack := <-ch:
		return ack, true, nil
	case <-timer.C:
		return nil, true, nil
	}
}

// ensureTemplatesInstalled applies each backing WorkflowTemplate the run manifest
// references (by name, via a workflowTemplateRef/templateRef) to the target
// cluster before the run's SubmitWorkflow is enqueued, so Argo does not reject the
// Workflow for an absent template at admission (catalog deploy
// path). For each referenced name that dagweave holds a body for in the registry
// and that is not already recorded as installed on this cluster target, it enqueues
// an ApplyWorkflowTemplate command and records the install. It is:
//   - a no-op when no registry is configured (s.Templates == nil), so the default
//     runtime dispatches the same as before;
//   - fire-and-forget (there is no apply-ack yet): a failed
//     apply surfaces as the subsequent SubmitWorkflow failing at admission;
//   - idempotent: a name already recorded as installed for this target is skipped,
//     so re-running a workflow does not re-apply its backing WFTs.
//
// A referenced name the registry does not hold (e.g. a pre-existing cluster
// template dagweave never authored) is left alone, since there is no body to apply.
// That is what normally happens to a cluster-scoped reference. The Inspector's
// "Cluster-scoped template" checkbox sits next to a free-text name, so the name
// usually belongs to a ClusterWorkflowTemplate somebody else put on the cluster
// and dagweave has nothing to install. The exception is a body already in the
// registry under that kind, which is what publishing an imported
// ClusterWorkflowTemplate canvas leaves behind; the connector takes the kind and
// clears the namespace for it, so that one does get installed. Either way the
// body's kind has to match the scope the reference asked for: checkTemplateScope
// refuses instead of installing the wrong object.
//
// teamIDs widens deploy-time resolution to team-visible WFTs owned by a team the
// caller belongs to: when the owner-exact GetTemplate
// misses, a team-visible body is applied instead, so a run/cron-deploy that
// references a teammate's team-visible WFT resolves on the cluster (mirroring the
// list/get read widening). It is nil on the system/event dispatch paths
// (cron scheduler, webhook, github receiver), which have no caller session, keeping those
// byte-identical to owner-exact, and empty whenever TEAMS_ENABLED is off (the
// caller-bearing paths thread callerTeamIDs, which returns nil then). The install
// is still recorded under the dispatching owner's cluster target (owner + argo +
// namespace + minted name + content hash + cluster scope), which is the correct
// key regardless of which team's row supplied the body.
//
// Precondition: (argoInstanceID, namespace) is a target somebody has already been
// authorised to dispatch to. This applies objects to a cluster and asks nobody
// anything, so a caller that has not passed the funnel gate installs into a
// namespace nobody granted. Both callers sit downstream of one:
// dispatchToCluster behind dispatchRun/checkRanked, dispatchCronDeploy behind its
// own authorizeDispatch. A third caller has to prove the same thing and add itself
// to template_install_callers_test.go, which is what holds this in place and why
// the argument is not a type the compiler could check.
func (s *Server) ensureTemplatesInstalled(owner, connectorID, argoInstanceID, namespace string, manifest []byte, teamIDs []string) error {
	if s.Templates == nil {
		return nil
	}
	fromGit, err := s.gitLinkedTemplateNames(owner)
	if err != nil {
		return err
	}
	for _, ref := range referencedTemplates(manifest) {
		name := ref.name
		// Argo CD applies this one from Git; installing ours would fight it.
		if fromGit[name] {
			continue
		}
		body, err := s.Templates.GetTemplate(owner, name)
		if errors.Is(err, store.ErrNotFound) && len(teamIDs) > 0 {
			body, err = s.Templates.GetTeamTemplate(name, teamIDs)
		}
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue // not a dagweave-registered WFT; nothing to apply.
			}
			return err
		}
		if err := checkTemplateScope(ref, body); err != nil {
			return err
		}
		installNamespace := namespace
		if ref.clusterScope {
			installNamespace = "" // the object is in no namespace; saying otherwise misfiles the record.
		}
		hash, err := compiler.ChildContentHash(body)
		if err != nil {
			return err
		}
		installed, err := s.Templates.TemplateInstalled(owner, argoInstanceID, installNamespace, name, hash, ref.clusterScope)
		if err != nil {
			return err
		}
		if installed {
			continue
		}
		// Taken after the hash, which reads the body as stored.
		applyBody, err := setManifestName(body, name)
		if err != nil {
			return err
		}
		applyBody, err = stripTemplatePodIdentity(applyBody)
		if err != nil {
			return err
		}
		// A registry body is stored as written, not compiled, so the compile's strip never saw it.
		applyBody, err = compiler.StripReservedMetadata(applyBody)
		if err != nil {
			return err
		}
		cmdID, err := newCommandID()
		if err != nil {
			return err
		}
		// Wait for the connector to actually apply the WFT when it is connected, so a
		// real apply failure surfaces here (as the deploy error) instead of later as a
		// cryptic SubmitWorkflow admission failure. With no live
		// stream this falls back to the prior fire-and-forget record.
		ack, asked, err := s.awaitApplyAck(connectorID, cmdID, &connectorv1.Command{
			CommandId: cmdID,
			Payload: &connectorv1.Command_ApplyWorkflowTemplate{
				ApplyWorkflowTemplate: &connectorv1.ApplyWorkflowTemplate{
					Target: &connectorv1.ResourceTarget{
						Namespace:      installNamespace,
						ArgoInstanceId: argoInstanceID,
					},
					ManifestYaml: applyBody,
				},
			},
		})
		if err != nil {
			return err
		}
		if ack != nil && !ack.GetOk() {
			return &clusterRefused{fmt.Errorf("Couldn't install the WorkflowTemplate %q on the cluster: %s", name, explainApplyRefusal(ack.GetError()))}
		}
		// Recording silence as an install is what only an edit to the body can undo.
		if asked && ack == nil {
			return fmt.Errorf("%w, %q. Nothing was run. Try again once the cluster is answering.", errApplyNotConfirmed, name)
		}
		if err := s.Templates.RecordTemplateInstall(owner, argoInstanceID, installNamespace, name, hash, ref.clusterScope); err != nil {
			return err
		}
	}
	return nil
}

// setManifestName returns a registry body with metadata.name set to name. The
// registry keeps each body as authored (a catalog item under its item id, a
// published canvas under the canvas name) while a reference names the minted
// base-vN, so applying the body verbatim puts the object on the cluster under a
// name Argo never looks for, and the run dies at template resolution.
//
// Only metadata.name moves. spec.entrypoint and the inner template names are what
// the reference's template field points at, so renaming those the way
// compiler.RenameChildren does for a decomposed child would break the ref this is
// here to fix. Everything else stays, kind included: a ClusterWorkflowTemplate has
// to apply as one.
func setManifestName(body []byte, name string) ([]byte, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("parse template body: %w", err)
	}
	meta, ok := doc["metadata"].(map[string]any)
	if !ok {
		meta = map[string]any{}
		doc["metadata"] = meta
	}
	// A body that already answers to the name goes to the cluster byte for byte.
	if cur, _ := meta["name"].(string); cur == name {
		return body, nil
	}
	meta["name"] = name
	return yaml.Marshal(doc)
}

// kindClusterWorkflowTemplate is the Argo kind a cluster-scoped reference resolves.
const kindClusterWorkflowTemplate = "ClusterWorkflowTemplate"

// checkTemplateScope refuses to deploy a registry body whose kind disagrees with
// the scope the reference asked for. The registry holds a body of one definite
// kind and the reference wants one definite scope; applying either for the other
// creates an object at a scope nothing is looking in, so the run fails at template
// resolution anyway, but with the install recorded, so no retry ever fixes it.
// Refusing here says which of the two is wrong while the author can still see the
// reference that caused it.
func checkTemplateScope(ref templateRef, body []byte) error {
	kind, ok := manifestKind(body)
	if !ok || kind == "" {
		return nil // nothing read; leave the historical namespaced assumption alone.
	}
	bodyIsCluster := kind == kindClusterWorkflowTemplate
	if bodyIsCluster == ref.clusterScope {
		return nil
	}
	if ref.clusterScope {
		return &badRequest{fmt.Errorf("%q is a %s, not a ClusterWorkflowTemplate. Untick \"Cluster-scoped (ClusterWorkflowTemplate)\" on this step.", ref.name, kind)}
	}
	return &badRequest{fmt.Errorf("%q is a ClusterWorkflowTemplate. Tick \"Cluster-scoped (ClusterWorkflowTemplate)\" on this step.", ref.name)}
}

// templateRef is one template reference found in a compiled manifest: the name it
// names, and whether Argo resolves that name as a ClusterWorkflowTemplate rather
// than a WorkflowTemplate in the run's namespace. The pair is the identity: the
// same name at the two scopes is two different objects on the cluster.
type templateRef struct {
	name         string
	clusterScope bool
}

// referencedTemplates walks a compiled manifest and returns the distinct template
// references it makes (the name and clusterScope under any workflowTemplateRef or
// templateRef object). Order is deterministic (first appearance); duplicates
// collapse on the (name, scope) pair, so a manifest that references the same name
// both ways yields both.
func referencedTemplates(manifest []byte) []templateRef {
	var doc any
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		return nil
	}
	seen := map[templateRef]bool{}
	var out []templateRef
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for _, key := range []string{"workflowTemplateRef", "templateRef"} {
				obj, ok := t[key].(map[string]any)
				if !ok {
					continue
				}
				name, _ := obj["name"].(string)
				if name == "" {
					continue
				}
				cs, _ := obj["clusterScope"].(bool)
				ref := templateRef{name: name, clusterScope: cs}
				if !seen[ref] {
					seen[ref] = true
					out = append(out, ref)
				}
			}
			for _, child := range t {
				walk(child)
			}
		case []any:
			for _, child := range t {
				walk(child)
			}
		}
	}
	walk(doc)
	return out
}

// referencedTemplateNames is referencedTemplates narrowed to the namespace-scoped
// names, for the reverse index that answers "which workflows use this WorkflowTemplate".
// A cluster-scoped reference names a different object that happens to share a
// spelling, so counting it here would let it protect a namespaced template from GC.
func referencedTemplateNames(manifest []byte) []string {
	var out []string
	for _, ref := range referencedTemplates(manifest) {
		if !ref.clusterScope {
			out = append(out, ref.name)
		}
	}
	return out
}

// gcInstalledTemplates is the mirror of the ensureTemplatesInstalled deploy path:
// reference-counted cleanup of cluster WorkflowTemplates
// dagweave installed on the owner's behalf (recorded in installed_templates) that
// no workflow references anymore. For each install record it deletes the cluster
// WFT via a Command_DeleteResource to the connector serving that target and removes
// the install record, but only under conservative guards, because a wrongly
// deleted template breaks a live run while a leaked one is inert:
//   - no-op when no registry is configured (s.Templates == nil), mirroring deploy;
//   - only ever touches names recorded in installed_templates for the exact (owner,
//     argoInstance, namespace) target, never a resource dagweave did not install;
//   - skips a name still referenced by any of the owner's workflows (the reverse
//     index that is the ref-count source of truth, read once for
//     the whole owner and not one UsedBy per record);
//   - skips a name on any (argoInstance, namespace) target with a non-terminal run,
//     since a submitted Workflow still needs its backing WFT until the run ends;
//   - skips a target no connector currently serves, read once for the whole owner
//     and tested ahead of the vetted query: a record nobody can reach is never
//     collected, so asking about it buys nothing and costs a round trip on every
//     sweep;
//   - never GC's a vetted/global catalog WFT (TemplateVetted);
//   - never GC's a cluster-scoped install. UsedBy counts one owner's workflows,
//     and a ClusterWorkflowTemplate is readable from every namespace on the
//     cluster, so that count is not evidence nobody is using it. The record stays
//     and the object stays; a leaked one is inert, a wrongly deleted one breaks
//     workflows dagweave cannot see;
//   - skips a name whose body has left the registry, leaving the record for a
//     later sweep and not orphaning it.
//
// It is best-effort/fire-and-forget like the deploy path (there is no delete ack
// yet): a failed delete surfaces only as a leaked-but-inert
// cluster WFT. Callers run it after a workflow's template refs change (save) or a
// workflow is deleted.
//
// teamIDs widens the body lookup to team-visible WFTs owned by a team the caller
// belongs to, mirroring the deploy-path widening in
// ensureTemplatesInstalled: when the owner-exact GetTemplate misses, a cross-team
// installed template is resolved via GetTeamTemplate so it can be reclaimed rather
// than skipped (a benign leak otherwise). It is empty whenever TEAMS_ENABLED is off
// (callers thread callerTeamIDs, which returns nil then), keeping the teams-off path
// byte-identical to owner-exact.
func (s *Server) gcInstalledTemplates(owner string, teamIDs []string) error {
	if s.Templates == nil {
		return nil
	}
	installed, err := s.Templates.ListInstalledTemplates(owner)
	if err != nil {
		return err
	}
	if len(installed) == 0 {
		return nil
	}
	activeTargets, err := s.activeRunTargets(owner)
	if err != nil {
		return err
	}
	referencedNames, err := s.Templates.ListReferencedTemplateNames(owner)
	if err != nil {
		return err
	}
	referenced := make(map[string]bool, len(referencedNames))
	for _, name := range referencedNames {
		referenced[name] = true
	}
	// Argo CD owns these on the cluster, so they are never dagweave's to delete.
	fromGit, err := s.gitLinkedTemplateNames(owner)
	if err != nil {
		return err
	}
	for name := range fromGit {
		referenced[name] = true
	}
	servedBy := s.connectorsByTarget(owner)
	for _, it := range installed {
		if it.ClusterScope {
			continue // owner-scoped ref counting cannot speak for a cluster-wide object.
		}
		// Still referenced by one of the owner's workflows: keep it.
		if referenced[it.WFTName] {
			continue
		}
		// A non-terminal run on this target may still need the backing WFT.
		if activeTargets[runTarget{argoInstanceID: it.ArgoInstanceID, namespace: it.Namespace}] {
			continue
		}
		// No connector serves the target: nothing to deliver a delete to, and the vetted answer cannot change that.
		connectorID, ok := servedBy[runTarget{argoInstanceID: it.ArgoInstanceID, namespace: it.Namespace}]
		if !ok {
			continue
		}
		// A vetted template is protected from GC, but only a user-promoted building
		// block, not a catalog-backed one. The resolve seam
		// (catalog_resolve.go) marks every base-vN it mints from the catalog vetted,
		// so a blanket vetted-skip would strand unreferenced OLD catalog versions in
		// the cluster forever. A catalog-backed template is
		// therefore held only by the reference-count + active-run guards above (which
		// it already passed to reach here): an unreferenced old catalog version is
		// reclaimed, while the current/in-use version is spared by UsedBy. Only a
		// vetted template that is NOT catalog-backed keeps its unconditional skip.
		if !isCatalogBackedTemplate(it.WFTName) {
			vetted, err := s.Templates.TemplateVetted(owner, it.WFTName)
			if err != nil {
				return err
			}
			if vetted {
				continue
			}
		}
		// The stored WFT body identifies the object to delete (apiVersion/kind/name);
		// if it has left the registry there is nothing to delete against, so skip.
		body, err := s.Templates.GetTemplate(owner, it.WFTName)
		if errors.Is(err, store.ErrNotFound) && len(teamIDs) > 0 {
			body, err = s.Templates.GetTeamTemplate(it.WFTName, teamIDs)
		}
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			return err
		}
		// The object carries the minted name the install gave it, not the authored one.
		delBody, err := setManifestName(body, it.WFTName)
		if err != nil {
			return err
		}
		cmdID, err := newCommandID()
		if err != nil {
			return err
		}
		// Confirm the connector actually deleted the cluster WFT when it is connected.
		// A failed delete means the object is still resident, so
		// keep the install record and let a later sweep retry and not orphaning it,
		// the same conservative "leave the record" stance the guards above take. With
		// no live stream nobody was asked, and that alone falls back to the optimistic drop.
		ack, asked, err := s.awaitApplyAck(connectorID, cmdID, &connectorv1.Command{
			CommandId: cmdID,
			Payload: &connectorv1.Command_DeleteResource{
				DeleteResource: &connectorv1.DeleteResource{
					Target: &connectorv1.ResourceTarget{
						Namespace:      it.Namespace,
						ArgoInstanceId: it.ArgoInstanceID,
					},
					ManifestYaml: delBody,
				},
			},
		})
		if err != nil {
			return err
		}
		if ack != nil && !ack.GetOk() {
			continue
		}
		// Silence leaves the object resident too, and forgetting it is what no sweep undoes.
		if asked && ack == nil {
			continue
		}
		if err := s.Templates.DeleteTemplateInstall(owner, it.ArgoInstanceID, it.Namespace, it.WFTName, it.ContentHash, it.ClusterScope); err != nil {
			return err
		}
	}
	return nil
}

// isCatalogBackedTemplate reports whether an installed WFT name is a version of a
// dagweave catalog item. The resolve seam mints catalog templates via
// ResolveOrMint(owner, item.ID, ...), which forms the name as "<item.ID>-vN", so
// stripping the version suffix yields the base, and a base that equals some
// catalog.List() item ID is catalog-backed. GC uses this to distinguish a vetted
// catalog building block (safe to reclaim once unreferenced) from a user-promoted
// vetted template (always kept).
func isCatalogBackedTemplate(name string) bool {
	base, ok := baseFromVersionedName(name)
	if !ok {
		return false
	}
	for _, item := range catalog.List() {
		if item.ID == base {
			return true
		}
	}
	return false
}

// baseFromVersionedName strips the trailing "-vN" version suffix that ResolveOrMint
// appends (name = fmt.Sprintf("%s-v%d", base, version)), returning the base and
// whether the name carried a well-formed numeric version suffix. It splits on the
// LAST "-v" so a base that itself contains "-v" is handled correctly.
func baseFromVersionedName(name string) (string, bool) {
	i := strings.LastIndex(name, "-v")
	if i < 0 {
		return "", false
	}
	digits := name[i+2:]
	if digits == "" {
		return "", false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return name[:i], true
}

// runTarget identifies one cluster target (argo instance + namespace) a run
// dispatches to, used to index which targets currently have a non-terminal run.
type runTarget struct {
	argoInstanceID string
	namespace      string
}

// activeRunTargets returns the set of (argoInstance, namespace) targets the owner
// has a non-terminal (PENDING/RUNNING/unknown) run against, so GC can conservatively
// spare every WFT on a target with a run still in flight.
//
// It reads distinct locations rather than runs. The answer is a set of targets and
// the test below reads four scalars, so two runs agreeing on all four say the same
// thing twice and the second one cannot change the outcome, which is what lets the
// database collapse them before the wire. The predicate is unchanged: the GC
// must see every place a run is, and a LIMIT here collects a template a live run
// still needs.
func (s *Server) activeRunTargets(owner string) (map[runTarget]bool, error) {
	locations, err := s.Runs.ListRunLocations(owner)
	if err != nil {
		return nil, err
	}
	out := map[runTarget]bool{}
	for _, l := range locations {
		// GC spares targets dagweave has work on; a cluster run it never sent is not that.
		if l.Adopted || isTerminalRunPhase(l.Phase) {
			continue
		}
		out[runTarget{argoInstanceID: l.ArgoInstanceID, namespace: l.ArgoNamespace}] = true
	}
	return out, nil
}

// isTerminalRunPhase reports whether a run phase is terminal (the run no longer
// needs its backing templates). Anything else, including PENDING, RUNNING and an
// empty/unknown phase, is treated as active so GC errs toward not deleting.
func isTerminalRunPhase(phase string) bool {
	switch strings.ToUpper(strings.TrimSpace(phase)) {
	case "SUCCEEDED", "FAILED", "ERROR", store.PhaseSuperseded:
		return true
	}
	return false
}

// connectorsByTarget maps every (argoInstance, namespace) the owner's connectors
// currently serve to the id of one that serves it, so GC can route a DeleteResource
// to somebody who can reach the target. Read once a sweep and not once a record:
// which connector serves a target does not depend on which record is asking, the
// same as for the reverse index. The key is the target and not the name, because one name
// installed on two targets gets two different answers.
//
// A failed read yields an empty map, which reads as "nothing is served" and keeps
// every record, the same conservative answer the per-record lookup gave.
func (s *Server) connectorsByTarget(owner string) map[runTarget]string {
	conns, err := s.Connectors.ListConnectors(owner)
	if err != nil {
		return nil
	}
	out := make(map[runTarget]string, len(conns))
	for _, c := range conns {
		// Garbage collection is automation, and a laptop is never its target.
		if isMachine(c) {
			continue
		}
		for _, si := range c.ServedInstances {
			// First writer wins, matching the per-record scan's first match in the same order.
			t := runTarget{argoInstanceID: si.ArgoInstanceID, namespace: si.Namespace}
			if _, seen := out[t]; !seen {
				out[t] = c.ID
			}
		}
	}
	return out
}

// maxRankedClusters bounds a ranking. Nobody ranks twenty clusters, and every
// entry is a connector read on every sweep of every waiting run.
const maxRankedClusters = 10

// cleanRanking trims a submitted ranking and rejects one that cannot be honoured.
// A duplicate cluster is dropped rather than refused: ranking the same cluster
// first and third means the same thing as ranking it first.
func cleanRanking(in []store.RunTarget) ([]store.RunTarget, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > maxRankedClusters {
		return nil, fmt.Errorf("rank at most %d clusters", maxRankedClusters)
	}
	out := make([]store.RunTarget, 0, len(in))
	seen := map[store.RunTarget]bool{}
	for _, t := range in {
		t.ConnectorID = strings.TrimSpace(t.ConnectorID)
		t.Namespace = strings.TrimSpace(t.Namespace)
		t.ArgoInstanceID = strings.TrimSpace(t.ArgoInstanceID)
		if t.ConnectorID == "" || t.Namespace == "" {
			return nil, errors.New("every ranked cluster needs a connectorId and a namespace")
		}
		if seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out, nil
}

// runWorkflow is the ad-hoc HTTP entry point: POST /api/workflows/{id}/run. It
// validates the request body and delegates to dispatchRun with no trigger.
func (s *Server) runWorkflow(w http.ResponseWriter, r *http.Request) {
	owner := s.ownerID(r)
	workflowID := r.PathValue("id")

	_, obj, err := store.OwnedWorkflow(s.Store, workflowID, owner)
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowRun, "workflow", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowRun, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}

	var req runWorkflowRequest
	body, err := readBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	req.ConnectorID = strings.TrimSpace(req.ConnectorID)
	req.Namespace = strings.TrimSpace(req.Namespace)
	req.ArgoInstanceID = strings.TrimSpace(req.ArgoInstanceID)
	ranked, err := cleanRanking(req.Clusters)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// The ranking's first choice is what the run is labelled with until it goes out.
	if len(ranked) > 0 {
		req.ConnectorID, req.ArgoInstanceID, req.Namespace = ranked[0].ConnectorID, ranked[0].ArgoInstanceID, ranked[0].Namespace
	}
	if req.ConnectorID == "" {
		writeError(w, http.StatusBadRequest, errors.New("connectorId is required"))
		return
	}
	if req.Namespace == "" {
		writeError(w, http.StatusBadRequest, errors.New("namespace is required"))
		return
	}
	if err := checkRunAnnotations(req.Annotations); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	// An upload's limits are properties of the upload: no workflow, no cluster, no row.
	inputArtifacts, err := checkInputArtifacts(req.InputArtifacts)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// The files already in the store, which arrive as a signature over where rather than as bytes.
	inputArtifacts, err = s.addInputHandles(inputArtifacts, req.InputHandles,
		owner, workflowID, req.ConnectorID, req.ArgoInstanceID, len(ranked) > 0)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	// Ad-hoc run: source "manual", actor the firing user (empty when auth is off).
	// A test run (the builder's sample-data panel) records source "test" instead, so
	// the run is a normal run everywhere but is clearly labelled as a test in the UI
	// and provenance. Caller-bearing path: thread the caller's
	// team ids so a referenced team-visible WFT resolves at deploy time.
	source := "manual"
	if req.Test {
		source = store.RunSourceTest
	}
	teamIDs, err := s.callerTeamIDs(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if req.ParentRunID != "" {
		parent, obj, err := store.OwnedRun(s.Runs, req.ParentRunID, owner)
		if err != nil {
			writeSentinelErr(w, err)
			return
		}
		if err := s.authorize(r, authz.ActionRunRead, obj); err != nil {
			writeAuthzErr(w, err)
			return
		}
		if err := s.requireMaySeeRun(r, parent); err != nil {
			writeSentinelErr(w, err)
			return
		}
	}
	origin := runOrigin{principal: principalOf(r), annotations: req.Annotations}
	runID, err := s.dispatchRunFrom(origin, owner, workflowID, req.ConnectorID, req.Namespace, req.ArgoInstanceID, "", source, s.actorID(r), teamIDs, req.Params, inputArtifacts, req.Test, ranked)
	if err != nil {
		writeDispatchErr(w, err)
		return
	}
	if req.ParentRunID != "" {
		if err := s.Runs.SetRunParent(runID, owner, req.ParentRunID); err != nil {
			log.Printf("link run %s to parent %s: %v", runID, req.ParentRunID, err)
		}
	}
	s.recordAudit(r, owner, auditActionWorkflowRun, store.AuditOutcomeSuccess, "workflow", workflowID,
		map[string]string{"runId": runID, "connectorId": req.ConnectorID})
	writeJSON(w, http.StatusOK, map[string]string{"runId": runID})
}

var errRerunAdopted = errors.New("Dagweave didn't start this run, so it can't re-run it. Run its workflow instead.")

// rerunRun is the HTTP entry point: POST /api/runs/{id}/rerun. It re-dispatches a
// fresh run of the SAME workflow the given run executed, reusing that run's
// connector, namespace, argo instance and runtime parameters, so an author who
// fixed the failure can retry from the (otherwise read-only, Close-only) run view
// without re-entering anything. It is gated by the same
// workflow:run permission as launching the workflow. A rerun of a test run stays a
// test (source "test": metrics-excluded); a rerun of any other run is
// recorded as a fresh manual run fired by the current user. If the original
// workflow no longer exists, dispatchRun surfaces a clean 404 rather than crashing.
func (s *Server) rerunRun(w http.ResponseWriter, r *http.Request) {
	owner := s.ownerID(r)
	runID := r.PathValue("id")

	// Load the original run (owner-scoped) to recover what to re-dispatch.
	orig, err := s.Runs.GetRun(runID, owner)
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowRun, "run", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.requireMaySeeRun(r, orig); err != nil {
		s.refuseUnread(r, authz.ActionWorkflowRun, "run", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	// A schedule's run can name its workflow now, and re-running would start a one-shot copy nobody asked for.
	if orig.Adopted {
		writeError(w, http.StatusConflict, errRerunAdopted)
		return
	}

	// Same gate as running the workflow directly.
	if err := s.authorize(r, authz.ActionWorkflowRun, orig.WorkflowObject()); err != nil {
		writeAuthzErr(w, err)
		return
	}

	// Reproduce the original run's runtime parameters.
	var params map[string]string
	if len(orig.Params) > 0 {
		if err := json.Unmarshal(orig.Params, &params); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}

	// The run page's drawer may change values of the parameters the run started with, and nothing else.
	var edits struct {
		Params map[string]string `json:"params"`
	}
	if body, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20)); len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &edits); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("The re-run body is not valid JSON."))
			return
		}
	}
	for name, v := range edits.Params {
		if _, known := params[name]; !known {
			writeError(w, http.StatusBadRequest, fmt.Errorf("This run has no parameter %q to change.", name))
			return
		}
		params[name] = v
	}

	// And the files it was started with, or the rerun submits a spec Argo refuses.
	inputArtifacts, err := runFiles(orig)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := checkRerunnableFiles(inputArtifacts); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}

	// A rerun of a test stays a test (metrics-excluded); anything else
	// reruns as a manual run. orig.Test is the marker; the Source fallback keeps a
	// legacy pre-migration test run (Test=false, source="test") a test on rerun.
	isTest := orig.Test || orig.Source == store.RunSourceTest
	source := "manual"
	if isTest {
		source = store.RunSourceTest
	}

	teamIDs, err := s.callerTeamIDs(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// A rerun keeps the ranking and the caller's annotations; the stamp names the rerunner.
	origin := runOrigin{principal: principalOf(r), annotations: runAnnotationsOf(orig)}
	newRunID, err := s.dispatchRunFrom(origin, owner, orig.WorkflowID, orig.ConnectorID, orig.ArgoNamespace, orig.ArgoInstanceID, "", source, s.actorID(r), teamIDs, params, inputArtifacts, isTest, store.DecodePlacement(orig.Placement).Ranked)
	if err != nil {
		writeDispatchErr(w, err)
		return
	}
	s.recordAudit(r, owner, auditActionWorkflowRun, store.AuditOutcomeSuccess, "workflow", orig.WorkflowID,
		map[string]string{"runId": newRunID, "connectorId": orig.ConnectorID, "rerunOf": runID})
	writeJSON(w, http.StatusOK, map[string]string{"runId": newRunID})
}

// errRunNotQueued is returned when cancel is asked for a run that is no longer
// waiting. It maps to a 409.
var errRunNotQueued = errors.New("This run has already gone to its cluster, so it can't be cancelled. Stop it instead.")

// cancelRun is POST /api/runs/{id}/cancel: give up on a run still waiting in the
// queue. It is gated by the same workflow:run permission as starting the run,
// because the only runs it reaches are ones that have not started.
//
// Cancelling talks to no cluster, and cannot: a queued run has no Workflow
// object, no Argo identity and no command, so there is nothing out there to
// terminate. It takes the row away and does not park it in a cancelled phase,
// because the run never executed, and leaving it would put a non-execution in the
// execution history. Who cancelled what is
// already the audit log's job.
//
// A run that has been dispatched is a 409, not a silent no-op: stopping one of
// those means reaching the cluster it is running on, which this does not do.
func (s *Server) cancelRun(w http.ResponseWriter, r *http.Request) {
	owner := s.ownerID(r)
	runID := r.PathValue("id")

	run, err := s.Runs.GetRun(runID, owner)
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowRun, "run", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.requireMaySeeRun(r, run); err != nil {
		s.refuseUnread(r, authz.ActionWorkflowRun, "run", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowRun, run.WorkflowObject()); err != nil {
		writeAuthzErr(w, err)
		return
	}

	// The phase predicate inside the delete is the real gate; the read above only decides the status code.
	if err := s.Runs.DeleteQueuedRun(runID, owner); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusConflict, errRunNotQueued)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, owner, auditActionRunCancel, store.AuditOutcomeSuccess, "run", runID,
		map[string]string{"workflowId": run.WorkflowID})
	w.WriteHeader(http.StatusNoContent)
}

// deploySchedule is the HTTP entry point: POST /api/workflows/{id}/deploy-schedule.
// It validates the request body (same shape as run: connector + namespace) and
// delegates to dispatchCronDeploy, applying the saved CronWorkflow document (and its
// backing WorkflowTemplates) to the target cluster.
func (s *Server) deploySchedule(w http.ResponseWriter, r *http.Request) {
	owner := s.ownerID(r)
	workflowID := r.PathValue("id")

	_, obj, err := store.OwnedWorkflow(s.Store, workflowID, owner)
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowRun, "workflow", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowRun, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if _, linked, err := s.linkOf(workflowID, owner); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	} else if linked {
		writeError(w, http.StatusConflict, errors.New("This schedule comes from Git, so your GitOps tool puts it on the cluster, not Dagweave."))
		return
	}

	var req runWorkflowRequest
	body, err := readBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	req.ConnectorID = strings.TrimSpace(req.ConnectorID)
	req.Namespace = strings.TrimSpace(req.Namespace)
	req.ArgoInstanceID = strings.TrimSpace(req.ArgoInstanceID)
	if req.ConnectorID == "" {
		writeError(w, http.StatusBadRequest, errors.New("connectorId is required"))
		return
	}
	if req.Namespace == "" {
		writeError(w, http.StatusBadRequest, errors.New("namespace is required"))
		return
	}

	// Caller-bearing path: thread the caller's team ids so a referenced team-visible
	// WFT resolves at deploy time.
	teamIDs, err := s.callerTeamIDs(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.dispatchCronDeploy(owner, workflowID, req.ConnectorID, req.Namespace, req.ArgoInstanceID, s.actorID(r), teamIDs); err != nil {
		writeDispatchErr(w, err)
		return
	}
	s.recordAudit(r, owner, auditActionWorkflowRun, store.AuditOutcomeSuccess, "workflow", workflowID,
		map[string]string{"connectorId": req.ConnectorID, "action": "deploy-schedule"})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deployed"})
}

// actorID is the id of the user driving the request, for recording who fired a
// manual run. Empty when auth is off (no user in context).
func (s *Server) actorID(r *http.Request) string {
	if u, ok := userFromContext(r.Context()); ok {
		return u.ID
	}
	return ""
}

// forceWorkflowKind returns a copy of the raw IR with its top-level kind set to
// Argo's Workflow kind, so compiler.Compile emits a runnable Workflow rather than
// the default WorkflowTemplate. It edits the IR as a generic map so fields the Go
// IR type does not model are preserved verbatim.
func forceWorkflowKind(raw []byte) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	kind, err := json.Marshal(workflowpkg.WorkflowKind)
	if err != nil {
		return nil, err
	}
	doc["kind"] = kind
	return json.Marshal(doc)
}

// nameRunManifest names a compiled run manifest's Workflow after the run: the
// compiler's sanitised name, then the run id. It replaces both a fixed
// metadata.name, which every run of one workflow would share, and a
// metadata.generateName, which names nothing until the API server has already
// created the object. Naming the object is the whole of what makes a resubmit
// idempotent: the queue is at-least-once, dagweave cannot trust its own memory
// of what it delivered, and a name is the only key the API server will enforce
// on our behalf.
func nameRunManifest(manifest []byte, runID string) ([]byte, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		return nil, err
	}
	meta, ok := doc["metadata"].(map[string]any)
	if !ok {
		meta = map[string]any{}
		doc["metadata"] = meta
	}
	prefix, _ := meta["name"].(string)
	if prefix == "" {
		// An imported Workflow compiles to generateName and no name.
		gen, _ := meta["generateName"].(string)
		prefix = strings.TrimRight(gen, "-")
	}
	// Truncate the prefix, never the id: the id is the part that has to stay unique.
	if budget := maxLabelValue - len(runID) - 1; len(prefix) > budget {
		prefix = strings.TrimRight(prefix[:budget], "-")
	}
	delete(meta, "generateName")
	meta["name"] = runID
	if prefix != "" {
		meta["name"] = prefix + "-" + runID
	}
	return yaml.Marshal(doc)
}

// injectRunPodLabels stamps dagweave's workflow id and owner id onto every pod
// Argo creates for this run, via spec.podMetadata.labels (Argo propagates that map
// to all workflow pods). The log-collection Vector DaemonSet promotes these labels
// so each Loki stream is labelled with the same workflow id LokiLogSource queries
// by, under the owning team as the Loki tenant. Existing podMetadata labels are
// preserved. Values are dagweave-internal ids (hex) so they satisfy the k8s
// label-value charset/length rules.
func injectRunPodLabels(manifest []byte, workflowID, ownerID string) ([]byte, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		return nil, err
	}
	spec, ok := doc["spec"].(map[string]any)
	if !ok {
		return manifest, nil
	}
	podMeta, ok := spec["podMetadata"].(map[string]any)
	if !ok {
		podMeta = map[string]any{}
		spec["podMetadata"] = podMeta
	}
	labels, ok := podMeta["labels"].(map[string]any)
	if !ok {
		labels = map[string]any{}
		podMeta["labels"] = labels
	}
	labels[podLabelWorkflowID] = workflowID
	labels[podLabelOwnerID] = ownerID
	return yaml.Marshal(doc)
}

// The two pod labels dagweave stamps for itself. The owner id is the Loki tenant
// the connector's Vector sink writes under; the workflow id is the stream LokiLogSource
// reads. Neither means anything if an author can type them onto a canvas.
const (
	podLabelWorkflowID = "dagweave.io/workflow-id"
	podLabelOwnerID    = "dagweave.io/owner-id"
)

// stripCronPodIdentity removes dagweave's own two pod labels from a compiled
// CronWorkflow, which is how the cron path refuses to let an author set them.
// A CronWorkflow keeps pod labels at spec.workflowSpec.podMetadata.labels rather
// than the run path's spec.podMetadata.labels, and the compiler copies
// settings.podMetadata there verbatim, so without this a hand-set schedule picks
// the Loki tenant its logs go under and the stream they join. dagweave writes
// nothing back: a schedule's children arrive as adopted runs holding no workflow
// id, so there is no value to stamp yet, and shipping them under an empty
// one would put them in a bucket that node id alone addresses. Labels the author
// owns are left alone.
func stripCronPodIdentity(manifest []byte) ([]byte, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		return nil, err
	}
	spec, ok := doc["spec"].(map[string]any)
	if !ok {
		return manifest, nil
	}
	wfSpec, ok := spec["workflowSpec"].(map[string]any)
	if !ok {
		return manifest, nil
	}
	if !stripPodIdentityLabels(wfSpec) {
		return manifest, nil
	}
	return yaml.Marshal(doc)
}

// stripPodIdentityLabels deletes dagweave's two labels from spec.podMetadata.labels
// and reports whether it removed either, so a caller with nothing to strip can hand
// back the bytes it was given rather than a re-marshalled copy of them. An emptied
// labels map takes podMetadata with it: podMetadata is a key a templateReferencing
// Strict controller refuses, so leaving a bare one costs a run that previously
// survived. Labels the author owns are left alone.
func stripPodIdentityLabels(spec map[string]any) bool {
	podMeta, ok := spec["podMetadata"].(map[string]any)
	if !ok {
		return false
	}
	labels, ok := podMeta["labels"].(map[string]any)
	if !ok {
		return false
	}
	_, forgedWorkflow := labels[podLabelWorkflowID]
	_, forgedOwner := labels[podLabelOwnerID]
	if !forgedWorkflow && !forgedOwner {
		return false
	}
	delete(labels, podLabelWorkflowID)
	delete(labels, podLabelOwnerID)
	if len(labels) == 0 {
		delete(podMeta, "labels")
	}
	if len(podMeta) == 0 {
		delete(spec, "podMetadata")
	}
	return true
}

// stripTemplatePodIdentity does the same for a WorkflowTemplate body, whose pod
// labels sit at spec.podMetadata rather than a CronWorkflow's nested copy. A
// schedule that is only a workflowTemplateRef carries no podMetadata for
// stripCronPodIdentity to reach, and Argo takes the referenced template's spec as
// the base spec, so without this the labels reach pods from the template instead.
func stripTemplatePodIdentity(manifest []byte) ([]byte, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		return nil, err
	}
	spec, ok := doc["spec"].(map[string]any)
	if !ok {
		return manifest, nil
	}
	if !stripPodIdentityLabels(spec) {
		return manifest, nil
	}
	return yaml.Marshal(doc)
}

// mergeRunParameters merges caller-supplied runtime parameters into the compiled
// run manifest's spec.arguments.parameters: an existing parameter of the same name
// has its value overridden in place, a new one is appended (name-sorted for a
// deterministic manifest). It returns the manifest unchanged when params is empty,
// so a param-free dispatch stays byte-identical. The run path always submits a bare
// Workflow (forceWorkflowKind), so parameters live at spec.arguments.parameters;
// Argo merges these submit-time parameters over the workflow's own defaults by name.
func mergeRunParameters(manifest []byte, params map[string]string) ([]byte, error) {
	if len(params) == 0 {
		return manifest, nil
	}
	var doc map[string]any
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		return nil, err
	}
	spec, ok := doc["spec"].(map[string]any)
	if !ok {
		spec = map[string]any{}
		doc["spec"] = spec
	}
	args, ok := spec["arguments"].(map[string]any)
	if !ok {
		args = map[string]any{}
		spec["arguments"] = args
	}
	list, _ := args["parameters"].([]any)

	// Override existing parameters by name in place; track which remain to append.
	remaining := make(map[string]string, len(params))
	for k, v := range params {
		remaining[k] = v
	}
	for _, item := range list {
		p, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := p["name"].(string)
		if v, ok := remaining[name]; ok {
			p["value"] = v
			delete(remaining, name)
		}
	}

	// Append the new parameters in a deterministic (name-sorted) order.
	names := make([]string, 0, len(remaining))
	for k := range remaining {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		list = append(list, map[string]any{"name": name, "value": remaining[name]})
	}
	args["parameters"] = list
	return yaml.Marshal(doc)
}

// newCommandID returns a random 128-bit hex id used to correlate a dispatched
// command with the connector's status reports.
func newCommandID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// runSummary is one row of GET /api/runs and GET /api/workflows/{id}/runs. The
// exec-UX fields (source/actor and the denormalised root cause) let the Executions
// history render a run, including a failure's failing node, with no per-run
// drill-in.
type runSummary struct {
	ID string `json:"id"`
	// CanRun is whether the caller may run this run's workflow again.
	CanRun       bool   `json:"canRun"`
	WorkflowID   string `json:"workflowId"`
	WorkflowName string `json:"workflowName,omitempty"`
	// DeletedWorkflowName is what a deleted workflow was called, set only when WorkflowName is empty.
	DeletedWorkflowName string `json:"deletedWorkflowName,omitempty"`
	ConnectorID         string `json:"connectorId"`
	TriggerID           string `json:"triggerId,omitempty"`
	Source              string `json:"source,omitempty"`
	ActorID             string `json:"actorId,omitempty"`
	// Who that is, so the list can say so instead of a fragment of the id.
	ActorEmail string `json:"actorEmail,omitempty"`
	// ActorToken is the name of the API token the run was started with.
	ActorToken       string `json:"actorToken,omitempty"`
	Phase            string `json:"phase"`
	Message          string `json:"message"`
	RootCauseNode    string `json:"rootCauseNode,omitempty"`
	RootCauseMessage string `json:"rootCauseMessage,omitempty"`
	// AwaitingStep names the Suspend steps a live run waits at for an approval; empty when there are none.
	AwaitingStep string `json:"awaitingStep,omitempty"`
	// Rejection is set when the run ended because somebody rejected it.
	Rejection *store.RunDecision `json:"rejection,omitempty"`
	// Suspended says the run was suspended and not resumed, and Stopped who stopped it, when that is how it ended.
	Suspended  bool           `json:"suspended,omitempty"`
	Stopped    *store.RunStop `json:"stopped,omitempty"`
	StartedAt  *time.Time     `json:"startedAt"`
	FinishedAt *time.Time     `json:"finishedAt"`
	CreatedAt  time.Time      `json:"createdAt"`

	// Adopted says dagweave did not start this run, and source is empty beside it
	// because what fired it happened on a cluster we were only watching. The two
	// are separate fields for that reason: source answers "which of our triggers",
	// and for an adopted run the answer is not one of them.
	Adopted bool `json:"adopted,omitempty"`
	// The Argo namespace/name are what names an adopted run to a human; it has no
	// workflow to be called after.
	ArgoNamespace string `json:"argoNamespace,omitempty"`
	ArgoName      string `json:"argoName,omitempty"`
	// Archived marks a run read out of Argo's workflow archive after it left the cluster.
	Archived bool `json:"archived,omitempty"`
	// ParentRunID is the run whose step started this one.
	ParentRunID string `json:"parentRunId,omitempty"`
	// Local names the machine a run from somebody's own laptop ran on.
	Local *runLocal `json:"local,omitempty"`
}

// toRunSummary maps a stored run to its list row, given a resolved workflow name.
func toRunSummary(run store.Run, workflowName string) runSummary {
	var token string
	if p := decodePrincipal(run); p.Kind == principalAPIToken {
		token = p.Name
	}
	return runSummary{
		ActorToken:       token,
		ID:               run.ID,
		WorkflowID:       run.WorkflowID,
		WorkflowName:     workflowName,
		ConnectorID:      run.ConnectorID,
		TriggerID:        run.TriggerID,
		Source:           run.Source,
		ActorID:          run.ActorID,
		Phase:            run.Phase,
		Message:          run.Message,
		RootCauseNode:    run.RootCauseNode,
		RootCauseMessage: run.RootCauseMessage,
		AwaitingStep:     run.Waiting(),
		Rejection:        run.Rejection(),
		Suspended:        run.IsSuspended(),
		Stopped:          run.Stop(),
		StartedAt:        run.StartedAt,
		FinishedAt:       run.FinishedAt,
		CreatedAt:        run.CreatedAt,
		Adopted:          run.Adopted,
		ArgoNamespace:    run.ArgoNamespace,
		ArgoName:         run.ArgoName,
		Archived:         run.Archived,
		ParentRunID:      run.ParentRunID,
	}
}

// fillActorEmails names who started each manual run, reading each account once per page.
func (s *Server) fillActorEmails(ctx context.Context, rows []runSummary) {
	emails := map[string]string{}
	for i := range rows {
		id := rows[i].ActorID
		if id == "" {
			continue
		}
		email, seen := emails[id]
		if !seen {
			email = s.actorEmail(ctx, id)
			emails[id] = email
		}
		rows[i].ActorEmail = email
	}
}

// actorEmail is "" with auth off or the account gone, and the row then says how the run started instead.
func (s *Server) actorEmail(ctx context.Context, userID string) string {
	if s.Auth == nil || userID == "" {
		return ""
	}
	// A team token has no account, so the run is named after the token.
	if tokenID, ok := auth.TokenIDFromPrincipal(userID); ok {
		if ts, ok := s.apiTokenStore(); ok {
			if tok, err := ts.APITokenByID(ctx, tokenID); err == nil {
				return tok.DisplayName()
			}
		}
		return ""
	}
	u, err := s.Auth.Store.UserByID(ctx, userID)
	if err != nil {
		//failopen:allow actorEmail open="" 0326-the-error-that-became-an-answer.md -- a label, not a decision: blank makes the row say how the run started instead
		return ""
	}
	return u.Email
}

// listRuns returns a page of the owner's runs, newest first, with the
// workflow name resolved from the workflow store. ?limit and ?offset paginate; the
// store applies a default page size (50) and caps any limit (200) so this can never
// become an unbounded full-table scan.
func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	// Authz-only: a team's record of what it ran is its own, so nothing withholds it.
	if err := s.authorize(r, authz.ActionRunRead, authz.Object{Type: "run"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	owner := s.ownerID(r)
	q := r.URL.Query()
	f, err := runFilterOf(q)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// Test runs are hidden from the real Executions history unless ?includeTest=true.
	limit, offset := atoiOr(q.Get("limit"), 0), atoiOr(q.Get("offset"), 0)
	merged := q.Get("archived") == "include"
	liveLimit, liveOffset := limit, offset
	if merged {
		// Both sides are read from the top so the merged page is exact to the store cap.
		liveLimit, liveOffset = pageSize(limit)+offset, 0
	}
	runs, err := s.Runs.ListRunsPaged(owner, viewerID(r), liveLimit, liveOffset, q.Get("includeTest") == "true", f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if merged {
		runs, err = s.mergeArchived(r, owner, runs, pageSize(limit), offset, f)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}

	names, err := s.workflowNames(owner)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("runs: the workflow names", err))
		return
	}

	out := make([]runSummary, 0, len(runs))
	for _, run := range runs {
		out = append(out, toRunSummary(run, names[run.WorkflowID]))
	}
	s.fillDeletedNames(r.Context(), owner, out)
	s.fillLocal(r, runs, out)
	s.fillActorEmails(r.Context(), out)
	s.fillCanRun(r, runs, out)
	writeJSON(w, http.StatusOK, out)
}

// workflowNames is the id -> name lookup the runs lists label rows with.
func (s *Server) workflowNames(owner string) (map[string]string, error) {
	names := map[string]string{}
	if s.Store == nil {
		return names, nil
	}
	list, err := s.Store.List(owner)
	if err != nil {
		return nil, err
	}
	for _, sum := range list {
		names[sum.ID] = sum.Name
	}
	return names, nil
}

// deletedWorkflowNames is best-effort like workflowNames: a failure is logged and nothing is named.
func (s *Server) deletedWorkflowNames(ctx context.Context, owner string) map[string]string {
	if s.Store == nil {
		return nil
	}
	names, err := s.Store.DeletedWorkflowNames(ctx, owner)
	if err != nil {
		log.Printf("read the deleted workflow names of %s: %v", owner, err)
		return nil
	}
	return names
}

// fillDeletedNames names the rows whose workflow was deleted, reading the names once and only if a row needs one.
func (s *Server) fillDeletedNames(ctx context.Context, owner string, rows []runSummary) {
	var names map[string]string
	for i := range rows {
		if rows[i].WorkflowName != "" || rows[i].WorkflowID == "" {
			continue
		}
		if names == nil {
			if names = s.deletedWorkflowNames(ctx, owner); names == nil {
				return
			}
		}
		rows[i].DeletedWorkflowName = names[rows[i].WorkflowID]
	}
}

// runFilterOf reads the Runs screen's filters off a list request: ?phase= (a
// store.RunFilter phase), ?connectorId=, ?workflowId=, ?since= and ?until= (RFC3339). A malformed
// time is an error rather than an ignored filter, for the reason listWorkflowRuns gives.
func runFilterOf(q url.Values) (store.RunFilter, error) {
	f := store.RunFilter{Phase: q.Get("phase"), ConnectorID: q.Get("connectorId"), WorkflowID: q.Get("workflowId"), Namespace: q.Get("namespace"), NamePrefix: q.Get("namePrefix")}
	if v := q.Get("since"); v != "" {
		since, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return store.RunFilter{}, fmt.Errorf("since must be RFC3339: %w", err)
		}
		f.Since = since
	}
	if v := q.Get("until"); v != "" {
		until, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return store.RunFilter{}, fmt.Errorf("until must be RFC3339: %w", err)
		}
		f.Until = until
	}
	return f, nil
}

// listWorkflowRuns is GET /api/workflows/{id}/runs: one workflow's execution
// history, owner-scoped, newest first, paginated, with an optional ?phase= filter
// (e.g. phase=failed for the failed-only tab). ?limit and ?offset paginate on the
// same store clamp as GET /api/runs: 50 when none is asked for, 200 at most.
//
// ?since is the RFC3339 lower bound of the window, and the caller passes back the
// `since` the metrics endpoint told it, not its own clock's idea of the same
// instant, so the list and the summary above it cover the same runs. Without it
// the client fetched a whole page to keep the handful inside the window. A
// malformed value is a 400 rather than an ignored filter: silently answering a
// wider question than was asked is how the list and the counts drift apart.
func (s *Server) listWorkflowRuns(w http.ResponseWriter, r *http.Request) {
	// Authz-only, same as listRuns: one workflow's history is still the team's own record.
	if err := s.authorize(r, authz.ActionRunRead, authz.Object{Type: "run"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	owner := s.ownerID(r)
	workflowID := r.PathValue("id")
	// No runs is a fact about the workflow; the caller has to earn it first.
	if _, err := s.Store.Get(workflowID, owner); err != nil {
		writeSentinelErr(w, err)
		return
	}
	q := r.URL.Query()
	limit := atoiOr(q.Get("limit"), 50)
	offset := atoiOr(q.Get("offset"), 0)
	var since time.Time
	if v := q.Get("since"); v != "" {
		parsed, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("since must be RFC3339: %w", err))
			return
		}
		since = parsed
	}

	// A deployed schedule's runs are adopted, so they come with the adopted-run gate.
	adopted, err := s.adoptedRunConnectors(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Test runs are hidden unless ?includeTest=true.
	runs, err := s.Runs.ListRunsByWorkflow(owner, workflowID, q.Get("phase"), q.Get("includeTest") == "true", since, limit, offset, adopted)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	// One name lookup for the whole page (all rows share this workflow id).
	name := ""
	list, err := s.Store.List(owner)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("runs of a workflow: its name", err))
		return
	}
	for _, sum := range list {
		if sum.ID == workflowID {
			name = sum.Name
			break
		}
	}

	out := make([]runSummary, 0, len(runs))
	for _, run := range runs {
		out = append(out, toRunSummary(run, name))
	}
	s.fillLocal(r, runs, out)
	s.fillActorEmails(r.Context(), out)
	s.fillCanRun(r, runs, out)
	writeJSON(w, http.StatusOK, out)
}

// workflowMetrics is GET /api/workflows/{id}/metrics: the health/trend aggregates
// over a window (default 30 days, overridable with ?days=N): terminal-phase
// counts, success rate, runtime avg/p50/p95, runs-over-time, and the trigger-
// source breakdown.
func (s *Server) workflowMetrics(w http.ResponseWriter, r *http.Request) {
	// Health/trend aggregates are read with run:read.
	if err := s.authorize(r, authz.ActionRunRead, authz.Object{Type: "run"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	owner := s.ownerID(r)
	workflowID := r.PathValue("id")
	// A zeroed aggregate is a fact about the workflow; the caller has to earn it first.
	if _, err := s.Store.Get(workflowID, owner); err != nil {
		writeSentinelErr(w, err)
		return
	}
	days := atoiOr(r.URL.Query().Get("days"), 30)
	if days <= 0 {
		days = 30
	}
	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)

	met, err := s.Runs.WorkflowMetrics(owner, workflowID, since)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, runMetricsResponse{RunMetrics: met, Since: since})
}

// runMetricsResponse is the metrics aggregate plus the window's lower bound it
// was taken over. The caller listing the same runs cuts its list at this instant
// rather than at its own clock's idea of it, so the summary and the list below it
// cannot describe two different windows.
type runMetricsResponse struct {
	store.RunMetrics
	Since time.Time `json:"since"`
}

// metrics is GET /api/metrics: the same health/trend aggregates as the per-workflow
// endpoint but across ALL the caller's workflows over a window (default 30 days,
// overridable with ?days=N). Owner-scoped exactly like the per-workflow route, so it
// never exposes cross-team data; backs the global Executions summary.
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	// Same aggregates as the per-workflow route, owner-wide, so the same gate.
	if err := s.authorize(r, authz.ActionRunRead, authz.Object{Type: "run"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	owner := s.ownerID(r)
	days := atoiOr(r.URL.Query().Get("days"), 30)
	if days <= 0 {
		days = 30
	}
	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)

	met, err := s.Runs.OwnerMetrics(owner, since)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, runMetricsResponse{RunMetrics: met, Since: since})
}

// workflowHealthRow is one row of GET /api/metrics/workflows: one workflow's own
// health over the window, with its name resolved. A workflow the owner holds
// that has not run in the window is present with zeros, because a schedule that
// stopped firing is a finding and an absent row would hide it.
type workflowHealthRow struct {
	store.WorkflowHealth
	WorkflowName string `json:"workflowName,omitempty"`
	// DeletedWorkflowName is what a deleted workflow was called.
	DeletedWorkflowName string `json:"deletedWorkflowName,omitempty"`
	// Buckets is when this workflow's runs happened, over the same window and the
	// same population the counts above came from. Always BucketSeconds-wide and
	// always the full length, zeros included, so a quiet stretch is visible.
	Buckets []store.RunBucket `json:"buckets"`
}

// workflowsHealthResponse carries the window's lower bound alongside the rows so
// a caller listing one workflow's runs can cut its list at the same instant
// these counts were taken over, instead of at its own clock's idea of it.
type workflowsHealthResponse struct {
	Since time.Time `json:"since"`
	Days  int       `json:"days"`
	// BucketSeconds is how much time one of a row's buckets covers. They tile the
	// window with no remainder, so the last one ends where the counts were taken.
	BucketSeconds int                 `json:"bucketSeconds"`
	Workflows     []workflowHealthRow `json:"workflows"`
}

// maxStripBuckets is the most marks a strip gets. More than this and they stop
// fitting the column; ?days= is caller-supplied and unbounded, so a bucket a day
// would also put an arbitrarily long array on every row.
const maxStripBuckets = 30

// stripBuckets picks the strip's bucket width and count: hourly over a day, six
// hours over a week, daily past that. Width times count is always the window.
func stripBuckets(days int) (int, time.Duration) {
	switch {
	case days <= 1:
		return 24, time.Hour
	case days <= 7:
		return days * 4, 6 * time.Hour
	case days <= maxStripBuckets:
		return days, 24 * time.Hour
	default:
		return maxStripBuckets, time.Duration(days) * 24 * time.Hour / maxStripBuckets
	}
}

// workflowsHealth is GET /api/metrics/workflows: a row per workflow rather than
// one blend across all of them. A success rate is a ratio of counts and survives
// being summed; a p50 or p95 over a mixed population does not, which is why the
// percentiles here are per workflow and there is no owner-wide pair.
func (s *Server) workflowsHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionRunRead, authz.Object{Type: "run"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	owner := s.ownerID(r)
	days := atoiOr(r.URL.Query().Get("days"), 30)
	if days <= 0 {
		days = 30
	}
	now := time.Now()
	since := now.Add(-time.Duration(days) * 24 * time.Hour)
	mid := since.Add(now.Sub(since) / 2)

	health, err := s.Runs.WorkflowsHealth(owner, since, mid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	byID := make(map[string]store.WorkflowHealth, len(health))
	for _, h := range health {
		byID[h.WorkflowID] = h
	}

	// One more query for the whole table, over the same owner and the same since.
	nBuckets, bucket := stripBuckets(days)
	series, err := s.Runs.WorkflowsRunSeries(owner, since, bucket, nBuckets)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	seriesByID := make(map[string][]store.RunBucket, len(series))
	for _, sr := range series {
		seriesByID[sr.WorkflowID] = sr.Buckets
	}
	// A workflow that did not run gets a full row of empty buckets, not a short one.
	bucketsFor := func(id string) []store.RunBucket {
		if b, ok := seriesByID[id]; ok {
			return b
		}
		return make([]store.RunBucket, nBuckets)
	}

	out := []workflowHealthRow{}
	named := map[string]bool{}
	list, err := s.Store.List(owner)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("workflow health: the list", err))
		return
	}
	for _, sum := range list {
		h, ok := byID[sum.ID]
		if !ok {
			h = store.WorkflowHealth{WorkflowID: sum.ID}
		}
		out = append(out, workflowHealthRow{
			WorkflowHealth: h,
			WorkflowName:   sum.Name,
			Buckets:        bucketsFor(sum.ID),
		})
		named[sum.ID] = true
	}
	// Runs outlive the workflow they ran, and dropping them would lose failures.
	deleted := s.deletedWorkflowNames(r.Context(), owner)
	for _, h := range health {
		if !named[h.WorkflowID] {
			out = append(out, workflowHealthRow{
				WorkflowHealth:      h,
				DeletedWorkflowName: deleted[h.WorkflowID],
				Buckets:             bucketsFor(h.WorkflowID),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].WorkflowName != out[j].WorkflowName {
			return out[i].WorkflowName < out[j].WorkflowName
		}
		return out[i].WorkflowID < out[j].WorkflowID
	})
	writeJSON(w, http.StatusOK, workflowsHealthResponse{
		Since:         since,
		Days:          days,
		BucketSeconds: int(bucket.Seconds()),
		Workflows:     out,
	})
}

// atoiOr parses s as an int, returning def on empty or invalid input.
func atoiOr(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// approvalsOf is the decisions that let the run past a step.
func approvalsOf(run store.Run) []store.RunDecision {
	var out []store.RunDecision
	ds := run.DecisionList()
	for i, d := range ds {
		// An unacknowledged approval that was answered again is not what let the run past.
		again := d.Unconfirmed && slices.ContainsFunc(ds[i+1:], func(l store.RunDecision) bool {
			return l.Steps == d.Steps && slices.Equal(l.Nodes, d.Nodes)
		})
		if d.Kind == store.RunApproved && !again {
			out = append(out, d)
		}
	}
	return out
}

// runDetail is the GET /api/runs/{id} view: the run plus its decoded node,
// artifact and log lists.
type runDetail struct {
	ID         string `json:"id"`
	WorkflowID string `json:"workflowId"`
	// WorkflowName is empty when the workflow has since been deleted.
	WorkflowName string `json:"workflowName,omitempty"`
	// DeletedWorkflowName is what a deleted workflow was called, set only when WorkflowName is empty.
	DeletedWorkflowName string `json:"deletedWorkflowName,omitempty"`
	ConnectorID         string `json:"connectorId"`
	// ConnectorName is the cluster (or machine) the run went to, as the team named it.
	ConnectorName string `json:"connectorName,omitempty"`
	// CanRun is whether the caller may run this workflow again.
	CanRun    bool   `json:"canRun"`
	TriggerID string `json:"triggerId,omitempty"`
	// Trigger is the trigger that fired the run, absent when it has been deleted or
	// the caller may not read triggers.
	Trigger *triggerView `json:"trigger,omitempty"`
	// TriggerDeleted says TriggerID names a trigger that no longer exists.
	TriggerDeleted bool `json:"triggerDeleted,omitempty"`
	// Source is how the run was fired (manual/cron/webhook/api/test). The viewer
	// badges a "test" run so a test is never mistaken for a real production run.
	Source string `json:"source,omitempty"`
	// Who started a manual run, so the viewer can name them.
	ActorEmail string `json:"actorEmail,omitempty"`
	Phase      string `json:"phase"`
	Message    string `json:"message"`
	Progress   string `json:"progress"`
	// AwaitingStep names the Suspend steps the run waits at for an approval, empty when there are none.
	AwaitingStep string `json:"awaitingStep,omitempty"`
	// AfterApproval names the steps that wait on those, read from the submitted manifest; absent when unknown.
	AfterApproval []string `json:"afterApproval,omitempty"`
	// AfterApprovalSteps is the same steps with their image and first command line, both left out for a
	// caller who may not read the workflow.
	AfterApprovalSteps []compiler.Step `json:"afterApprovalSteps,omitempty"`
	// WorkflowDescription is the workflow's own description while the run waits, left out for the same caller.
	WorkflowDescription string `json:"workflowDescription,omitempty"`
	// PlannedSteps names the entrypoint's steps while the run is not finished, read from the submitted manifest.
	PlannedSteps []compiler.PlannedStep `json:"plannedSteps,omitempty"`
	// StepsOpen says the run may have more or fewer steps than PlannedSteps names.
	StepsOpen bool `json:"stepsOpen,omitempty"`
	// Approvals is who let the run past a step, oldest first.
	Approvals []store.RunDecision `json:"approvals,omitempty"`
	// Rejection is who rejected the run and at which step, when that is how it ended.
	Rejection *store.RunDecision `json:"rejection,omitempty"`
	// Suspended says the run was suspended and not resumed, and Stopped who stopped it, when that is how it ended.
	Suspended bool           `json:"suspended,omitempty"`
	Stopped   *store.RunStop `json:"stopped,omitempty"`
	Nodes     []runNode      `json:"nodes"`
	Artifacts []runArtifact  `json:"artifacts"`
	Logs      []runLog       `json:"logs"`
	// CreatedAt is the only clock a run that has not started yet has. The list
	// endpoint has always carried it; this one did not, so the viewer could not
	// say how long a PENDING run had been waiting and showed nothing at all.
	CreatedAt  time.Time  `json:"createdAt"`
	StartedAt  *time.Time `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	// NodeTraceURLTemplate deep-links each node to the operator's OTel backend,
	// with {nodeId} still to substitute. It rides on the run rather than on each
	// node so the SSE frames, which carry nodes but not this, cannot blank it.
	NodeTraceURLTemplate string `json:"nodeTraceUrlTemplate,omitempty"`
	// RunTraceURL opens the whole run's span. Already a URL, because Argo's
	// workflow span carries no node id for the browser to fill in.
	RunTraceURL string `json:"runTraceUrl,omitempty"`
	// TracingState is "enabled", "disabled", or absent for no verdict, off the
	// serving connector. It is what lets the viewer say why a link is missing
	// instead of showing an empty space.
	TracingState string `json:"tracingState,omitempty"`
	// ArtifactsState is "enabled", "disabled", or absent for no verdict, off the
	// serving connector's features.artifacts. With it "disabled", an artifact
	// carrying no URL is a cluster that signs none; otherwise it is a presign
	// that failed, and the artifact itself looks the same either way.
	ArtifactsState string `json:"artifactsState,omitempty"`
	// Archived says this run was read from Argo's archive, so its cluster no longer holds it.
	Archived bool `json:"archived,omitempty"`
	// ParentRunID is the run whose step started this one.
	ParentRunID string `json:"parentRunId,omitempty"`
	// PodEvents says the step events panel has something to ask: the connector reads them and the run is still on the cluster.
	PodEvents bool `json:"podEvents,omitempty"`
	// DeviceNote is set when the run asked for a device (resourceClaims) and the
	// cluster it went to could not honour the claim, so its pods ran without one.
	DeviceNote string `json:"deviceNote,omitempty"`
	// ArtifactViewer says this deployment can both mint a capability and redeem
	// it AND that this caller holds run:artifacts, so a renderable artifact has
	// somewhere to be framed and somebody allowed to frame it. False on every
	// install without ARTIFACT_ORIGIN and a byte source, and the viewer is the
	// download link it always was.
	ArtifactViewer bool `json:"artifactViewer,omitempty"`
	// Adopted says dagweave never started this run, which is also why Source is
	// empty: what fired it happened on a cluster we were only watching.
	Adopted bool `json:"adopted,omitempty"`
	// ControlsUnavailable is why Retry and Resume are off for this run: its connector is too old to understand
	// either. Empty when they are on, or when the connector is not on this replica to ask.
	ControlsUnavailable string `json:"controlsUnavailable,omitempty"`
	// The Argo namespace/name name an adopted run, which has no workflow to be called after.
	ArgoNamespace string `json:"argoNamespace,omitempty"`
	ArgoName      string `json:"argoName,omitempty"`
	// QueueWait is dagweave's queue, not Argo's: where the run sits in its team's
	// line while it waits, and the span it waited once it is out. Absent for a run
	// that never queued. It rides on the run because a held run has no nodes to
	// hang it on, and it is shown beside the per-node lock waits rather than
	// folded into them.
	QueueWait *runQueueWait `json:"queueWait,omitempty"`
	// Placement is why this run is on the cluster it is on rather than on the one
	// its submitter ranked first. Absent on a run that got its first choice and on
	// one that ranked nothing, neither of which went anywhere surprising.
	Placement *runPlacement `json:"placement,omitempty"`
	// Local names the machine a run from somebody's own laptop ran on.
	Local *runLocal `json:"local,omitempty"`
	// Who or what started the run, as the dagweave.com/ run stamp names it.
	TriggeredBy *runPrincipal `json:"triggeredBy,omitempty"`
	// Every annotation dagweave put on the Workflow: the caller's and the stamp.
	Annotations map[string]string `json:"annotations,omitempty"`
	// Output parameters as last reported; absent from a connector too old to send them.
	Outputs *runOutputs `json:"outputs,omitempty"`
	// The parameters the run was started with, for the expression builder's Try it.
	Params map[string]string `json:"params,omitempty"`
	// The Git file and commit the workflow was linked to when the run went out.
	Git *gitSource `json:"git,omitempty"`
}

// runTraceLinks resolves a run's trace deep-links from the connection serving
// it: the operator's templates with this workflow's own identity filled in,
// leaving {nodeId} on the per-node one for the browser. Values are query-escaped
// because the placeholders sit inside a search URL. Empty templates stay empty,
// which is every install that names no trace backend.
//
// An instance the connector has caught not tracing gets no links at all. Those
// URLs would load a search of a backend holding nothing for this run, which is
// the same silence the tracing verdict reports.
func runTraceLinks(conn store.Connector, run store.Run) (nodeTemplate, runURL, state string) {
	for _, si := range conn.ServedInstances {
		if si.ArgoInstanceID != run.ArgoInstanceID || si.Namespace != run.ArgoNamespace {
			continue
		}
		if si.TracingState == store.TracingDisabled {
			return "", "", si.TracingState
		}
		fill := strings.NewReplacer(
			"{namespace}", url.QueryEscape(run.ArgoNamespace),
			"{name}", url.QueryEscape(run.ArgoName),
		)
		runURL = fill.Replace(si.WorkflowTraceURLTemplate)
		nodeTemplate = fill.Replace(si.TraceURLTemplate)
		if direct := traceByIDURL(si, run.TraceID); direct != "" {
			runURL = direct
			// A step's span is in the run's trace, and the attribute search finds nothing on some Tempo setups.
			if generated, _ := traceQueryTemplates(si); generated != "" && generated == si.TraceURLTemplate {
				nodeTemplate = direct
			}
		}
		return nodeTemplate, runURL, si.TracingState
	}
	return "", "", ""
}

// canQuietly is authz.Can for a detail the caller may or may not get, where a no leaves nothing to record.
func canQuietly(r *http.Request, c authz.Checker, act authz.Action, obj authz.Object) bool {
	ok, err := c.Can(r.Context(), authzSubject(r), act, obj)
	return err == nil && ok
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	run, obj, err := store.OwnedRun(s.Runs, r.PathValue("id"), s.ownerID(r))
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionRunRead, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if err := s.requireMaySeeRun(r, run); err != nil {
		writeSentinelErr(w, err)
		return
	}

	detail := runDetail{
		ID:            run.ID,
		WorkflowID:    run.WorkflowID,
		ConnectorID:   run.ConnectorID,
		TriggerID:     run.TriggerID,
		Source:        run.Source,
		ActorEmail:    s.actorEmail(r.Context(), run.ActorID),
		Phase:         run.Phase,
		Message:       run.Message,
		Progress:      run.Progress,
		AwaitingStep:  run.Waiting(),
		AfterApproval: stepsAfterApproval(run),
		Nodes:         []runNode{},
		Artifacts:     []runArtifact{},
		Logs:          []runLog{},
		CreatedAt:     run.CreatedAt,
		StartedAt:     run.StartedAt,
		FinishedAt:    run.FinishedAt,
		Adopted:       run.Adopted,
		ArgoNamespace: run.ArgoNamespace,
		ArgoName:      run.ArgoName,
		Archived:      run.Archived,
		ParentRunID:   run.ParentRunID,
		QueueWait:     s.queueWait(run),
		Placement:     s.placementOf(run),
		// The same predicate the route mounts on, so the run detail cannot offer a viewer this process has not mounted.
		ArtifactViewer: s.artifactRouteMountable() && s.mayViewArtifacts(r),
	}
	if len(run.Nodes) > 0 {
		_ = json.Unmarshal(run.Nodes, &detail.Nodes)
	}
	if run.Phase == "QUEUED" || run.Phase == "PENDING" || run.Phase == "RUNNING" {
		detail.PlannedSteps, detail.StepsOpen = compiler.PlannedSteps(run.Manifest)
	}
	if len(run.Artifacts) > 0 {
		_ = json.Unmarshal(run.Artifacts, &detail.Artifacts)
		dropExpiredArtifactURLs(detail.Artifacts, time.Now())
	}
	if len(run.Logs) > 0 {
		_ = json.Unmarshal(run.Logs, &detail.Logs)
	}
	machine := ""
	if s.Connectors != nil && run.ConnectorID != "" {
		if conn, err := s.Connectors.GetConnectorByID(run.ConnectorID); err == nil {
			detail.NodeTraceURLTemplate, detail.RunTraceURL, detail.TracingState = runTraceLinks(conn, run)
			detail.ArtifactsState = runArtifactsState(conn, run)
			detail.PodEvents = s.PodEvents != nil && !run.Archived && connectorServes(conn, featurePodEvents)
			detail.DeviceNote = manifestDeviceNote(run, conn)
			machine = conn.Name
			detail.ConnectorName = conn.Name
		}
	}
	if run.WorkflowID != "" {
		names, err := s.workflowNames(run.OwnerID)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, storeUnavailable("run: the workflow name", err))
			return
		}
		detail.WorkflowName = names[run.WorkflowID]
		if detail.WorkflowName == "" {
			detail.DeletedWorkflowName = s.deletedWorkflowNames(r.Context(), run.OwnerID)[run.WorkflowID]
		}
	}
	if s.Triggers != nil && run.TriggerID != "" {
		// Can rather than authorize: a viewer without trigger:read is not refusing anything, so no audit row.
		if t, tobj, err := store.OwnedTrigger(s.Triggers, run.TriggerID, run.OwnerID); err == nil &&
			(s.Authz == nil || canQuietly(r, s.Authz, authz.ActionTriggerRead, tobj)) {
			v := s.triggerView(r, t)
			detail.Trigger = &v
		} else if errors.Is(err, store.ErrNotFound) {
			detail.TriggerDeleted = true
		}
	}
	detail.CanRun = s.newRunCan(r).workflow(run.WorkflowObject())
	readable := run.Waiting() != "" && s.mayReadWorkflowOf(r, run)
	detail.AfterApprovalSteps = afterApprovalSteps(run, detail.AfterApproval, readable)
	if readable {
		detail.WorkflowDescription = compiler.Description(run.Manifest)
	}
	detail.Local = localView(r, run, machine)
	detail.ControlsUnavailable = s.runControlsReason(run.ConnectorID)
	if !run.Adopted {
		p := decodePrincipal(run)
		detail.TriggeredBy = &p
	}
	detail.Annotations = runMetadataView(run)
	detail.Outputs = decodeRunOutputs(run.Outputs)
	if len(run.GitSource) > 0 {
		var g gitSource
		if json.Unmarshal(run.GitSource, &g) == nil {
			detail.Git = &g
		}
	}
	detail.Params = runParamsView(run.Params)
	detail.Approvals = approvalsOf(run)
	detail.Rejection = run.Rejection()
	detail.Suspended, detail.Stopped = run.IsSuspended(), run.Stop()
	if err := s.attachRecommendations(r, run, detail.Nodes); err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("run: the workflow a recommendation applies to", err))
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func stepsAfterApproval(run store.Run) []string {
	if run.Waiting() == "" {
		return nil
	}
	return compiler.StepsAfter(run.Manifest, strings.Split(run.AwaitingStep, ", "))
}

func (s *Server) mayReadWorkflowOf(r *http.Request, run store.Run) bool {
	tok, byToken := apiTokenFromRequest(r)
	return (!byToken || tok.HasScope(scopeWorkflowsRead)) &&
		(s.Authz == nil || canQuietly(r, s.Authz, authz.ActionWorkflowRead, run.WorkflowObject()))
}

func afterApprovalSteps(run store.Run, names []string, readable bool) []compiler.Step {
	if len(names) == 0 {
		return nil
	}
	if readable {
		params, shown := map[string]string{}, runParamsView(run.Params)
		_ = json.Unmarshal(run.Params, &params)
		for name := range params {
			v, ok := shown[name]
			if !ok {
				// Held back, so the command keeps the reference and not the default this run overrode.
				v = "{{workflow.parameters." + name + "}}"
			}
			params[name] = v
		}
		return compiler.StepDetails(run.Manifest, names, params)
	}
	out := make([]compiler.Step, len(names))
	for i, name := range names {
		out[i] = compiler.Step{Name: name}
	}
	return out
}
