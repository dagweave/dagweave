package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
	openfga "github.com/openfga/go-sdk"
	"github.com/openfga/go-sdk/client"
	// api/auth.go already has a credentials of its own, and it is the login one.
	fgacreds "github.com/openfga/go-sdk/credentials"
	"github.com/openfga/language/pkg/go/transformer"
)

// Denial reasons surfaced by authorize(). They are only ever produced when the
// corresponding seam is enabled; with both flags off, authorize returns nil and
// neither can surface.
// permissionDeniedText is the one sentence every refusal says, so an id nobody owns
// reads like any other denial. The web says the same sentence for a bare 403.
const permissionDeniedText = "You don't have permission to do that. Ask an admin of this team."

var (
	errAuthzDenied = errors.New(permissionDeniedText)
	// errImpersonationReadOnly is the denial while a superadmin impersonation session
	// is active: the support tool is read-mostly, so every mutation is refused (403).
	errImpersonationReadOnly = errors.New("you can't do this while impersonating someone")
	// errUnverifiedObject is the refusal for an id nothing proved belongs to the
	// caller. It reads like any other denial from outside; the log line below is
	// where the real reason goes.
	errUnverifiedObject = errors.New(permissionDeniedText)
)

// repoObjectType is the one type whose id the checker actually resolves:
// ownerResolver.OwnerTeam sends it to the claimed installations and gets back the
// team that owns the repo, so a repo id is checked for real and needs no store
// mint. Every other type's id is answered with the caller's own team, which is why
// the rest have to arrive verified.
const repoObjectType = "repo"

// unverifiedID reports an id that reached authorize without an owner-scoped read
// behind it. A collection-scoped check carries no id and has nothing to prove.
func unverifiedID(obj authz.Object) bool {
	return obj.ID != "" && obj.Type != repoObjectType && !obj.Verified()
}

// authorize is the one authorization check. It returns nil when allowed, or an
// *httpError carrying the status:
//
//	403 Forbidden: authz denied (the subject's role lacks the action)
//	503: the checker could not answer
//
// With RBAC_ENABLED off (s.Authz nil) the Can() check is skipped entirely.
// obj carries the target's type and id.
func (s *Server) authorize(r *http.Request, act authz.Action, obj authz.Object) error {
	owner := s.ownerID(r)

	// Read-mostly impersonation gate. Checked first, ahead of the flag-gated
	// seams, so it holds even with RBAC off: while a superadmin is impersonating a
	// target, only read-only actions pass through this choke point. Every :run,
	// :publish, :write, :create and :delete, and member:manage and billing:manage,
	// is denied 403. The auth/MFA/team routes that bypass authorize() are blocked
	// separately by requireNotImpersonating.
	if _, ok := impersonationFromContext(r.Context()); ok &&
		!isReadOnlyAction(act) && !impersonationMayReproduce(act) {
		s.auditRefusal(r, act, obj, store.AuditOutcomeDenied, "impersonation_read_only", nil)
		return &httpError{status: http.StatusForbidden, err: errImpersonationReadOnly}
	}

	// An id nobody read. Behind the impersonation gate, which answers the same
	// refusal with a better reason, and ahead of both flag-gated seams: with RBAC off
	// the Can() call is skipped entirely, so a check living inside that branch would
	// be absent on the default deployment, which is where the hole is widest. The
	// store package mints the object as part of the owner-scoped read, so an id
	// arriving here unverified is one no read returned and the route is guarded in
	// appearance only.
	//
	// It denies instead of panicking because nothing in this repo panics on a request
	// path (every panic here is at init), and a handler that panics on a crafted id
	// hands a stranger the process. A route that stops working unnoticed is caught by
	// the log line below and by TestNoRawObjectIDReachesAuthorize, which fails the
	// build on a raw id reaching authorize.
	if unverifiedID(obj) {
		log.Printf("authz: REFUSED %s on %s id %q: the id reached authorize with no owner-scoped read behind it, so nothing proved it belongs to %q. Mint it with the store.Owned* read for its type.",
			act, obj.Type, obj.ID, owner)
		s.auditRefusal(r, act, obj, store.AuditOutcomeDenied, "unverified_object_id", nil)
		return &httpError{status: http.StatusForbidden, err: errUnverifiedObject}
	}

	// Authorization gate (RBAC). Skipped when the flag is off (Authz nil).
	if s.Authz != nil {
		sub := authz.Subject{}
		if u, ok := userFromContext(r.Context()); ok {
			sub.UserID = u.ID
		}
		ok, err := s.Authz.Can(r.Context(), sub, act, obj)
		if err != nil {
			// The driver's words go to the log, not into a trail the team's admins read.
			s.auditRefusal(r, act, obj, store.AuditOutcomeFailure, "authz_check_error", nil)
			return &httpError{status: http.StatusServiceUnavailable, err: storeUnavailable("authorize "+string(act), err)}
		}
		if !ok {
			s.auditRefusal(r, act, obj, store.AuditOutcomeDenied, "rbac_denied", nil)
			return &httpError{status: http.StatusForbidden, err: errAuthzDenied}
		}
	}

	return nil
}

