package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// ArchiveSource reads Argo's workflow archive on a cluster, as the status reports
// the connector's live watch already sends, so an archived workflow lands through
// the same path as any run dagweave did not start. No connector sends these yet:
// until one does, Server.Archive stays nil and the sync answers that plainly.
type ArchiveSource interface {
	ListArchived(ctx context.Context, connectorID string, q ArchiveQuery) ([]*connectorv1.StatusUpdate, error)
}

// ArchiveQuery narrows what the connector reads out of the archive.
type ArchiveQuery struct {
	Namespace  string
	NamePrefix string
	Limit      int
}

// featureArchive and featurePodEvents are the toggles a connector reports on its
// served instances when it can read the archive or a pod's events. Silence is off.
const (
	featureArchive   = "archive"
	featurePodEvents = "podEvents"
	featurePodLogs   = "podLogs"
)

var (
	errArchiveUnsupported = errors.New("This install can't read Argo's workflow archive yet. Update the connector, then try again.")
	errArchiveOff         = errors.New("Argo's workflow archive isn't turned on for this cluster's connector.")
)

// connectorServes reports whether any instance the connector serves reports the feature as on.
func connectorServes(c store.Connector, feature string) bool {
	for _, si := range c.ServedInstances {
		for _, f := range si.Features {
			if f.Name == feature && f.Enabled {
				return true
			}
		}
	}
	return false
}

// syncArchiveRequest narrows a sync to one cluster, namespace or name prefix.
type syncArchiveRequest struct {
	ConnectorID string `json:"connectorId,omitempty"`
	Namespace   string `json:"namespace,omitempty"`
	NamePrefix  string `json:"namePrefix,omitempty"`
}

// syncArchive is POST /api/runs/archived/sync: read the archive of every cluster
// the caller may read adopted runs from, and store what it holds as archived runs.
// Gated like the adopted list, because it files rows into that same population.
func (s *Server) syncArchive(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionRunRead, authz.Object{Type: "run"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	var req syncArchiveRequest
	if body, err := readBody(r); err == nil && len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
			return
		}
	}
	if s.Archive == nil || s.Connectors == nil {
		writeError(w, http.StatusNotImplemented, errArchiveUnsupported)
		return
	}
	ids, err := s.adoptedRunConnectors(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	synced, skipped := 0, []string{}
	for _, id := range ids {
		if req.ConnectorID != "" && req.ConnectorID != id {
			continue
		}
		c, err := s.Connectors.GetConnectorByID(id)
		if err != nil {
			continue
		}
		if !connectorServes(c, featureArchive) {
			skipped = append(skipped, id)
			continue
		}
		updates, err := s.Archive.ListArchived(r.Context(), id, ArchiveQuery{Namespace: req.Namespace, NamePrefix: req.NamePrefix, Limit: 200})
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		for _, msg := range updates {
			u := statusUpdateToPatch(msg)
			u.OwnerID, u.ConnectorID, u.Adopt, u.Archived = c.OwnerID, id, true, true
			u.CommandID = ""
			claimOwnRun(s.Runs, &u)
			run, err := s.Runs.UpdateRunStatus(u)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			if err == nil {
				linkParentRun(s.Runs, run, u)
			}
			synced++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"synced": synced, "skipped": skipped})
}

// pageSize is the page a list request gets: 50 when none is asked for, 200 at most.
func pageSize(limit int) int {
	if limit <= 0 {
		return 50
	}
	return min(limit, 200)
}

// mergeArchived is the page of live and archived rows together: each side is read
// to the end of the page, then the two are interleaved newest first and cut. The
// store caps a read at one page size, so the merge stays exact to that depth.
func (s *Server) mergeArchived(r *http.Request, owner string, live []store.Run, limit, offset int, f store.RunFilter) ([]store.Run, error) {
	ids, err := s.adoptedRunConnectors(r)
	if err != nil {
		return nil, err
	}
	f.Archived = "only"
	archived, err := s.Runs.ListAdoptedRuns(owner, viewerID(r), ids, limit+offset, 0, f)
	if err != nil {
		return nil, err
	}
	all := append(append([]store.Run{}, live...), archived...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].CreatedAt.After(all[j].CreatedAt) })
	if offset >= len(all) {
		return []store.Run{}, nil
	}
	all = all[offset:]
	if len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}
