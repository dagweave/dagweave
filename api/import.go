package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/fidelity"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
	sigsyaml "sigs.k8s.io/yaml"
)

// Bulk-import per-item statuses.
const (
	importImported = "imported" // decompiled + created; ID is set.
	importFailed   = "failed"   // this manifest cannot be imported; batch continues.
	importBlocked  = "blocked"  // the account can take no more of them; batch stops here.
	importSkipped  = "skipped"  // an item after a block that was not attempted.
)

// importItemResult is the outcome of one manifest in a bulk import. Status is one
// of the import* constants. ID is set only when imported; Error/Code only on a
// failure or a block.
type importItemResult struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	ID     string `json:"id,omitempty"`
	Error  string `json:"error,omitempty"`
	Code   string `json:"code,omitempty"`
	// Fidelity says what this manifest lost on the way in; absent when nothing was created.
	Fidelity *fidelity.Report `json:"fidelity,omitempty"`
}

// importBulkResponse is the per-item summary returned by POST /api/import/bulk.
// Imported is the count that landed as workflows; Results preserves input order.
type importBulkResponse struct {
	Imported int                `json:"imported"`
	Results  []importItemResult `json:"results"`
}

// importBulk imports a multi-document Argo manifest paste (or the concatenation
// of several uploaded files) as workflows in the caller's workspace. The raw
// request body is split on YAML document boundaries and each manifest is
// decompiled through the same decompiler the single-canvas /api/decompile flow
// uses, then created through createOwnedWorkflow (the same owner-scoped path as
// POST /api/workflows), so the onboarding verification gate applies to
// every item.
//
// A manifest that cannot be imported is a failed item and does not abort the batch,
// whether the decompiler refused it or createOwnedWorkflow did: a bad field or a
// catalog ref that does not resolve says nothing about the next document. An
// admission stop is the exception, because a gate is already true of every
// item still to come. That item is marked blocked and the rest are skipped, so the
// caller does not collect the same denial forty times over.
func (s *Server) importBulk(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowCreate, authz.Object{Type: "workflow"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	docs := splitYAMLDocuments(body)
	if len(docs) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("couldn't find any YAML manifests in what you pasted or uploaded"))
		return
	}

	owner := s.ownerID(r)
	results := make([]importItemResult, 0, len(docs))
	imported := 0
	stopped := false
	for i, doc := range docs {
		name := manifestName(doc, i)
		if stopped {
			results = append(results, importItemResult{Name: name, Status: importSkipped})
			continue
		}

		// An unparseable doc falls through, so Decompile says why instead of it vanishing as a skip.
		if kind, ok := manifestKind(doc); ok && !argoKinds[kind] {
			results = append(results, importItemResult{Name: name, Status: importSkipped, Error: "not an Argo workflow (its kind is " + kind + ")"})
			continue
		}

		wf, err := decompiler.Decompile(doc)
		if err != nil {
			results = append(results, importItemResult{Name: name, Status: importFailed, Error: err.Error()})
			continue
		}
		// A decompiled workflow carries its own name; prefer it over the raw
		// metadata name so the summary matches what lands in the workspace.
		if wf.Name != "" {
			name = wf.Name
		}
		irJSON, err := json.Marshal(wf)
		if err != nil {
			results = append(results, importItemResult{Name: name, Status: importFailed, Error: err.Error()})
			continue
		}

		id, err := s.createOwnedWorkflow(r, owner, irJSON, nameOf(irJSON))
		if err != nil {
			var blocked *createBlockedError
			if errors.As(err, &blocked) {
				status := importBlocked
				if blocked.perItem {
					status = importFailed
				} else {
					stopped = true
				}
				results = append(results, importItemResult{
					Name:   name,
					Status: status,
					Error:  blocked.err.Error(),
					Code:   blocked.code,
				})
				continue
			}
			// A store/engine failure is not a deliberate admission stop, so treat it
			// like a bad manifest: fail this item and keep going.
			results = append(results, importItemResult{Name: name, Status: importFailed, Error: err.Error()})
			continue
		}
		// Scored from the source bytes, so the row says what the saved workflow is missing.
		rep := fidelity.Assess(doc)
		results = append(results, importItemResult{Name: name, Status: importImported, ID: id, Fidelity: &rep})
		imported++
	}

	writeJSON(w, http.StatusOK, importBulkResponse{Imported: imported, Results: results})
}

// splitYAMLDocuments splits a multi-document YAML stream into its individual
// manifests on the `---` document separators, per the YAML spec (so a `---`
// inside a quoted string is not a boundary). Empty/whitespace-only documents are
// dropped. It is best-effort: a read error stops the split and returns whatever
// was parsed so far, leaving the malformed tail to surface as a decompile error
// per item and not fail the whole request.
func splitYAMLDocuments(data []byte) [][]byte {
	reader := k8syaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(data)))
	var docs [][]byte
	for {
		doc, err := reader.Read()
		if err != nil {
			break // io.EOF or a read error: stop with what we have.
		}
		if len(bytes.TrimSpace(doc)) == 0 {
			continue
		}
		docs = append(docs, doc)
	}
	return docs
}

// manifestName pulls a display name out of a raw manifest for the result summary,
// tolerating malformed input. It prefers metadata.name, then metadata.generateName
// (with Argo's trailing "-" trimmed), then a positional "manifest N" fallback so
// even an unparseable document has a stable label.
func manifestName(doc []byte, idx int) string {
	var m struct {
		Metadata struct {
			Name         string `json:"name"`
			GenerateName string `json:"generateName"`
		} `json:"metadata"`
	}
	_ = sigsyaml.Unmarshal(doc, &m)
	if m.Metadata.Name != "" {
		return m.Metadata.Name
	}
	if m.Metadata.GenerateName != "" {
		return strings.TrimSuffix(m.Metadata.GenerateName, "-")
	}
	return fmt.Sprintf("manifest %d", idx+1)
}
