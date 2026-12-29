// Which of the clusters a submitter ranked actually takes the run, decided in two
// passes that must stay in this order.
//
// Eligibility comes first and is absolute. clusterBlocked says whether a cluster
// could run this workflow at all, and nothing below overrules it: a cluster that
// cannot take the run is never chosen for looking quieter than one that can.
//
// Preference comes second and only among the eligible. The submitter's order
// stands unless another of their own choices is measurably quicker at getting a
// pod onto a node.
//
// Neither pass can reach a cluster nobody ranked. A run whose every ranked cluster
// is unavailable waits instead, because placing it outside what was asked for is
// worse than waiting: nobody goes looking for a run that started.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
	"sigs.k8s.io/yaml"
)

// Why a ranked cluster cannot take a run right now. They are machine tokens, not
// sentences: the picker and the run view word them, and a token this build does
// not know is shown as plain unavailable.
const (
	clusterGone         = "gone"         // the connector was deleted while the run waited
	clusterNotEnrolled  = "not-enrolled" // registered, never completed enrollment
	clusterOffline      = "offline"      // enrolled, no recent heartbeat
	clusterNotServed    = "not-served"   // the connector does not serve that instance/namespace
	clusterUnhealthy    = "unhealthy"    // served, and the connector cannot reach it
	clusterNotPermitted = "not-permitted"
	// The two the run rules out, not the cluster. Both read off what the
	// connector reports about the instance, so a run held an hour gets the same
	// answer as one submitted a second ago.
	clusterArgoTooOld    = "argo-too-old"         // older Argo than the run's own fields need
	clusterNoClusterWFTs = "no-cluster-templates" // namespaced Argo, and the run names a cluster-wide template
	clusterNoDRA         = "no-dra"               // the cluster says it serves no resource.k8s.io, and the run claims a device
	clusterNoTemplate    = "missing-template"     // the namespace lacks a WorkflowTemplate the run needs and dagweave won't install
)

// clusterTemplatesUnread is not a reason and never leaves this process: the
// namespace is still being listed for the run's templates and nothing is known of
// it yet. The queue keeps the run where it is, and the picker shows the cluster as
// available.
const clusterTemplatesUnread = "templates-unread"

// clusterBusier is the one skip that is not a refusal, and it is spelt apart from
// the tokens above so nothing confuses the two. This cluster could have taken the
// run. Another cluster the same submitter ranked was measurably quicker at getting
// a pod onto a node, so it went there instead.
//
// clusterBlocked never returns it and the picker never shows it: it is a
// comparison between two clusters, which is not something one cluster has. It
// cannot reach the waiting-run view either, because a run waits only when nothing
// it ranked was eligible, and then nothing was passed over for being busier.
const clusterBusier = "busier"

// errNoRankedCluster is what a caller sees when none of the clusters they ranked
// can take the run AND there is no queue to wait in. With a queue the run waits,
// which is the whole design; without one there is nowhere to wait, and landing it
// on a cluster nobody ranked is the one thing this must not do.
var errNoRankedCluster = errors.New("none of the clusters you ranked can take this run right now")

// clusterBlocked reports why a target cannot take this run, or "" when it can. It
// is the single place that decision is made.
//
// It never waits for a cluster. targetBlocked reads the run and the stores, and
// templatesBlocked reads the last listing of the namespace, starting a new one in
// the background when that is old. A caller that may wait calls awaitTemplates
// first. The answer can also be clusterTemplatesUnread.
func (s *Server) clusterBlocked(run store.Run, needs runNeeds, t store.RunTarget) string {
	if reason := s.targetBlocked(run, needs, t); reason != "" {
		return reason
	}
	return s.templatesBlocked(needs, t)
}

