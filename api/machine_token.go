// POST /api/v1/machine/token: a machine that dagweave login signed in swaps its
// connector assertion for an ordinary dwk_ token that lives fifteen minutes, so
// dagweave start can read a workflow and start a run on the team's clusters
// without a second sign-in. The assertion is the credential, checked exactly as
// the connector wire checks it (signature, audience, expiry, single use, and the
// owner still on the team with a role that can run workflows and within its
// single sign-on limit). What comes back is
// the owner's own personal token with three scopes, so every later call goes
// through the same /api/v1 gates a token from Settings does and nothing here
// decides what the owner may do.
package api

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

const machineTokenTTL = 15 * time.Minute

const auditActionAPITokenMachine = "apitoken.machine"

// machineTokenScopes is what dagweave start does: find a workflow and its parameters, pick a cluster, start the run and watch it.
var machineTokenScopes = []string{scopeWorkflowsRead, scopeRunsRead, scopeRunsWrite}

var (
	errMachineAssertion = errors.New("that machine sign-in was not accepted. Run dagweave login again")
	errNotAMachine      = errors.New("only a machine signed in with dagweave login can ask for this token")
)

func (s *Server) exchangeMachineToken(w http.ResponseWriter, r *http.Request) {
	tokens, ok := s.apiTokenStore()
	if !ok || s.Connectors == nil {
		writeError(w, http.StatusNotFound, errAPITokenDenied)
		return
	}
	if !s.oidcLimit().allow("machine:" + s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	c, err := newBearerInterceptor(s.Connectors).verify(r.Header.Get("Authorization"))
	if err != nil {
		writeError(w, http.StatusUnauthorized, errMachineAssertion)
		return
	}
	if !isMachine(c) {
		writeError(w, http.StatusForbidden, errNotAMachine)
		return
	}
	// The owner may have left the team, changed role or gone past its sign-in limit, since this machine signed in.
	refusal, err := s.machineRefusal(r.Context(), c)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if refusal != nil {
		//failopen:allow exchangeMachineToken open=403 0326-the-error-that-became-an-answer.md -- the refusal is the rule's answer, and a failed read has already answered 500
		writeError(w, http.StatusForbidden, refusal)
		return
	}

	plaintext, hash, err := auth.NewAPIToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	now := time.Now()
	exp := now.Add(machineTokenTTL)
	tok := auth.APIToken{
		UserID:    c.OwnerUserID,
		Kind:      auth.APITokenKindPersonal,
		TeamID:    c.OwnerID,
		Name:      fmt.Sprintf("dagweave start on %s", c.Name),
		TokenHash: hash,
		Scopes:    machineTokenScopes,
		CreatedAt: now,
		ExpiresAt: &exp,
	}
	tokID, err := tokens.CreateAPIToken(r.Context(), tok)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	tok.ID = tokID
	s.auditEvent(r, c.OwnerID, c.OwnerUserID, "", auditActionAPITokenMachine, store.AuditOutcomeSuccess, "connector", c.ID,
		map[string]string{"machine": c.Name, "tokenId": tokID})

	view := toAPITokenView(tok)
	view.Token = plaintext
	writeJSON(w, http.StatusCreated, view)
}
