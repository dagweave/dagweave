// Git links: a workflow whose source of truth is one file on one branch of a
// repo. Dagweave's copy is read-only and re-read on open and on every push.
package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/fidelity"
	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/git"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/store"
)

// gitLinkedCode is the 409 a write to a linked workflow gets; gitChangedCode is a
// push from a canvas that opened an older version of the file.
const (
	gitLinkedCode  = "git_linked"
	gitChangedCode = "git_changed"
)

var (
	errGitLinked  = errors.New("This workflow comes from Git, so it can't be changed here. Push your change to Git instead.")
	errGitChanged = errors.New("The file changed in Git since you opened it. Reload to get the new version, then make your change again.")
)

// How long a push delivery's re-read may take. It runs after the 202, so this
// bounds our work, not GitHub's wait.
const gitLinkSyncTimeout = time.Minute

// gitLinkSource is what a link reads through: import's file access plus the
// branch tip, so every file of one read comes from the same commit.
type gitLinkSource interface {
	gitImportSource
	HeadCommit(ctx context.Context, owner, repo, branch string) (ghapp.Commit, bool, error)
}

func (s *Server) gitLinkSource() gitLinkSource {
	if s.githubLinks != nil {
		return s.githubLinks
	}
	if s.GitHubApp != nil {
		return s.GitHubApp
	}
	return nil
}

// gitLinks is nil for a store that can't hold links, which no shipped one is.
func (s *Server) gitLinks() store.GitLinkStore {
	gl, _ := s.Store.(store.GitLinkStore)
	return gl
}

// linkOf returns a workflow's link. A read that fails is an error, never "not
// linked", or a linked workflow would take a save.
func (s *Server) linkOf(workflowID, owner string) (store.GitLink, bool, error) {
	gl := s.gitLinks()
	if gl == nil {
		// A store that cannot hold links has none.
		return store.GitLink{}, false, nil
	}
	l, err := gl.GetGitLink(workflowID, owner)
	if errors.Is(err, store.ErrNotFound) {
		return store.GitLink{}, false, nil
	}
	if err != nil {
		return store.GitLink{}, false, err
	}
	return l, true, nil
}

// writeLinkErr answers a link call's failure: a refusal with the status it chose,
// a missing row as 404, anything else as 500.
func writeLinkErr(w http.ResponseWriter, err error) {
	var he *httpError
	if errors.As(err, &he) {
		writeError(w, he.status, he.err)
		return
	}
	writeSentinelErr(w, err)
}

func contentHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// linkedResource is one file read into IR, with the name and kind it declares.
type linkedResource struct {
	ir   []byte
	doc  []byte
	name string
	kind string
}

// errNotArgo marks a file a folder link skips and does not fail.
var errNotArgo = errors.New("This isn't an Argo Workflow, WorkflowTemplate, ClusterWorkflowTemplate or CronWorkflow.")

// parseLinkedFile reads a file into IR. A link is to one resource, so a file with
// several is refused: "the third document" would mean something else after a reorder.
func parseLinkedFile(content []byte) (linkedResource, error) {
	docs := splitYAMLDocuments(content)
	if len(docs) == 0 {
		return linkedResource{}, errors.New("The file is empty.")
	}
	if len(docs) > 1 {
		return linkedResource{}, fmt.Errorf("The file holds %d resources. Dagweave links files that hold one.", len(docs))
	}
	doc := docs[0]
	if !isArgoManifest(doc) {
		return linkedResource{}, errNotArgo
	}
	wf, err := decompiler.Decompile(doc)
	if err != nil {
		return linkedResource{}, err
	}
	raw, err := json.Marshal(wf)
	if err != nil {
		return linkedResource{}, err
	}
	if err := ir.Validate(raw); err != nil {
		return linkedResource{}, schemaRefusal(err, raw)
	}
	kind, _ := manifestKind(doc)
	return linkedResource{ir: raw, doc: doc, name: wf.Name, kind: kind}, nil
}