// auditRefusal records a refusal at the choke point, so a blocked attempt lands in the trail exactly like a completed one.
func (s *Server) auditRefusal(r *http.Request, act authz.Action, obj authz.Object, outcome, reason string, extra map[string]any) {
	details := map[string]any{"authzAction": string(act), "reason": reason}
	for k, v := range extra {
		details[k] = v
	}
	// Kept on the row, so it still says which workflow once that one is deleted.
	// The read is owner-scoped, so an id outside the team gets no name.
	if obj.Type == "workflow" && obj.ID != "" && s.Store != nil {
		if ir, err := s.Store.Get(obj.ID, s.ownerID(r)); err == nil && nameOf(ir) != "" {
			details["name"] = nameOf(ir)
		}
	}
	s.recordAudit(r, s.ownerID(r), auditActionForRefusal(act), outcome, obj.Type, obj.Label(), details)
}

const maxRefusedID = 256

// refuseUnread records a write or run aimed at an id the caller's team does not have.
// The row goes in the caller's own log and says the same whether the id is another
// team's or nobody's. The caller still answers its usual 404.
func (s *Server) refuseUnread(r *http.Request, act authz.Action, objType, id string, err error) {
	if !errors.Is(err, store.ErrNotFound) || isReadOnlyAction(act) {
		return
	}
	// An id from a request body can run to the body's limit.
	id = strings.ToValidUTF8(id[:min(len(id), maxRefusedID)], "")
	s.recordAudit(r, s.ownerID(r), auditActionForRefusal(act), store.AuditOutcomeDenied, objType, id,
		map[string]any{"authzAction": string(act), "reason": "not_found"})
}

// auditActionForRefusal names a refusal after the capability it wanted: "workflow:write" becomes "workflow.write".
func auditActionForRefusal(act authz.Action) string {
	return strings.Replace(string(act), ":", ".", 1)
}

// The team-management gate sits at its handler and not at this choke point.
// Members is requireTeamManager, and it reads its action, member:manage,
// straight off the role table. It asks the table directly because authorize
// skips the Can call with RBAC off, and the gate must still apply when the flag
// is unset. Folder CRUD has no handlers to gate yet.

// isReadOnlyAction reports whether an Action is a pure read (verb "read"). Every
// other verb (create/write/run/delete) and the member/billing management actions
// are mutations. Used by the impersonation read-mostly gate.
//
// run:artifacts and run:logs are named here because they are not spelled with the
// read verb and still write nothing. A support session can read a node's logs
// though the gate only knew run:read, and this keeps that true. The artifact mint
// is refused all the same, by the requireNotImpersonating on its route: what it
// hands back is a bearer URL that outlives the session that asked for it.
// impersonationMayReproduce is the one thing a support session may do beyond
// reading: run the workflow the user says is broken, and send it somewhere.
//
// Read-only support is not much support. The most useful thing a support engineer
// does is press Run on the thing that failed. Everything else a mutation could do
// stays refused: no writing, no creating, no deleting, no publishing, no minting
// a credential, nothing touching membership or billing.
//
// A run started this way starts real work on the user's cluster and is not a
// test run, so it is not free. It is audited as the admin acting as the target,
// so support can reproduce and the trail says exactly who did it.
func impersonationMayReproduce(a authz.Action) bool {
	return a == authz.ActionWorkflowRun || a == authz.ActionNamespaceDispatch
}

func isReadOnlyAction(a authz.Action) bool {
	if a == authz.ActionRunArtifacts || a == authz.ActionRunLogs {
		return true
	}
	_, verb, ok := strings.Cut(string(a), ":")
	return ok && verb == "read"
}

// writeAuthzErr writes the response for an authorize() failure, honouring the
// status the *httpError carries (falling back to 500 for any other error).
//
// It uses errors.As and not a type assertion: an assertion reads only the
// outermost error, so the first caller to add context with %w would turn every
// 403 and 404 in here into a 500.
func writeAuthzErr(w http.ResponseWriter, err error) {
	var he *httpError
	if errors.As(err, &he) {
		writeError(w, he.status, he.err)
		return
	}
	writeError(w, http.StatusInternalServerError, err)
}

