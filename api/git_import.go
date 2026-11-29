package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/fidelity"
	sigsyaml "sigs.k8s.io/yaml"
)

// gitImportRequest is the body of POST /api/git/import. Branch and Path are
// optional: an empty Branch imports from the repo's default ref, and an empty
// Path walks the whole repo.
type gitImportRequest struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	Path   string `json:"path"`
}

// gitImportSource is the seam the git-import handler reads: it mints a repo-scoped
// install token and reads that repo's YAML on a branch. *ghapp.Client satisfies it
// in production; a test double injects fixed repo contents. It layers the
// contents API on top of the same RepoInstallationToken that Publish-via-app uses.
type gitImportSource interface {
	RepoInstallationToken(ctx context.Context, owner, name string) (token string, ok bool, err error)
	ListRepoYAML(ctx context.Context, token, owner, name, branch, subpath string) ([]string, error)
	FetchRepoFile(ctx context.Context, token, owner, name, path, branch string) ([]byte, error)
}

// gitImportSource returns the import source, or nil when the GitHub App is
// unconfigured. It prefers the test-injected source, then the real client,
// returning an untyped nil so callers avoid the typed-nil interface trap.
func (s *Server) gitImportSource() gitImportSource {
	if s.githubImport != nil {
		return s.githubImport
	}
	if s.GitHubApp != nil {
		return s.GitHubApp
	}
	return nil
}

// argoKinds is the set of manifest kinds git-import will decompile. A repo holds
// arbitrary YAML (CI config, plain k8s manifests); only these Argo kinds are
// workflows. An empty/unknown kind is not imported, so an import never turns a
// random YAML file into a workflow.
var argoKinds = map[string]bool{
	"Workflow":                true,
	"WorkflowTemplate":        true,
	"CronWorkflow":            true,
	"ClusterWorkflowTemplate": true,
}

// isArgoManifest reports whether a single YAML document declares one of the Argo
// workflow kinds, tolerating malformed input (an unparseable doc is not Argo).
func isArgoManifest(doc []byte) bool {
	kind, ok := manifestKind(doc)
	return ok && argoKinds[kind]
}

// manifestKind reads a doc's kind, reporting false when it will not parse at all
// so callers can tell "wrong kind" apart from "broken YAML".
func manifestKind(doc []byte) (string, bool) {
	var m struct {
		Kind string `json:"kind"`
	}
	if err := sigsyaml.Unmarshal(doc, &m); err != nil {
		return "", false
	}
	return m.Kind, m.Kind != ""
}

// gitImport serves POST /api/git/import: import every Argo manifest in a GitHub
// repo (on a branch, optionally under a path) as workflows in the caller's
// workspace. It reuses Publish-via-app's credential path (the repo's short-lived
// installation token) so the user never pastes a PAT, and it decompiles and
// creates each manifest through the same createOwnedWorkflow gate the bulk-import
// paste uses, returning the identical per-item results shape.
//
// With the GitHub App unconfigured this is a clean 400 ("GitHub App not
// configured"), never a 500. A repo behind an installation the caller's team
// has not claimed is a 403; one the App cannot reach at all is a 404.
//
// A non-Argo file (or one document within a multi-doc file) is skipped, and a bad
// Argo manifest is a failed item; neither aborts the import. The one hard stop is
// an admission block (the verification gate): that item is blocked and
// every remaining one is skipped, exactly like bulk import.
func (s *Server) gitImport(w http.ResponseWriter, r *http.Request) {
	var req gitImportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	owner, name, err := splitOwnerRepo(req.Repo)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	src := s.gitImportSource()
	if src == nil {
		writeError(w, http.StatusBadRequest, errors.New("the GitHub App isn't set up on this server"))
		return
	}

	mine, err := s.callerOwnsRepo(r, req.Repo)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Asked before the mint, and worded like the trigger gate: true whether the installation is another team's or nobody's.
	if !mine {
		s.auditRepoRefusal(r, authz.ActionRepoRead, req.Repo)
		writeError(w, http.StatusForbidden, errors.New("the GitHub App can't see that repository. Add it to the app's installation on GitHub"))
		return
	}

	token, ok, err := src.RepoInstallationToken(r.Context(), owner, name)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("the GitHub App isn't installed on that repository"))
		return
	}

	// The App can reach the repo: require repo:read before we read on the
	// installation's behalf (RBAC seam, a no-op when RBAC is off).
	if err := s.authorize(r, authz.ActionRepoRead, authz.Object{Type: "repo", ID: req.Repo}); err != nil {
		writeAuthzErr(w, err)
		return
	}

	paths, err := src.ListRepoYAML(r.Context(), token, owner, name, req.Branch, req.Path)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}

	owner_ := s.ownerID(r)
	results := make([]importItemResult, 0, len(paths))
	imported := 0
	stopped := false
	for _, path := range paths {
		if stopped {
			results = append(results, importItemResult{Name: path, Status: importSkipped})
			continue
		}
		content, err := src.FetchRepoFile(r.Context(), token, owner, name, path, req.Branch)
		if err != nil {
			// A single unreadable file fails that item; the import continues.
			results = append(results, importItemResult{Name: path, Status: importFailed, Error: err.Error()})
			continue
		}
		// A repo file may hold several `---`-separated manifests; import each.
		for i, doc := range splitYAMLDocuments(content) {
			itemResult, block := s.importOneRepoDoc(r, owner_, doc, i)
			results = append(results, itemResult)
			switch itemResult.Status {
			case importImported:
				imported++
			case importBlocked:
				stopped = block
			}
			if stopped {
				break
			}
		}
	}

	writeJSON(w, http.StatusOK, importBulkResponse{Imported: imported, Results: results})
}

// importOneRepoDoc decompiles + creates one YAML document from a repo file,
// mirroring the bulk importer's per-item handling. A non-Argo document is skipped
// (a repo holds arbitrary YAML); an Argo manifest the decompiler or the create path
// refuses is failed. block is true only when the account can take no more of them,
// which is already true of every item still to come, so the caller halts there.
func (s *Server) importOneRepoDoc(r *http.Request, owner string, doc []byte, idx int) (importItemResult, bool) {
	name := manifestName(doc, idx)
	if !isArgoManifest(doc) {
		return importItemResult{Name: name, Status: importSkipped}, false
	}

	wf, err := decompiler.Decompile(doc)
	if err != nil {
		return importItemResult{Name: name, Status: importFailed, Error: err.Error()}, false
	}
	if wf.Name != "" {
		name = wf.Name
	}
	irJSON, err := json.Marshal(wf)
	if err != nil {
		return importItemResult{Name: name, Status: importFailed, Error: err.Error()}, false
	}

	id, err := s.createOwnedWorkflow(r, owner, irJSON, nameOf(irJSON))
	if err != nil {
		var blocked *createBlockedError
		if errors.As(err, &blocked) {
			if blocked.perItem {
				return importItemResult{Name: name, Status: importFailed, Error: blocked.err.Error(), Code: blocked.code}, false
			}
			return importItemResult{Name: name, Status: importBlocked, Error: blocked.err.Error(), Code: blocked.code}, true
		}
		return importItemResult{Name: name, Status: importFailed, Error: err.Error()}, false
	}
	// Scored from the source bytes, so the row says what the saved workflow is missing.
	rep := fidelity.Assess(doc)
	return importItemResult{Name: name, Status: importImported, ID: id, Fidelity: &rep}, false
}
