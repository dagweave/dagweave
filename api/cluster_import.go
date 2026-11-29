package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/fidelity"
	"github.com/dagweave/dagweave/store"
)

// listResourcesTimeout bounds how long a cluster list/import waits for a connector
// to answer ONE page of a ListResources enumeration. The connector lists a page and
// streams the reply back over its ReportStatus stream; a few seconds is plenty when
// it is connected. What running out means is explainSilence's job and not this
// timer's. A whole namespace is as many of these as it has pages.
// A var only so a test can sit through it.
var listResourcesTimeout = 20 * time.Second

// clusterListMaxBytes is how much manifest dagweave will take custody of from one
// paged enumeration of a namespace: the whole loop, not one page of it. The cursor
// gives reach but not an unbounded import, and this is what clusterImport decompiles
// inside a single request.
const clusterListMaxBytes = 16 << 20

// clusterListBudget bounds the whole paged enumeration, where listResourcesTimeout
// bounds one page of it. Fifty thousand CronWorkflow stubs weigh almost nothing and
// still cost 288 round trips, half of them through the connector_command_replies
// bytea round trip, so bytes alone leave a request that hangs for minutes. Checked
// between pages, so one already in flight is not cut short.
// A var only so a test can sit through it.
var clusterListBudget = 60 * time.Second

// clusterScoreBudget bounds how long clusterList spends scoring what it found.
// fidelity.Assess is a decompile and a compile per manifest, which
// BenchmarkAssessCorpus measures at roughly 6.7 microseconds a byte, so scoring
// the 16 MiB a listing may carry would be near two minutes inside one request.
// Past the budget the remaining definitions come back unscored, which the picker
// says out loud. A var only so a test can shrink it.
var clusterScoreBudget = 5 * time.Second

// clusterListing is one completed enumeration of a namespace: the definitions
// dagweave kept, and what stopped it short if anything did. stoppedAt is empty when
// the namespace came back whole, and otherwise names the bound that fired, so a
// caller quotes the one that really ended the listing.
type clusterListing struct {
	items     []*connectorv1.ListResourcesResult_Item
	stoppedAt string
}

func (l clusterListing) truncated() bool { return l.stoppedAt != "" }

// clusterListRequest selects which served cluster/namespace to enumerate. The
// (argoInstanceId, namespace) pair is the caller's, and authorizeClusterTarget
// matches it against the connector's heartbeated topology (the same list the
// connector's own resolver routes on) before any of it is enqueued.
type clusterListRequest struct {
	ConnectorID    string `json:"connectorId"`
	ArgoInstanceID string `json:"argoInstanceId"`
	Namespace      string `json:"namespace"`
}

// clusterResourceView is one importable definition shown in the picker: enough to
// identify and select it, without shipping the manifest bytes to the browser.
type clusterResourceView struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	// Fidelity is what importing this would cost, scored here because the manifest bytes never reach the picker.
	Fidelity fidelity.Report `json:"fidelity"`
}

// clusterListResponse is what the picker gets back: the definitions dagweave kept,
// and whether it stopped before the end of what the connector sent. Truncated is
// why this is an object and not a bare array: a clipped list that looks complete
// is worse than no clip at all.
type clusterListResponse struct {
	Items     []clusterResourceView `json:"items"`
	Truncated bool                  `json:"truncated"`
}

// clusterImportRequest imports the named definitions from a served cluster/namespace.
type clusterImportRequest struct {
	ConnectorID    string   `json:"connectorId"`
	ArgoInstanceID string   `json:"argoInstanceId"`
	Namespace      string   `json:"namespace"`
	Names          []string `json:"names"`
}

// clusterList serves POST /api/cluster/list: enumerate the importable Argo
// definitions (WorkflowTemplates, CronWorkflows) in a served cluster/namespace
// through the owning connector, for the import picker. Returns identity only
// (kind/name/namespace); manifests are fetched again at import time.
func (s *Server) clusterList(w http.ResponseWriter, r *http.Request) {
	var req clusterListRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.authorizeClusterTarget(w, r, req.ConnectorID, req.ArgoInstanceID, req.Namespace); err != nil {
		return // response already written
	}
	list, err := s.listClusterResources(r.Context(), req.ConnectorID, req.ArgoInstanceID, req.Namespace)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	out := make([]clusterResourceView, 0, len(list.items))
	deadline := time.Now().Add(clusterScoreBudget)
	for _, it := range list.items {
		// An unscored row is accurate; a row scored after the user gave up is not.
		score := fidelity.Report{Grade: fidelity.GradeUnscored}
		if time.Now().Before(deadline) {
			score = fidelity.Assess(it.GetManifestYaml())
		}
		out = append(out, clusterResourceView{
			Kind:      it.GetKind(),
			Name:      it.GetName(),
			Namespace: it.GetNamespace(),
			Fidelity:  score,
		})
	}
	writeJSON(w, http.StatusOK, clusterListResponse{Items: out, Truncated: list.truncated()})
}