// httpError pairs a denial reason with the HTTP status authorize() chose for it,
// so the caller can surface the right code without re-deriving it.
type httpError struct {
	status int
	err    error
}

func (e *httpError) Error() string { return e.err.Error() }
func (e *httpError) Unwrap() error { return e.err }

// --- adapters wiring the embedded checker to the auth store ---

// membershipAdapter satisfies authz.Memberships from an auth.TeamStore, mapping
// a missing membership to the RoleNone the checker expects.
type membershipAdapter struct{ teams auth.TeamStore }

// groupAdapter satisfies authz.GroupMemberships from an auth.GroupStore.
type groupAdapter struct{ groups auth.GroupStore }

func (a groupAdapter) GroupsFor(ctx context.Context, teamID, userID string) ([]string, error) {
	return a.groups.GroupIDsForUser(ctx, teamID, userID)
}

// groupMemberships returns the group seam for an auth store, or nil when the store has none.
func groupMemberships(authStore auth.Store) authz.GroupMemberships {
	gs, ok := authStore.(auth.GroupStore)
	if !ok {
		return nil
	}
	return groupAdapter{groups: gs}
}

func (a membershipAdapter) Role(ctx context.Context, teamID, userID string) (authz.Role, error) {
	if tokenID, ok := auth.TokenIDFromPrincipal(userID); ok {
		return a.tokenRole(ctx, teamID, tokenID)
	}
	m, err := a.teams.GetMembership(ctx, teamID, userID)
	if err != nil {
		// errors.Is, so the first caller to wrap the read does not turn no role into a check that failed.
		if errors.Is(err, auth.ErrMemberNotFound) {
			return authz.RoleNone, nil
		}
		return authz.RoleNone, err
	}
	return m.Role, nil
}

// tokenRole is a team-owned token's role, which is Admin in its own team and
// nothing anywhere else. Admin is the lowest role that may mint one, so a token
// never outranks the people who can make it, and its scopes narrow it from there.
// Liveness is authentication's job: a queued run released after a short-lived
// token has expired still belongs to the team that started it.
func (a membershipAdapter) tokenRole(ctx context.Context, teamID, tokenID string) (authz.Role, error) {
	ts, ok := a.teams.(auth.APITokenStore)
	if !ok {
		return authz.RoleNone, nil
	}
	tok, err := ts.APITokenByID(ctx, tokenID)
	if errors.Is(err, auth.ErrAPITokenNotFound) {
		return authz.RoleNone, nil
	}
	if err != nil {
		return authz.RoleNone, err
	}
	if !tok.TeamOwned() || tok.TeamID != teamID {
		return authz.RoleNone, nil
	}
	return authz.RoleAdmin, nil
}

// ownerResolver satisfies authz.Ownership. For the embedded coarse checker every
// object a request can touch is owned by the request's active team (the store
// already scopes the request to owner_id = that team), so ownership derives from
// the request context the same way ownerID does, with no per-object DB read. The
// fine-grained FGAChecker does real per-object resolution. teamsEnabled
// mirrors Server.TeamsEnabled so resolution matches the store's scoping exactly.
//
// A repo is the exception, and repos is why this type has a field. A GitHub repo
// is not a row in our store, so nothing scopes it to the caller and the
// request-context answer amounts to "yours, whatever it is", which would let any
// editor pass repo:write for any repo the App could see, including another
// team's. Repos resolve through the claimed installations instead.
type ownerResolver struct {
	teamsEnabled bool
	// Nil resolves repos the old way, which is only safe where there is one team.
	repos repoOwnership
}

// repoOwnership resolves a repo full name to the team that claimed its installation, or "" for nobody's.
type repoOwnership interface {
	RepoOwnerTeam(ctx context.Context, fullName string) (string, error)
}

// OwnerTeam answers which team owns obj. For a repo that is a real lookup. For
// every other type obj.ID is not read at all and the answer is the caller's own
// team, so the id a handler passes cannot make this say the object is somebody
// else's.
//
// Both EmbeddedChecker.Can and FGAChecker.Can open by calling this, so passing a
// parent id in authz.Object is not an ownership check under either backend: it
// decides a role in the caller's own team, and RBAC is off by default anyway. The
// owner-scoped store read beside the authorize call is the whole cross-team
// boundary.
func (o ownerResolver) OwnerTeam(ctx context.Context, obj authz.Object) (string, error) {
	if obj.Type == "repo" && o.repos != nil {
		return o.repos.RepoOwnerTeam(ctx, obj.ID)
	}
	return resolveOwner(ctx, o.teamsEnabled), nil
}