// targetBlocked is every check that asks the cluster nothing, so it gives the same
// answer for a run held for an hour as for one submitted a second ago.
func (s *Server) targetBlocked(run store.Run, needs runNeeds, t store.RunTarget) string {
	if s.Connectors == nil {
		return clusterGone
	}
	c, err := s.Connectors.GetConnector(t.ConnectorID, run.OwnerID)
	if err != nil {
		return clusterGone
	}
	if !c.Enrolled {
		return clusterNotEnrolled
	}
	if connectorStatus(c, time.Now()) == store.ConnectorStatusOffline {
		return clusterOffline
	}
	if reason := servedInstanceBlocked(c, t); reason != "" {
		return reason
	}
	refusal, _, err := s.dispatchDecision(run.OwnerID, t.ConnectorID, t.ArgoInstanceID, t.Namespace, run.ActorID, run.TriggerID)
	if err != nil || refusal != "" {
		return clusterNotPermitted
	}
	si, _ := servedInstance(c, t)
	if reason := needsBlocked(needs, si); reason != "" {
		return reason
	}
	return s.namespaceBlocked(run.OwnerID, needs, t)
}

// runNeeds is what a run asks of whatever cluster takes it. It is read once per
// placement, off the workflow, because it is a property of the run and asking it
// again per ranked cluster would read the same bytes three times over.
//
// Zero asks for nothing and blocks nothing. Every way of failing to read a
// workflow lands there: a definition dagweave cannot read is a run dispatch
// will refuse anyway, with the read error attached, and that is a better
// place to hear it than a cluster that silently will not take you.
type runNeeds struct {
	// argo41 is set by a field Argo 4.1 added. A 4.0 API server drops it on the way
	// in instead of refusing, so the run starts and then does not do what it says.
	argo41 bool
	// clusterTemplate is set by a reference to a ClusterWorkflowTemplate, an object
	// that lives in no namespace and so on no namespace-scoped install.
	clusterTemplate bool
	// dra is set by a device claim, which needs the API server to serve
	// resource.k8s.io as well as an Argo new enough to carry the field. Where it
	// does not, the claim is stripped or left unsatisfiable and the pod runs with
	// no device, which nothing in the run reports.
	dra bool
	// templates are the WorkflowTemplates that must already be in the namespace,
	// because dagweave will not install them.
	templates []string
	// gitNamespace is where Git puts the WorkflowTemplate this workflow is, "" when
	// it is none or Git names no namespace.
	gitNamespace string
}

// needsOf reads a run's demands off the workflow behind it, through the same
// Store.Get dispatch compiles from, so the two cannot disagree about what a run
// contains. It reads the workflow as it stands now, which is what dispatch will do
// too: neither is pinned to the moment the run was accepted.
func (s *Server) needsOf(run store.Run) runNeeds {
	if s.Store == nil || run.WorkflowID == "" {
		return runNeeds{}
	}
	irJSON, err := s.Store.Get(run.WorkflowID, run.OwnerID)
	if err != nil {
		return runNeeds{}
	}
	needs := irNeeds(irJSON)
	needs.templates, needs.gitNamespace = s.templateNeeds(run, irJSON)
	return needs
}