// clusterImport serves POST /api/cluster/import: import the selected definitions
// from a served cluster/namespace. It re-lists through the connector, filters to
// the requested names, and runs each manifest through the same decompile+create
// tail as git-import, with identical per-item results and admission-stop semantics.
func (s *Server) clusterImport(w http.ResponseWriter, r *http.Request) {
	var req clusterImportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.authorizeClusterTarget(w, r, req.ConnectorID, req.ArgoInstanceID, req.Namespace); err != nil {
		return // response already written
	}
	list, err := s.listClusterResources(r.Context(), req.ConnectorID, req.ArgoInstanceID, req.Namespace)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	want := make(map[string]bool, len(req.Names))
	for _, n := range req.Names {
		want[n] = true
	}

	owner := s.ownerID(r)
	items := list.items
	results := make([]importItemResult, 0, len(req.Names))
	found := make(map[string]bool, len(req.Names))
	imported := 0
	stopped := false
	for i, it := range items {
		if !want[it.GetName()] {
			continue
		}
		found[it.GetName()] = true
		if stopped {
			results = append(results, importItemResult{Name: it.GetName(), Status: importSkipped})
			continue
		}
		itemResult, block := s.importOneRepoDoc(r, owner, it.GetManifestYaml(), i)
		results = append(results, itemResult)
		switch itemResult.Status {
		case importImported:
			imported++
		case importBlocked:
			stopped = block
		}
	}
	// Without a row of its own a requested name just vanishes, and a clip is exactly how one goes missing.
	for _, n := range req.Names {
		if found[n] {
			continue
		}
		reason := fmt.Sprintf("%q isn't in namespace %q", n, req.Namespace)
		if list.truncated() {
			reason += ". The list was clipped at " + list.stoppedAt + ", so it may be further down"
		}
		results = append(results, importItemResult{Name: n, Status: importFailed, Error: reason})
	}
	writeJSON(w, http.StatusOK, importBulkResponse{Imported: imported, Results: results})
}

// listClusterResources enumerates a namespace across as many pages as the connector
// hands out: an empty cursor asks for the first, and each reply's next_cursor asks
// for the one after it until it comes back empty. next_cursor is the only thing that
// ends the loop. A page carrying no items can still carry a cursor (a kind that
// turns out to be empty is exactly that page), so counting items would stop the
// enumeration somewhere in the middle of the namespace and call it the end.
//
// A cursor the connector refuses means the enumeration it was issued against is
// gone: an expired snapshot, another target, a connector upgraded mid-list. It
// will not resume from a newer snapshot, because that is how a definition gets
// listed twice or skipped, so the answer is to start again from an empty cursor,
// once, discarding every page read against the snapshot that went away. A refusal
// the fresh enumeration gets too is the caller's to read.
//
// A page that fails takes the whole listing with it, error and no items: half a
// namespace read is not a namespace, and clusterImport re-lists through here before
// it creates anything, so a broken listing imports nothing. Stopping at
// clusterListMaxBytes or clusterListBudget is different: every page read is good,
// there are just more of them than dagweave will take in one go, and stoppedAt says
// which bound ended it.
func (s *Server) listClusterResources(ctx context.Context, connectorID, argoInstanceID, namespace string) (clusterListing, error) {
	var out clusterListing
	budget := clusterListMaxBytes
	deadline := time.Now().Add(clusterListBudget)
	cursor, restarted := "", false

	for {
		res, err := s.listResourcePage(ctx, connectorID, argoInstanceID, namespace, cursor)
		if err != nil {
			return clusterListing{}, err
		}
		if msg := res.GetError(); msg != "" {
			// A first page carries no cursor, so its refusal is about something else.
			if cursor == "" || restarted {
				return clusterListing{}, errors.New(msg)
			}
			out, budget, cursor, restarted = clusterListing{}, clusterListMaxBytes, "", true
			continue
		}
		for _, it := range res.GetItems() {
			budget -= len(it.GetManifestYaml())
			if budget < 0 {
				out.stoppedAt = fmt.Sprintf("%d bytes of manifest", clusterListMaxBytes)
				return out, nil
			}
			out.items = append(out.items, it)
		}
		if cursor = res.GetNextCursor(); cursor == "" {
			return out, nil
		}
		if time.Now().After(deadline) {
			out.stoppedAt = clusterListBudget.String() + " of paging"
			return out, nil
		}
	}
}