// BuildEmbeddedChecker assembles the default EmbeddedChecker from the auth store:
// its relation_tuples (explicit grants), team_members (coarse roles), and the
// request-scoped owner resolver. It is what main wires into Server.Authz when
// RBAC_ENABLED is set. A store that implements neither seam yields a checker that
// denies nothing it cannot resolve; in practice both Memory and Postgres
// auth stores implement both.
//
// installs is the GitHub installation-to-team binding, and passing it makes a
// repo:write decision about the repo and not about the caller. Nil leaves repos
// resolving to the caller's own team, which is only true where there is one team.
func BuildEmbeddedChecker(authStore auth.Store, teamsEnabled bool, installs store.GitHubInstallationStore) authz.Checker {
	tuples, _ := authStore.(authz.TupleStore)
	var members authz.Memberships
	if ts, ok := authStore.(auth.TeamStore); ok {
		members = membershipAdapter{teams: ts}
	}
	return authz.NewEmbedded(tuples, members, newOwnerResolver(teamsEnabled, installs), groupMemberships(authStore))
}

// newOwnerResolver builds the shared ownership seam, teaching it about repos when there is a binding to read.
func newOwnerResolver(teamsEnabled bool, installs store.GitHubInstallationStore) ownerResolver {
	o := ownerResolver{teamsEnabled: teamsEnabled}
	if installs != nil {
		o.repos = repoOwnerResolver{installations: installs}
	}
	return o
}

// --- OpenFGA-backed checker (bd ci6.5) ---

// sdkClient adapts the openfga-go-sdk client to authz.FGAClient, the narrow slice
// the FGAChecker depends on. It lives here (not in the authz package) so authz
// stays free of the SDK import; only this file, which builds the client, touches it.
type sdkClient struct{ c *client.OpenFgaClient }

func (s sdkClient) Check(ctx context.Context, user, relation, object string, contextual []authz.ContextualTuple) (bool, error) {
	var ct []client.ClientContextualTupleKey
	for _, t := range contextual {
		ct = append(ct, client.ClientContextualTupleKey{User: t.User, Relation: t.Relation, Object: t.Object})
	}
	resp, err := s.c.Check(ctx).Body(client.ClientCheckRequest{
		User:             user,
		Relation:         relation,
		Object:           object,
		ContextualTuples: ct,
	}).Execute()
	if err != nil {
		return false, err
	}
	return resp.GetAllowed(), nil
}

// errFGAModelTooOld is a role grant against a model pinned before role grants existed.
// Every grant already stored keeps working under that model, so it is refused on its own.
var errFGAModelTooOld = errors.New("this server pins an OpenFGA model that is too old for role grants. Whoever runs Dagweave can clear OPENFGA_MODEL_ID and restart it to write the new model")

func (s sdkClient) Write(ctx context.Context, user, relation, object string) error {
	// Granting twice is no error, as with the embedded backend's ON CONFLICT DO NOTHING.
	_, err := s.c.WriteTuples(ctx).Body([]client.ClientTupleKey{
		{User: user, Relation: relation, Object: object},
	}).Options(client.ClientWriteOptions{Conflict: client.ClientWriteConflictOptions{
		OnDuplicateWrites: client.CLIENT_WRITE_REQUEST_ON_DUPLICATE_WRITES_IGNORE,
	}}).Execute()
	// With a duplicate ignored, all that OpenFGA can refuse in a role grant is its shape.
	var invalid openfga.FgaApiValidationError
	if strings.HasPrefix(user, "team:") && errors.As(err, &invalid) {
		return fmt.Errorf("%w: %w", errFGAModelTooOld, err)
	}
	return err
}

func (s sdkClient) Delete(ctx context.Context, user, relation, object string) error {
	_, err := s.c.DeleteTuples(ctx).Body([]client.ClientTupleKeyWithoutCondition{
		{User: user, Relation: relation, Object: object},
	}).Options(client.ClientWriteOptions{Conflict: client.ClientWriteConflictOptions{
		OnMissingDeletes: client.CLIENT_WRITE_REQUEST_ON_MISSING_DELETES_IGNORE,
	}}).Execute()
	return err
}