// writeLinkedIR replaces a linked workflow's body with Git's, keeping the two
// fields that are Dagweave's own: the folder it's filed in and its workflowId.
func (s *Server) writeLinkedIR(workflowID, owner string, fromGit []byte) error {
	stored, err := s.Store.Get(workflowID, owner)
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(fromGit, &doc); err != nil {
		return err
	}
	var old map[string]json.RawMessage
	_ = json.Unmarshal(stored, &old)
	for _, k := range []string{"folder", "workflowId"} {
		if v, ok := old[k]; ok {
			doc[k] = v
		} else {
			delete(doc, k)
		}
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return s.Store.Update(workflowID, owner, out, nameOf(out), folderOf(out))
}

// readLink re-reads a link's file at sha and stores what it found. A missing or
// unreadable file keeps the last good copy; only a transient failure errors.
func (s *Server) readLink(ctx context.Context, src gitLinkSource, token string, l store.GitLink, sha string) (store.GitLink, error) {
	owner, name, err := splitOwnerRepo(l.Repo)
	if err != nil {
		return l, err
	}
	content, err := src.FetchRepoFile(ctx, token, owner, name, l.Path, sha)
	switch {
	case errors.Is(err, ghapp.ErrNotFound):
		l.State, l.Error = store.GitLinkMissing, ""
		return l, s.gitLinks().PutGitLink(l)
	case err != nil:
		return l, err
	}
	hash := contentHash(content)
	if hash == l.ContentHash && l.State == store.GitLinkOK {
		// Same bytes at a newer commit.
		l.CommitSHA = sha
		return l, s.gitLinks().PutGitLink(l)
	}
	res, perr := parseLinkedFile(content)
	if perr != nil {
		l.State, l.Error = store.GitLinkUnreadable, perr.Error()
		return l, s.gitLinks().PutGitLink(l)
	}
	if err := s.writeLinkedIR(l.WorkflowID, l.OwnerID, res.ir); err != nil {
		return l, err
	}
	l.CommitSHA, l.ContentHash, l.Name, l.Kind = sha, hash, res.name, res.kind
	l.State, l.Error = store.GitLinkOK, ""
	return l, s.gitLinks().PutGitLink(l)
}

// refreshLink reads a link at its branch tip now. A branch that is gone leaves
// the link missing with the reason.
func (s *Server) refreshLink(ctx context.Context, src gitLinkSource, l store.GitLink) (store.GitLink, error) {
	owner, name, err := splitOwnerRepo(l.Repo)
	if err != nil {
		return l, err
	}
	token, ok, err := src.RepoInstallationToken(ctx, owner, name)
	if err != nil {
		return l, err
	}
	if !ok {
		return l, errors.New("the GitHub App isn't installed on that repository")
	}
	head, ok, err := src.HeadCommit(ctx, owner, name, l.Ref)
	if errors.Is(err, ghapp.ErrNotFound) {
		l.State, l.Error = store.GitLinkMissing, fmt.Sprintf("The branch %s is gone.", l.Ref)
		return l, s.gitLinks().PutGitLink(l)
	}
	if err != nil {
		return l, err
	}
	if !ok {
		return l, errors.New("the GitHub App isn't installed on that repository")
	}
	return s.readLink(ctx, src, token, l, head.SHA)
}

// repoReader is the check every browser-side link call makes before it reads a
// repo: the App is set up, the repo is this team's, and the caller may read it.
// A refusal carries its status as an *httpError; anything else is a fault (500).
func (s *Server) repoReader(r *http.Request, repo string) (gitLinkSource, error) {
	if _, _, err := splitOwnerRepo(repo); err != nil {
		return nil, &httpError{http.StatusBadRequest, err}
	}
	src := s.gitLinkSource()
	if src == nil {
		return nil, &httpError{http.StatusBadRequest, errors.New("the GitHub App isn't set up on this server")}
	}
	if s.gitLinks() == nil {
		return nil, errors.New("this server's store can't hold Git links")
	}
	mine, err := s.callerOwnsRepo(r, repo)
	if err != nil {
		return nil, err
	}
	if !mine {
		s.auditRepoRefusal(r, authz.ActionRepoRead, repo)
		return nil, &httpError{http.StatusForbidden, errors.New("the GitHub App can't see that repository. Add it to the app's installation on GitHub")}
	}
	if err := s.authorize(r, authz.ActionRepoRead, authz.Object{Type: "repo", ID: repo}); err != nil {
		return nil, err
	}
	return src, nil
}

type gitLinkRequest struct {
	Repo string `json:"repo"`
	Ref  string `json:"ref"`
	Path string `json:"path"`
}

func (req *gitLinkRequest) clean() error {
	req.Repo = strings.TrimSpace(req.Repo)
	req.Ref = strings.TrimSpace(req.Ref)
	req.Path = strings.Trim(strings.TrimSpace(req.Path), "/")
	if req.Ref == "" {
		return errors.New("Pick a branch.")
	}
	return nil
}

// linkFolder serves POST /api/git/link: every Argo resource under a path (or the
// one file the path names) becomes a linked workflow. It answers in the bulk
// import's shape. Linking again re-reads what is already linked and repoints a
// missing link to a moved file of the same name and kind.
func (s *Server) linkFolder(w http.ResponseWriter, r *http.Request) {
	var req gitLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := req.clean(); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowCreate, authz.Object{Type: "workflow"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	src, err := s.repoReader(r, req.Repo)
	if err != nil {
		writeLinkErr(w, err)
		return
	}
	ghOwner, ghName, _ := splitOwnerRepo(req.Repo)
	token, ok, err := src.RepoInstallationToken(r.Context(), ghOwner, ghName)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("the GitHub App isn't installed on that repository"))
		return
	}
	head, _, err := src.HeadCommit(r.Context(), ghOwner, ghName, req.Ref)
	if errors.Is(err, ghapp.ErrNotFound) {
		writeError(w, http.StatusNotFound, fmt.Errorf("There's no branch %s in %s.", req.Ref, req.Repo))
		return
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	paths, err := src.ListRepoYAML(r.Context(), token, ghOwner, ghName, head.SHA, req.Path)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	single := len(paths) == 1 && paths[0] == req.Path

	owner := s.ownerID(r)
	existing, err := s.gitLinks().GitLinksFor(owner, req.Repo, req.Ref)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	byPath := map[string]store.GitLink{}
	for _, l := range existing {
		byPath[l.Path] = l
	}

	results := make([]importItemResult, 0, len(paths))
	linked := 0
	for _, p := range paths {
		content, err := src.FetchRepoFile(r.Context(), token, ghOwner, ghName, p, head.SHA)
		if err != nil {
			results = append(results, importItemResult{Name: p, Status: importFailed, Error: err.Error()})
			continue
		}
		res, perr := parseLinkedFile(content)
		if perr != nil {
			status := importFailed
			if errors.Is(perr, errNotArgo) && !single {
				status = importSkipped
			}
			results = append(results, importItemResult{Name: p, Status: status, Error: perr.Error()})
			continue
		}
		item, stop, err := s.linkOne(r, owner, req, p, head.SHA, content, res, byPath, existing)
		if err != nil {
			// A store fault is not this file's problem, and would be every file's after it.
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		results = append(results, item)
		if item.Status == importImported {
			linked++
		}
		if stop {
			break
		}
	}
	writeJSON(w, http.StatusOK, importBulkResponse{Imported: linked, Results: results})
}

// linkOne links one parsed file: onto the workflow already linked to it, onto a
// missing link it was moved from, or onto a new workflow. stop is an account-wide
// refusal (the workflow cap) that every file after it would meet too. A workflow
// count that could not be read fails this file alone. err is any other store or
// limit-check fault, which the caller answers as one.
func (s *Server) linkOne(r *http.Request, owner string, req gitLinkRequest, p, sha string, content []byte, res linkedResource, byPath map[string]store.GitLink, existing []store.GitLink) (importItemResult, bool, error) {
	l, ok := byPath[p]
	if !ok {
		for i, m := range existing {
			if m.State == store.GitLinkMissing && m.Name == res.name && m.Kind == res.kind {
				l, ok = m, true
				existing[i].State = "" // claimed; a second file of the same name gets a workflow of its own
				break
			}
		}
	}
	id := l.WorkflowID
	if ok {
		if err := s.writeLinkedIR(id, owner, res.ir); err != nil {
			return importItemResult{}, false, err
		}
	} else {
		newID, err := s.createOwnedWorkflow(r, owner, res.ir, res.name)
		if err != nil {
			if errors.Is(err, errStoreUnavailable) {
				return importItemResult{Name: res.name, Status: importFailed, Error: err.Error()}, false, nil
			}
			var blocked *createBlockedError
			if !errors.As(err, &blocked) {
				return importItemResult{}, false, err
			}
			if blocked.perItem {
				return importItemResult{Name: res.name, Status: importFailed, Error: blocked.err.Error(), Code: blocked.code}, false, nil
			}
			return importItemResult{Name: res.name, Status: importBlocked, Error: blocked.err.Error(), Code: blocked.code}, true, nil
		}
		id = newID
	}
	err := s.gitLinks().PutGitLink(store.GitLink{
		WorkflowID: id, OwnerID: owner, Repo: req.Repo, Ref: req.Ref, Path: p,
		CommitSHA: sha, ContentHash: contentHash(content), Name: res.name, Kind: res.kind,
		State: store.GitLinkOK,
	})
	if errors.Is(err, store.ErrAlreadyLinked) {
		return importItemResult{Name: res.name, Status: importFailed, Error: err.Error()}, false, nil
	}
	if err != nil {
		return importItemResult{}, false, err
	}
	rep := fidelity.Assess(res.doc)
	return importItemResult{Name: res.name, Status: importImported, ID: id, Fidelity: &rep}, false, nil
}

// ownedForLink is the workflow a per-workflow link call acts on, checked for action.
func (s *Server) ownedForLink(r *http.Request, action authz.Action) error {
	_, obj, err := store.OwnedWorkflow(s.Store, r.PathValue("id"), s.ownerID(r))
	if err != nil {
		s.refuseUnread(r, action, "workflow", r.PathValue("id"), err)
		return err
	}
	return s.authorize(r, action, obj)
}

// getWorkflowGitLink serves GET /api/workflows/{id}/git.
func (s *Server) getWorkflowGitLink(w http.ResponseWriter, r *http.Request) {
	if err := s.ownedForLink(r, authz.ActionWorkflowRead); err != nil {
		writeLinkErr(w, err)
		return
	}
	l, ok, err := s.linkOf(r.PathValue("id"), s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("This workflow isn't linked to Git."))
		return
	}
	writeJSON(w, http.StatusOK, l)
}

// syncWorkflowGitLink serves POST /api/workflows/{id}/git/sync: re-read the file
// at its branch tip now. The canvas calls it on open.
func (s *Server) syncWorkflowGitLink(w http.ResponseWriter, r *http.Request) {
	if err := s.ownedForLink(r, authz.ActionWorkflowRead); err != nil {
		s.refuseUnread(r, "git:sync", "workflow", r.PathValue("id"), err)
		writeLinkErr(w, err)
		return
	}
	l, ok, err := s.linkOf(r.PathValue("id"), s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("This workflow isn't linked to Git."))
		return
	}
	src, err := s.repoReader(r, l.Repo)
	if err != nil {
		writeLinkErr(w, err)
		return
	}
	l, err = s.refreshLink(r.Context(), src, l)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

// Each read of a linked file's contents is recorded.
var gitFileRead = auditRead{"workflow.git.file.read", "workflow", "id"}

type gitLinkedFile struct {
	Repo    string `json:"repo"`
	Ref     string `json:"ref"`
	Path    string `json:"path"`
	SHA     string `json:"sha"`
	Content string `json:"content"`
}

// getWorkflowGitFile serves GET /api/workflows/{id}/git/file: the linked file at
// the commit Dagweave last read, for comparing with what a push would write.
func (s *Server) getWorkflowGitFile(w http.ResponseWriter, r *http.Request) {
	if err := s.ownedForLink(r, authz.ActionWorkflowRead); err != nil {
		writeLinkErr(w, err)
		return
	}
	owner := s.ownerID(r)
	l, ok, err := s.linkOf(r.PathValue("id"), owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("This workflow isn't linked to Git."))
		return
	}
	src, err := s.repoReader(r, l.Repo)
	if err != nil {
		writeLinkErr(w, err)
		return
	}
	ghOwner, ghName, _ := splitOwnerRepo(l.Repo)
	token, ok, err := src.RepoInstallationToken(r.Context(), ghOwner, ghName)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("the GitHub App isn't installed on that repository"))
		return
	}
	content, err := src.FetchRepoFile(r.Context(), token, ghOwner, ghName, l.Path, l.CommitSHA)
	if errors.Is(err, ghapp.ErrNotFound) {
		writeError(w, http.StatusNotFound, fmt.Errorf("Git has no file %s at %s.", l.Path, l.CommitSHA))
		return
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.recordRead(r, owner, gitFileRead)
	writeJSON(w, http.StatusOK, gitLinkedFile{Repo: l.Repo, Ref: l.Ref, Path: l.Path, SHA: l.CommitSHA, Content: string(content)})
}

