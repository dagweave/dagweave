package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/catalog"
	"sigs.k8s.io/yaml"
)

const auditActionCatalogInstall = "catalog.install"

var errCatalogItemMissing = errors.New("That catalogue item isn't in this build.")

type catalogInstallRequest struct {
	ConnectorID    string `json:"connectorId"`
	ArgoInstanceID string `json:"argoInstanceId"`
	Namespace      string `json:"namespace"`
}

// installCatalogItem is POST /api/catalog/{id}/install: apply a catalogue item's
// WorkflowTemplate to one served target, under the name the item gives it. That name
// carries no -vN suffix, so template GC never takes it for a copy a run installed.
// It is the apply an edit on the Resources page sends, behind the same checks.
func (s *Server) installCatalogItem(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var wft, version string
	for _, it := range catalog.List() {
		if it.ID == id {
			wft, version = it.WFT, it.Version
			break
		}
	}
	if wft == "" {
		writeError(w, http.StatusNotFound, errCatalogItemMissing)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var req catalogInstallRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var m struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	if err := yaml.Unmarshal([]byte(wft), &m); err != nil || m.Kind != kindWorkflowTemplate || m.Metadata.Name == "" {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("catalogue item %s has no WorkflowTemplate to install", id))
		return
	}
	ref := clusterResourceRef{ConnectorID: req.ConnectorID, ArgoInstanceID: req.ArgoInstanceID, Namespace: req.Namespace, Kind: kindWorkflowTemplate, Name: m.Metadata.Name}
	if err := s.authorizeResourceChange(w, r, ref, authz.ActionConnectorWrite); err != nil {
		return
	}
	if err := s.sendResourceCommand(r, ref, applyCommand(kindWorkflowTemplate, []byte(wft))); err != nil {
		writeResourceErr(w, err)
		return
	}
	s.auditResource(r, auditActionCatalogInstall, ref, map[string]string{"catalogItem": id, "version": version})
	writeJSON(w, http.StatusOK, map[string]string{"name": m.Metadata.Name})
}