// listResourcePage sends one ListResources command to a connector and waits for its
// reply, correlated by command_id over the ReportStatus stream. Each page is its own
// command with its own id and its own waiter. A connector with no live command
// stream (nothing drains the command) surfaces as a timeout.
func (s *Server) listResourcePage(ctx context.Context, connectorID, argoInstanceID, namespace, cursor string) (*connectorv1.ListResourcesResult, error) {
	cmdID, err := newCommandID()
	if err != nil {
		return nil, err
	}
	ch, release := s.Dispatcher.AwaitList(connectorID, cmdID)
	defer release()

	if err := s.Dispatcher.Enqueue(connectorID, &connectorv1.Command{
		CommandId: cmdID,
		Payload: &connectorv1.Command_ListResources{
			ListResources: &connectorv1.ListResources{
				Target: &connectorv1.ResourceTarget{
					ArgoInstanceId: argoInstanceID,
					Namespace:      namespace,
				},
				Cursor: cursor,
			},
		},
	}); err != nil {
		return nil, err
	}

	timer := time.NewTimer(listResourcesTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		return res, nil
	case <-timer.C:
		return nil, s.explainSilence(connectorID, listResourcesTimeout, "list a namespace with fewer definitions in it")
	}
}

// authorizeOwnedConnector gates a cluster read/import on the caller both passing
// connector-read policy and owning the connector, so import can only reach a
// cluster the caller's own connector serves. It writes the response on failure
// (authz error via writeAuthzErr; unknown-or-not-yours as a uniform 404 that does
// not leak whether the connector exists) and returns a non-nil error so the caller
// stops. It verifies the connector and nothing under it, so a caller who also names
// something inside the cluster wants authorizeClusterTarget.
func (s *Server) authorizeOwnedConnector(w http.ResponseWriter, r *http.Request, connectorID string) (store.Connector, error) {
	c, obj, err := store.OwnedConnector(s.Connectors, connectorID, s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusNotFound, errors.New("cluster not found"))
		return store.Connector{}, err
	}
	if err := s.authorize(r, authz.ActionConnectorRead, obj); err != nil {
		writeAuthzErr(w, err)
		return store.Connector{}, err
	}
	return c, nil
}

// errTargetNotServed is what a caller naming a cluster target their own connector
// does not serve gets. It is a 404 and not a 403 because as far as this connector is
// concerned the target is not there, and the served list is already on GET
// /api/connectors for the same caller, so saying so gives nothing away.
var errTargetNotServed = errors.New("that cluster doesn't have that Argo instance and namespace")

// authorizeClusterTarget is authorizeOwnedConnector plus a check on the pair: the
// (argoInstanceId, namespace) the caller named has to be one the connector's last
// heartbeat says it serves. The ownership gate only verifies the connector id, so
// without this an owned connector's channel carries any namespace it can reach, and
// the operator's ArgoConnection allowlist is the only thing left refusing.
//
// Both halves of the pair are compared. One namespace name can exist on every
// instance a connector serves, so a namespace-only match reads whichever instance
// answered first.
func (s *Server) authorizeClusterTarget(w http.ResponseWriter, r *http.Request, connectorID, argoInstanceID, namespace string) error {
	c, err := s.authorizeOwnedConnector(w, r, connectorID)
	if err != nil {
		return err
	}
	for _, si := range c.ServedInstances {
		if si.ArgoInstanceID == argoInstanceID && si.Namespace == namespace {
			return nil
		}
	}
	writeError(w, http.StatusNotFound, errTargetNotServed)
	return errTargetNotServed
}