// linkWorkflow serves PUT /api/workflows/{id}/git: link a workflow that already
// exists to one file. Its body becomes the file's.
func (s *Server) linkWorkflow(w http.ResponseWriter, r *http.Request) {
	var req gitLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := req.clean(); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if req.Path == "" {
		writeError(w, http.StatusBadRequest, errors.New("Give the path of one file."))
		return
	}
	if err := s.ownedForLink(r, authz.ActionWorkflowWrite); err != nil {
		writeLinkErr(w, err)
		return
	}
	src, err := s.repoReader(r, req.Repo)
	if err != nil {
		writeLinkErr(w, err)
		return
	}
	id, owner := r.PathValue("id"), s.ownerID(r)
	prior, wasLinked, err := s.linkOf(id, owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// A new link starts with no content hash, so the read below always writes the body.
	l := store.GitLink{WorkflowID: id, OwnerID: owner, Repo: req.Repo, Ref: req.Ref, Path: req.Path}
	l, err = s.refreshLink(r.Context(), src, l)
	if errors.Is(err, store.ErrAlreadyLinked) {
		writeError(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if l.State != store.GitLinkOK {
		// Nothing was taken from Git, so the workflow is left as it was, link and all.
		restore := s.gitLinks().DeleteGitLink(id, owner)
		if wasLinked {
			restore = s.gitLinks().PutGitLink(prior)
		}
		if restore != nil {
			writeError(w, http.StatusInternalServerError, restore)
			return
		}
		msg := l.Error
		if l.State == store.GitLinkMissing && msg == "" {
			msg = fmt.Sprintf("There's no file %s on %s.", req.Path, req.Ref)
		}
		writeError(w, http.StatusBadRequest, errors.New(msg))
		return
	}
	writeJSON(w, http.StatusOK, l)
}

// unlinkWorkflow serves DELETE /api/workflows/{id}/git. The workflow stays, as an
// ordinary one Dagweave owns.
func (s *Server) unlinkWorkflow(w http.ResponseWriter, r *http.Request) {
	if err := s.ownedForLink(r, authz.ActionWorkflowWrite); err != nil {
		writeLinkErr(w, err)
		return
	}
	if gl := s.gitLinks(); gl != nil {
		if err := gl.DeleteGitLink(r.PathValue("id"), s.ownerID(r)); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// markGitLinked tells each list row where its file lives, when it has one. A
// failed read leaves the rows unmarked and does not fail the list.
func (s *Server) markGitLinked(owner string, list []store.Summary) {
	gl := s.gitLinks()
	if gl == nil || len(list) == 0 {
		return
	}
	links, err := gl.GitLinksForOwner(owner)
	if err != nil {
		log.Printf("list workflows: git links: %v", err)
		return
	}
	byID := make(map[string]store.GitLink, len(links))
	for _, l := range links {
		byID[l.WorkflowID] = l
	}
	for i := range list {
		if l, ok := byID[list[i].ID]; ok {
			list[i].Git = &store.SummaryGit{Repo: l.Repo, Path: l.Path, Ref: l.Ref}
		}
	}
}

// onlyFolderChanged reports whether an update to a linked workflow touches
// nothing but the folder, which is Dagweave's filing and not part of the file.
func onlyFolderChanged(current, next []byte) bool {
	var a, b map[string]any
	if json.Unmarshal(current, &a) != nil || json.Unmarshal(next, &b) != nil {
		return false
	}
	for _, k := range []string{"folder", "workflowId"} {
		delete(a, k)
		delete(b, k)
	}
	return reflect.DeepEqual(a, b)
}

// syncLinksOnPush re-reads a team's links on the branch a push landed on. Called
// after the delivery is acked. A file the push provably did not touch only moves
// its commit forward.
func (s *Server) syncLinksOnPush(installationID int64, repo, branch, after string, files githubPushFiles) {
	gl, src := s.gitLinks(), s.gitLinkSource()
	if gl == nil || src == nil || after == "" {
		return
	}
	owner, ok := s.githubDeliveryOwner(installationID)
	if !ok {
		return
	}
	links, err := gl.GitLinksFor(owner, repo, branch)
	if err != nil {
		log.Printf("github webhook: git links on %s@%s: %v", repo, branch, err)
		return
	}
	if len(links) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitLinkSyncTimeout)
	defer cancel()
	ghOwner, ghName, err := splitOwnerRepo(repo)
	if err != nil {
		return
	}
	token, ok, err := src.RepoInstallationToken(ctx, ghOwner, ghName)
	if err != nil || !ok {
		log.Printf("github webhook: token for %s to re-read git links: ok=%v err=%v", repo, ok, err)
		return
	}
	for _, l := range links {
		if files.Complete && !slices.Contains(files.Paths, l.Path) && l.State == store.GitLinkOK {
			l.CommitSHA = after
			if err := gl.PutGitLink(l); err != nil {
				log.Printf("github webhook: move git link %s to %s: %v", l.WorkflowID, after, err)
			}
			continue
		}
		if _, err := s.readLink(ctx, src, token, l, after); err != nil {
			log.Printf("github webhook: re-read %s:%s for workflow %s: %v", repo, l.Path, l.WorkflowID, err)
		}
	}
}

// gitLinkedTemplateNames is the set of WorkflowTemplate names the owner keeps in
// Git. Argo CD applies those, so Dagweave never installs or GCs one of them.
func (s *Server) gitLinkedTemplateNames(owner string) (map[string]bool, error) {
	gl := s.gitLinks()
	if gl == nil {
		return nil, nil
	}
	links, err := gl.GitLinksForOwner(owner)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, l := range links {
		if l.Kind == "WorkflowTemplate" || l.Kind == kindClusterWorkflowTemplate {
			names[l.Name] = true
		}
	}
	return names, nil
}

// publishLinked is Push to Git for a linked workflow: always its own file, on its
// own branch, and only when the file is still the one the canvas opened.
func (s *Server) publishLinked(w http.ResponseWriter, r *http.Request, req publishRequest, l store.GitLink, stored []byte) {
	src, err := s.repoReader(r, l.Repo)
	if err != nil {
		writeLinkErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionRepoWrite, authz.Object{Type: "repo", ID: l.Repo}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	ghOwner, ghName, _ := splitOwnerRepo(l.Repo)
	token, ok, err := src.RepoInstallationToken(r.Context(), ghOwner, ghName)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("the GitHub App isn't installed on that repository"))
		return
	}
	now := ""
	content, err := src.FetchRepoFile(r.Context(), token, ghOwner, ghName, l.Path, l.Ref)
	switch {
	case err == nil:
		now = contentHash(content)
	case !errors.Is(err, ghapp.ErrNotFound):
		writeError(w, http.StatusBadGateway, err)
		return
	}
	opened := req.ContentHash
	if opened == "" {
		opened = l.ContentHash
	}
	mode := git.Mode(req.Mode)
	if mode != git.ModeCommit {
		mode = git.ModePR
	}
	// A deleted file can be written back; a changed one can't.
	writeBack := now == "" && l.State == store.GitLinkMissing
	// While the file still won't parse, the last copy Dagweave read may replace it.
	replace := l.State == store.GitLinkUnreadable && now != "" && opened == l.ContentHash && !parses(content)
	// A pull request's diff shows what it overwrites, so it may go over a changed file.
	overwrite := req.Overwrite && mode == git.ModePR
	if !writeBack && !replace && !overwrite && now != opened {
		if _, err := s.refreshLink(r.Context(), src, l); err != nil {
			log.Printf("publish: re-read git link %s: %v", l.WorkflowID, err)
		}
		writeJSON(w, http.StatusConflict, map[string]string{"error": errGitChanged.Error(), "code": gitChangedCode})
		return
	}
	doc := stored
	if len(req.IR) > 0 {
		if err := ir.Validate(req.IR); err != nil {
			writeError(w, http.StatusBadRequest, schemaRefusal(err, req.IR))
			return
		}
		doc = req.IR
	}
	yamlOut, err := compiler.Compile(doc)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	res, err := s.Publisher.Publish(r.Context(), git.Request{
		Repo: l.Repo, Path: l.Path, Branch: l.Ref, Mode: mode, Token: token,
	}, yamlOut)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.recordAudit(r, s.ownerID(r), auditActionWorkflowPublish, store.AuditOutcomeSuccess, "workflow", l.WorkflowID,
		map[string]string{"repo": l.Repo, "path": l.Path})
	// A commit is on the branch now, so the copy follows it without waiting for the webhook.
	if mode == git.ModeCommit {
		if _, err := s.refreshLink(r.Context(), src, l); err != nil {
			log.Printf("publish: re-read git link %s after commit: %v", l.WorkflowID, err)
		}
	} else {
		l.PullRequest, l.PullRequestHash = res.URL, l.ContentHash
		if err := s.gitLinks().PutGitLink(l); err != nil {
			log.Printf("publish: record pull request on git link %s: %v", l.WorkflowID, err)
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func parses(content []byte) bool {
	_, err := parseLinkedFile(content)
	return err == nil
}