// Read returns the persisted tuples on object as authz.Grantees. Only the subject
// shapes Grant writes are returned; any other is skipped defensively. It reads
// every page, and a failed page fails the whole read.
func (s sdkClient) Read(ctx context.Context, object string) ([]authz.Grantee, error) {
	obj := object
	out := []authz.Grantee{}
	token := ""
	for {
		resp, err := s.c.Read(ctx).Body(client.ClientReadRequest{Object: &obj}).
			Options(client.ClientReadOptions{ContinuationToken: &token}).Execute()
		if err != nil {
			return nil, err
		}
		for _, t := range resp.GetTuples() {
			key := t.GetKey()
			g, ok := granteeFromFGASubject(key.GetUser())
			if !ok {
				continue
			}
			g.Relation = key.GetRelation()
			out = append(out, g)
		}
		if token = resp.GetContinuationToken(); token == "" {
			return out, nil
		}
	}
}

// granteeFromFGASubject parses an OpenFGA subject string back into a Grantee, skipping any shape Grant never writes.
func granteeFromFGASubject(subject string) (authz.Grantee, bool) {
	if id, ok := strings.CutPrefix(subject, "user:"); ok {
		return authz.Grantee{UserID: id}, true
	}
	if id, ok := strings.CutPrefix(subject, "group:"); ok {
		if name, ok := strings.CutSuffix(id, "#member"); ok {
			return authz.Grantee{GroupID: name}, true
		}
	}
	if id, ok := strings.CutPrefix(subject, "team:"); ok {
		if team, relation, ok := strings.Cut(id, "#"); ok {
			if role, ok := authz.RoleOfUserset(relation); ok {
				return authz.Grantee{TeamID: team, Role: role}, true
			}
		}
	}
	return authz.Grantee{}, false
}

// BuildFGAChecker assembles the OpenFGA-backed checker. It reuses the same coarse
// roles (membershipAdapter) and request-scoped ownership (ownerResolver) as the
// embedded checker; only the decision engine differs. It bootstraps itself so the
// deployed model cannot drift from the embedded authz.ModelDSL: an empty
// storeID creates a store, an empty modelID transforms and writes model.fga. The
// returned ids are logged so they can be pinned via OPENFGA_STORE_ID /
// OPENFGA_MODEL_ID for a stable, reviewable deployment.
//
// apiToken is the shared secret OpenFGA is started with. Empty sends every call
// unauthenticated, which is the shape OpenFGA ships in: the store holding every
// authorization decision is then readable and writable by anything that can
// reach the port.
func BuildFGAChecker(authStore auth.Store, teamsEnabled bool, installs store.GitHubInstallationStore, apiURL, storeID, modelID, apiToken string) (authz.Checker, error) {
	cfg := &client.ClientConfiguration{
		ApiUrl:               apiURL,
		StoreId:              storeID,
		AuthorizationModelId: modelID,
	}
	if apiToken != "" {
		cfg.Credentials = &fgacreds.Credentials{
			Method: fgacreds.CredentialsMethodApiToken,
			Config: &fgacreds.Config{ApiToken: apiToken},
		}
	}
	fga, err := client.NewSdkClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("openfga client: %w", err)
	}
	ctx := context.Background()

	if storeID == "" {
		st, err := fga.CreateStore(ctx).Body(client.ClientCreateStoreRequest{Name: "dagweave"}).Execute()
		if err != nil {
			return nil, fmt.Errorf("openfga create store: %w", err)
		}
		storeID = st.GetId()
		if err := fga.SetStoreId(storeID); err != nil {
			return nil, fmt.Errorf("openfga set store id: %w", err)
		}
		log.Printf("openfga: created store %s (set OPENFGA_STORE_ID=%s to pin it)", storeID, storeID)
	}

	if modelID == "" {
		modelJSON, err := transformer.TransformDSLToJSON(authz.ModelDSL)
		if err != nil {
			return nil, fmt.Errorf("openfga transform model.fga: %w", err)
		}
		var body client.ClientWriteAuthorizationModelRequest
		if err := json.Unmarshal([]byte(modelJSON), &body); err != nil {
			return nil, fmt.Errorf("openfga decode model: %w", err)
		}
		resp, err := fga.WriteAuthorizationModel(ctx).Body(body).Execute()
		if err != nil {
			return nil, fmt.Errorf("openfga write model: %w", err)
		}
		modelID = resp.GetAuthorizationModelId()
		if err := fga.SetAuthorizationModelId(modelID); err != nil {
			return nil, fmt.Errorf("openfga set model id: %w", err)
		}
		log.Printf("openfga: wrote authorization model %s (set OPENFGA_MODEL_ID=%s to pin it)", modelID, modelID)
	}

	var members authz.Memberships
	if ts, ok := authStore.(auth.TeamStore); ok {
		members = membershipAdapter{teams: ts}
	}
	return authz.NewFGA(sdkClient{c: fga}, members, newOwnerResolver(teamsEnabled, installs), groupMemberships(authStore), teamsEnabled), nil
}