// irNeeds walks a stored IR for the things a cluster can be asked for. The
// walk is generic, the way referencedTemplates walks a compiled manifest, so it
// finds a spelling wherever it sits: workflow settings, a node's advanced block, a
// subflow's nested graph, or a template carried through verbatim.
//
// It sees what the IR spells and no more. Argo 4.1 added three fields the IR does
// not model, and a cluster template named inside a body nothing ever parsed is
// invisible here; a cluster is never refused for either.
func irNeeds(irJSON []byte) runNeeds {
	var doc any
	if err := json.Unmarshal(irJSON, &doc); err != nil {
		return runNeeds{}
	}
	needs := runNeeds{}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			if s, _ := t["pendingTimeout"].(string); s != "" {
				needs.argo41 = true
			}
			if pr, ok := t["podResources"]; ok && pr != nil {
				needs.argo41 = true
			}
			if rc, _ := t["resourceClaims"].([]any); len(rc) > 0 {
				needs.argo41, needs.dra = true, true
			}
			if cs, _ := t["clusterScope"].(bool); cs {
				needs.clusterTemplate = true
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
	return needs
}

// needsBlocked reports why the run itself cannot go to an instance, or "" when
// nothing it asks for rules the instance out.
//
// Every answer is one-way. A version nobody reported, an install scope nobody
// declared and a DRA state nobody read leave the run eligible, because refusing on
// any of them would take every cluster behind an older connector off the picker
// for the sake of a guess. What that costs is worth saying plainly: dagweave
// cannot see a secret or an artifact store from here at all, so "" means "nothing
// we can check rules this out" and never "this will work". The templates a
// namespace holds take a listing to see, so templatesBlocked asks about those.
func needsBlocked(needs runNeeds, si store.ServedInstance) string {
	if needs.argo41 && argoBelow41(si) {
		return clusterArgoTooOld
	}
	// A namespaced controller holds no cluster-scoped grant, and nor does its connector.
	if needs.clusterTemplate && si.ArgoInstallScope == store.ArgoScopeNamespaced {
		return clusterNoClusterWFTs
	}
	if needs.dra && draAbsent(si) {
		return clusterNoDRA
	}
	return ""
}

// draAbsent reports whether a cluster said outright that it serves no
// resource.k8s.io, which is the one answer that makes a device claim impossible:
// with no version of the group, nothing can create the ResourceClaim the pod
// names, whatever driver is installed.
//
// It reads the reported state and never the Kubernetes version.
// DynamicResourceAllocation is on by default from 1.34 and off
// before it, so a version test would refuse a pre-1.34 cluster whose operator
// turned the gate on and whose claims work today.
//
// Silence therefore permits: an older connector, or a discovery call that failed,
// leaves the run eligible exactly as an unreported Argo version does. So does a
// beta-only group. resource.k8s.io/v1beta1 is the gate on, and Argo never asks the
// group for anything: it sets a core/v1 pod field and calls no version of
// resource.k8s.io at all. Refusing there would take a working cluster
// off the picker over a version nothing on the path reads.
func draAbsent(si store.ServedInstance) bool {
	return si.DRAAPIState == store.DRAAbsent
}

// manifestDeviceNote says, on a finished or running run, that its device claim
// went to a cluster that could not honour it. Ranked placement already keeps such
// a run off these clusters, but a run sent straight to one (no ranking, or the
// only cluster there is) started anyway, and the pod ran with no device while
// nothing in the run said so. It reads the Workflow the run was submitted with
// and the instance's reported state, and empty is silence: a cluster that
// reported nothing is not an old one (see draAbsent and argoBelow41).
func manifestDeviceNote(run store.Run, c store.Connector) string {
	if run.Manifest == "" {
		return ""
	}
	doc, err := yaml.YAMLToJSON([]byte(run.Manifest))
	if err != nil || !irNeeds(doc).dra {
		return ""
	}
	si, ok := servedInstance(c, store.RunTarget{
		ConnectorID: c.ID, ArgoInstanceID: run.ArgoInstanceID, Namespace: run.ArgoNamespace,
	})
	if !ok {
		return ""
	}
	if draAbsent(si) {
		return c.Name + " serves no resource.k8s.io API, so nothing could create the device claim this run names and its pods ran without the device. Turn on the DynamicResourceAllocation gate and serve the resource.k8s.io API to fix this."
	}
	if argoBelow41(si) {
		return c.Name + " runs an Argo older than 4.1, which drops resourceClaims, so this run's pods ran without the device."
	}
	return ""
}

// argoMajorMinor reads the leading major.minor of a reported version. A digest pin
// or a floating tag carries none, and only 4.0 against 4.1 is ever asked here.
var argoMajorMinor = regexp.MustCompile(`^v?(\d+)\.(\d+)`)

// argoBelow41 reports whether an instance is known to run Argo older than 4.1. It
// is hasArgo41 in web/src/clusterCapability.ts read the other way up, over the same
// six states that file sets out: a number from the controller's own metric, a
// number off the argoexec image tag, a version string with no readable
// major.minor, the pre-metric bound, nothing read at all, and no instance to read.
// Only the two numbers and the bound can answer true.
//
// The image tag is believed here as it is believed there. The editor is where that
// number gets its caveat; a picker row has nowhere to put the sentence, and a
// cluster wrongly refused on a tag the operator wrote gets complained about, where
// a run dispatched onto a 4.0 controller does not.
//
// Everything else read nothing, and nothing read is not an old cluster. A
// connector too old to report a version must not take its cluster off the picker.
func argoBelow41(si store.ServedInstance) bool {
	if si.ArgoVersion == "" {
		// A controller that answered and served no version metric predates v3.6.0.
		return si.ArgoVersionSource == store.ArgoVersionPreMetric
	}
	m := argoMajorMinor.FindStringSubmatch(strings.TrimSpace(si.ArgoVersion))
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return major < 4 || (major == 4 && minor < 1)
}

// servedInstanceBlocked matches a target against what the connector says it is
// currently serving. A connector that has never reported an instance (an older
// build, or one that has not sent a heartbeat since enrolling) reports nothing here and
// is left alone: reading an empty list as "serves nothing" would take every such
// cluster off the picker.
func servedInstanceBlocked(c store.Connector, t store.RunTarget) string {
	if len(c.ServedInstances) == 0 {
		return ""
	}
	si, ok := servedInstance(c, t)
	if !ok {
		return clusterNotServed
	}
	if !si.Healthy {
		return clusterUnhealthy
	}
	return ""
}

// servedInstance is the instance a target names, and false when the connector
// serves nothing under that id and namespace. The zero instance reports nothing
// about itself, which is the right answer for a connector that reported nothing.
func servedInstance(c store.Connector, t store.RunTarget) (store.ServedInstance, bool) {
	for _, si := range c.ServedInstances {
		if t.ArgoInstanceID != "" && si.ArgoInstanceID != t.ArgoInstanceID {
			continue
		}
		if si.Namespace != t.Namespace {
			continue
		}
		return si, true
	}
	return store.ServedInstance{}, false
}

// podWaitSamplesFloor is how many measured waits a cluster's median has to come
// off before it is allowed to move a run. Below ten the median is one or two
// pods' luck, and a single scale-up would clear podWaitMargin on its own.
const podWaitSamplesFloor = 10

// podWaitMargin is how much quicker another cluster has to be before it takes a
// run off the choice the submitter actually made. It is set at the cost of a node
// scale-up, sixty to ninety seconds, because a cluster growing a node looks
// congested and that confound cannot be removed. A median above this is a
// cluster where most pods waited that long, which is congestion however it got
// there.
const podWaitMargin = 60 * time.Second

// placeRun returns the cluster that takes the run and the record of what it passed
// over on the way. ok is false when nothing ranked can take it, and that run waits.
// It is also false while a cluster ranked above every eligible one is still being
// read for the run's templates, and that cluster is then absent from Skipped.
//
// Eligibility is settled per cluster before load is read at all, so the quickest
// cluster on the list still loses to being able to run the workflow. Among the
// eligible, the highest-ranked one takes the run unless preferQuieter finds one of
// the submitter's lower choices measurably quicker.
//
// A run with no ranking places to the target it already carries and skips
// nothing, which is every trigger fire and every run submitted before any of this
// existed.
func (s *Server) placeRun(run store.Run) (store.RunTarget, store.RunPlacement, bool) {
	placement := store.DecodePlacement(run.Placement)
	if len(placement.Ranked) == 0 {
		return store.RunTarget{
			ConnectorID:    run.ConnectorID,
			ArgoInstanceID: run.ArgoInstanceID,
			Namespace:      run.ArgoNamespace,
		}, placement, true
	}
	placement.Choice, placement.Skipped, placement.PodWaitSeconds = 0, nil, nil
	needs := s.needsOf(run)

	blocked := map[int]string{}
	unread := false
	for i, t := range placement.Ranked {
		reason := s.clusterBlocked(run, needs, t)
		if reason == "" && !unread {
			return s.preferQuieter(run, needs, placement, blocked, i)
		}
		if reason == clusterTemplatesUnread {
			unread, reason = true, ""
		}
		blocked[i] = reason
	}
	for i, t := range placement.Ranked {
		if blocked[i] == "" {
			continue
		}
		placement.Skipped = append(placement.Skipped, store.RunPlacementSkip{RunTarget: t, Reason: blocked[i]})
	}
	return store.RunTarget{}, placement, false
}

// preferQuieter settles which of the eligible ranked clusters takes the run, given
// that first is the highest-ranked one that can. Every cluster it may choose is
// one the submitter ranked themselves and one clusterBlocked has already cleared,
// so the worst this can get wrong is which of somebody's own choices they get.
//
// It abstains unless every remaining eligible cluster carries a median pod wait
// off at least podWaitSamplesFloor measurements, leaving first with the run.
// A placer that cannot see one of its options must not reorder them: unknown is
// not fast, and it is not slow either, so a cluster nobody measured is neither
// promoted nor passed over. Abstaining is also where it stops reading, so a fleet
// nobody can measure pays one extra query per placement and no more.
func (s *Server) preferQuieter(run store.Run, needs runNeeds, placement store.RunPlacement, blocked map[int]string, first int) (store.RunTarget, store.RunPlacement, bool) {
	waits := map[int]time.Duration{}
	for i := first; i < len(placement.Ranked); i++ {
		if i > first {
			reason := s.clusterBlocked(run, needs, placement.Ranked[i])
			if reason == clusterTemplatesUnread {
				return chosen(placement, blocked, waits, first)
			}
			if reason != "" {
				blocked[i] = reason
				continue
			}
		}
		wait, ok := s.comparableWait(placement.Ranked[i])
		if !ok {
			return chosen(placement, blocked, waits, first)
		}
		waits[i] = wait
	}

	quietest := first
	for i := first + 1; i < len(placement.Ranked); i++ {
		if wait, ok := waits[i]; ok && wait < waits[quietest] {
			quietest = i
		}
	}
	if waits[first]-waits[quietest] < podWaitMargin {
		return chosen(placement, blocked, waits, first)
	}
	return chosen(placement, blocked, waits, quietest)
}

// comparableWait is a cluster's median pod wait, and false when that median may
// not move a run: the store could not answer, nothing was measured, or it came off
// too few waits to be more than luck. All three are ordinary (a store that is
// down, an idle cluster, a connector too old to report a container start) and all
// three mean the same thing here: this cluster cannot be compared with another.
func (s *Server) comparableWait(t store.RunTarget) (time.Duration, bool) {
	wait, err := s.Runs.ClusterPodWait(t.ConnectorID, t.ArgoInstanceID, time.Now().Add(-podWaitWindow))
	if err != nil || wait.Samples < podWaitSamplesFloor {
		return 0, false
	}
	return wait.Typical, true
}

// chosen finishes a placement: choice takes the run, and every ranked cluster
// above it is recorded with why it did not. A cluster with no entry in blocked was
// eligible and was passed over on load, which is the only skip that carries a
// number and not a state.
//
// The two waits are written only when load is what decided this, so an absent
// podWaitSeconds on the placement says the submitter's own order stood.
func chosen(placement store.RunPlacement, blocked map[int]string, waits map[int]time.Duration, choice int) (store.RunTarget, store.RunPlacement, bool) {
	for i := 0; i < choice; i++ {
		skip := store.RunPlacementSkip{RunTarget: placement.Ranked[i], Reason: blocked[i]}
		if skip.Reason == "" {
			passed, took := wholeSeconds(waits[i]), wholeSeconds(waits[choice])
			skip.Reason, skip.PodWaitSeconds = clusterBusier, &passed
			placement.PodWaitSeconds = &took
		}
		placement.Skipped = append(placement.Skipped, skip)
	}
	placement.Choice = choice + 1
	return placement.Ranked[choice], placement, true
}

// wholeSeconds is a wait as the record spells it, rounded the way the picker
// rounds it so the two cannot report one measurement two ways.
func wholeSeconds(d time.Duration) int {
	return int(d.Round(time.Second) / time.Second)
}

// encodePlacement is the column's value, and nil for a run that ranked nothing so
// the row keeps the NULL every run without a ranking has.
func encodePlacement(p store.RunPlacement) json.RawMessage {
	if len(p.Ranked) == 0 {
		return nil
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil
	}
	return raw
}

// runClusterOption is one row of the cluster picker: a target, whether it can
// take a run now, and if not why not. Ineligible clusters are returned and not
// filtered out: a missing row is indistinguishable from a missing cluster,
// and "the connector has not been seen since Tuesday" is something the reader can
// act on where an absence is not.
type runClusterOption struct {
	ConnectorID    string `json:"connectorId"`
	ConnectorName  string `json:"connectorName"`
	ArgoInstanceID string `json:"argoInstanceId,omitempty"`
	Namespace      string `json:"namespace"`
	Available      bool   `json:"available"`
	// Reason is one of the tokens above, set only when Available is false.
	Reason string `json:"reason,omitempty"`
	// Rank is this cluster's place in the ranking the picker opens on, 1 for the
	// first choice, and 0 for a cluster that ranking does not name.
	Rank int `json:"rank,omitempty"`
	// Unschedulable is how many runs on this cluster right now are holding a pod
	// the scheduler will not place, whoever submitted them. It leaves
	// Available alone: refusing on it needs a threshold, and one picked before
	// anybody has watched this number on a real fleet would be invented.
	// Shown to the person choosing, acted on by nothing.
	//
	// Null when the store could not answer, which is not zero. Both this and the
	// wait below carry the key always and omit nothing, because a reader that sees
	// no key cannot tell a quiet cluster from one nobody could measure, and the
	// quiet reading is the dangerous one: it makes an unreachable cluster look like
	// the best place to put work.
	Unschedulable *int `json:"unschedulable"`
	// PodWaitSeconds is the median time a pod waited for a node here lately, over
	// PodWaitSamples measurements. This number separates two clusters
	// where nothing is wrong, which Unschedulable cannot. Null means nothing was
	// measured, and a ranker must treat that as unknown, not as fast.
	PodWaitSeconds *int `json:"podWaitSeconds"`
	// PodWaitSamples is how many node waits PodWaitSeconds came off, so a caller
	// can decide how much to trust it. Zero whenever PodWaitSeconds is null.
	PodWaitSamples int `json:"podWaitSamples"`
}

// podWaitWindow is how far back the pod-wait median looks. It is a trade between
// staleness and having any samples at all: a cluster that got slow shows it as
// soon as one pod gets through, and a cluster that recovered keeps looking slow
// for up to this long, which is the staleness anything ranking on it inherits.
const podWaitWindow = time.Hour

// loadOf reads both load signals for one instance. Neither may fail
// into a zero: the picker still opens without them, but it says it does
// not know and does not say the cluster is quiet.
func (s *Server) loadOf(o *runClusterOption, connectorID, argoInstanceID string) {
	if stuck, err := s.Runs.CountUnschedulableRunsOnCluster(connectorID, argoInstanceID); err == nil {
		o.Unschedulable = &stuck
	}
	wait, err := s.Runs.ClusterPodWait(connectorID, argoInstanceID, time.Now().Add(-podWaitWindow))
	if err != nil || !wait.Known() {
		return
	}
	secs := wholeSeconds(wait.Typical)
	o.PodWaitSeconds, o.PodWaitSamples = &secs, wait.Samples
}

// runClustersView is the picker's whole payload.
type runClustersView struct {
	Clusters []runClusterOption `json:"clusters"`
	// Machines are the caller's own, kept apart because no ranking ever holds one.
	Machines []runMachineOption `json:"machines"`
}

// runMachineOption is one of the caller's machines, with the target a run on it names.
type runMachineOption struct {
	ConnectorID    string `json:"connectorId"`
	Name           string `json:"name"`
	Status         string `json:"status"`
	Namespace      string `json:"namespace"`
	ArgoInstanceID string `json:"argoInstanceId"`
}

// machineOptions lists actorID's own machines in the team. Nobody else may send
// a run to one, so nobody else is offered it.
func (s *Server) machineOptions(owner, actorID string) ([]runMachineOption, error) {
	out := []runMachineOption{}
	if actorID == "" {
		return out, nil
	}
	conns, err := s.Connectors.ListConnectors(owner)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for _, c := range conns {
		if isMachine(c) && c.OwnerUserID == actorID {
			out = append(out, runMachineOption{
				ConnectorID: c.ID, Name: c.Name, Status: connectorStatus(c, now),
				Namespace: machineNamespace, ArgoInstanceID: machineArgoInstance,
			})
		}
	}
	return out, nil
}

// clusterOptions is every cluster this team could rank, in the order the picker
// shows them: the ranking they used last first, in that order, then everything
// else. A team that has never ranked gets every available cluster ranked in
// listing order, because opening on an empty list would ask them to rank three
// clusters before they can press Run. A namespace that lacks only this workflow's
// template is ranked too: the first run saves this order for every workflow.
//
// teamIDs are the caller's, as on a run: without them a template a team-mate shares
// would look like one dagweave does not hold.
func (s *Server) clusterOptions(owner, actorID, workflowID string, teamIDs []string) ([]runClusterOption, error) {
	conns, err := s.Connectors.ListConnectors(owner)
	if err != nil {
		return nil, err
	}
	// These are all clusterBlocked reads, so this asks what a dispatch of this workflow would.
	probe := store.Run{OwnerID: owner, ActorID: actorID, WorkflowID: workflowID, TeamIDs: teamIDs}
	needs := s.needsOf(probe)
	targets := []store.RunTarget{}
	for _, c := range conns {
		if isMachine(c) {
			continue
		}
		for _, si := range c.ServedInstances {
			targets = append(targets, store.RunTarget{ConnectorID: c.ID, ArgoInstanceID: si.ArgoInstanceID, Namespace: si.Namespace})
		}
	}
	s.awaitTemplates(probe, needs, targets, false)

	opts := []runClusterOption{}
	for _, c := range conns {
		// A ranking is followed with nobody watching, so a laptop is never in one.
		if isMachine(c) {
			continue
		}
		for _, si := range c.ServedInstances {
			t := store.RunTarget{ConnectorID: c.ID, ArgoInstanceID: si.ArgoInstanceID, Namespace: si.Namespace}
			reason := s.clusterBlocked(probe, needs, t)
			// Nobody has said the template is missing, so nothing rules it out.
			if reason == clusterTemplatesUnread {
				reason = ""
			}
			opt := runClusterOption{
				ConnectorID:    c.ID,
				ConnectorName:  c.Name,
				ArgoInstanceID: si.ArgoInstanceID,
				Namespace:      si.Namespace,
				Available:      reason == "",
				Reason:         reason,
			}
			// A load signal nobody can read is worth less than a picker that opens.
			s.loadOf(&opt, c.ID, si.ArgoInstanceID)
			opts = append(opts, opt)
		}
	}

	last, err := s.Runs.LastRankedTargets(owner)
	if err != nil {
		return nil, err
	}
	rank := map[store.RunTarget]int{}
	for i, t := range last {
		rank[t] = i + 1
	}
	if len(rank) == 0 {
		next := 0
		for _, o := range opts {
			if !o.Available && o.Reason != clusterNoTemplate {
				continue
			}
			next++
			rank[o.target()] = next
		}
	}
	for i := range opts {
		opts[i].Rank = rank[opts[i].target()]
	}
	// Ranked first in their own order, then the rest as the connectors listed them.
	sort.SliceStable(opts, func(i, j int) bool {
		a, b := opts[i].Rank, opts[j].Rank
		if (a == 0) != (b == 0) {
			return b == 0
		}
		return a < b
	})
	return opts, nil
}

// target is the option as the ranking spells it.
func (o runClusterOption) target() store.RunTarget {
	return store.RunTarget{ConnectorID: o.ConnectorID, ArgoInstanceID: o.ArgoInstanceID, Namespace: o.Namespace}
}

// listRunClusters is GET /api/workflows/{id}/clusters: what the run picker shows.
// It is workflow-scoped and gated on the same workflow:run permission as starting
// the run, because it answers "where could I run this". It may wait up to
// templateListingWait for the clusters to say which templates they have.
func (s *Server) listRunClusters(w http.ResponseWriter, r *http.Request) {
	workflowID := r.PathValue("id")
	// needsOf below swallows this read, so without it the picker answers a question about somebody else's workflow with the caller's own clusters.
	_, obj, err := store.OwnedWorkflow(s.Store, workflowID, s.ownerID(r))
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowRun, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	teamIDs, err := s.callerTeamIDs(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	opts, err := s.clusterOptions(s.ownerID(r), s.actorID(r), workflowID, teamIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	machines, err := s.machineOptions(s.ownerID(r), s.actorID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, runClustersView{Clusters: opts, Machines: machines})
}
