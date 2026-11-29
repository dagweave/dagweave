// The mint end of an artifact capability. Artifact bytes are served from their
// own registrable domain, where no session cookie of ours is ever sent, so the
// authority to read one artifact has to be minted here, on the app origin,
// behind the gates every other run read already passes. Nothing in this file is a
// second authorisation path: it is authorize + the owner-scoped GetRun +
// requireMaySeeRun, in that order, exactly as getRun and getNodeLogs run them, and
// then a check that the object asked for is one this run actually produced. The
// action it authorizes is run:artifacts, which every role holding run:read also
// holds; it is its own action so it can be granted or withheld separately.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// artifactCapabilityPath is where a minted capability points on the artifact origin; the token is the whole of the URL's authority, so nothing else is in it.
const artifactCapabilityPath = "/a/"

type artifactTokenRequest struct {
	Bucket string `json:"bucket"`
	Key    string `json:"key"`
}

type artifactTokenResponse struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// mintArtifactToken is POST /api/runs/{id}/artifacts/token: hand back a
// short-lived URL on the artifact origin naming one object of this run. The
// object arrives in the body rather than the path because an S3 key contains
// slashes and a name does not identify one artifact.
func (s *Server) mintArtifactToken(w http.ResponseWriter, r *http.Request) {
	run, err := s.artifactRun(w, r)
	if err != nil {
		return
	}

	var body artifactTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// Without this the caller names any object in the user's store and we sign for it: a capability for a run's artifacts would be a capability for the bucket.
	if !runProducedArtifact(run, body.Bucket, body.Key) {
		writeSentinelErr(w, store.ErrNotFound)
		return
	}
	// A capability against a connector we know cannot answer redeems into a timeout, so refuse it here where there is somebody to tell.
	if s.Dispatcher != nil {
		if serves, known := s.Dispatcher.ServesArtifactBytes(run.ConnectorID); known && !serves {
			writeError(w, http.StatusServiceUnavailable, errors.New("this run's cluster can't send artifacts back until its Dagweave connector is upgraded"))
			return
		}
	}

	expires := time.Now().Add(store.ArtifactTokenTTL)
	// run.OwnerID, not the request's: this is the owner the redeeming side, which has no session, must scope its own read of the run to.
	token, err := s.ArtifactTokens.MintArtifactToken(run.OwnerID, run.ID, body.Bucket, body.Key, expires)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Who was handed the authority to read which object, since the read itself happens on an origin that knows no user.
	s.recordAudit(r, run.OwnerID, auditActionArtifactToken, store.AuditOutcomeSuccess, "run", run.ID,
		map[string]string{"bucket": body.Bucket, "key": body.Key})
	writeJSON(w, http.StatusOK, artifactTokenResponse{
		URL:       s.ArtifactOrigin + artifactCapabilityPath + token,
		ExpiresAt: expires,
	})
}

// artifactRun is the run whose artifacts the caller may open. An error means the
// refusal is already written.
func (s *Server) artifactRun(w http.ResponseWriter, r *http.Request) (store.Run, error) {
	// Owner-scoped, so another team's run id is a 404 and not a refusal that says the id is real.
	run, obj, err := store.OwnedRun(s.Runs, r.PathValue("id"), s.ownerID(r))
	if err != nil {
		writeSentinelErr(w, err)
		return store.Run{}, err
	}
	// run:artifacts, not run:read: what comes back opens the bytes, and the run row said nothing about them.
	if err := s.authorize(r, authz.ActionRunArtifacts, obj); err != nil {
		writeAuthzErr(w, err)
		return store.Run{}, err
	}
	if err := s.requireMaySeeRun(r, run); err != nil {
		writeSentinelErr(w, err)
		return store.Run{}, err
	}
	return run, nil
}

// mayViewArtifacts answers the run detail's View control with the same
// run:artifacts the mint gates on, so the button and the endpoint behind it cannot
// disagree. It asks the checker directly rather than through authorize: nobody has
// attempted anything yet, and a refusal audited on every run render would bury the
// mint refusals that mean something. RBAC off is every caller, as everywhere else.
func (s *Server) mayViewArtifacts(r *http.Request) bool {
	if s.Authz == nil {
		return true
	}
	sub := authz.Subject{}
	if u, ok := userFromContext(r.Context()); ok {
		sub.UserID = u.ID
	}
	ok, err := s.Authz.Can(r.Context(), sub, authz.ActionRunArtifacts, authz.Object{Type: "run", ID: r.PathValue("id")})
	return err == nil && ok
}

// runProducedArtifact reports whether bucket/key is one of the artifacts this run reported.
func runProducedArtifact(run store.Run, bucket, key string) bool {
	if bucket == "" || key == "" {
		return false
	}
	var arts []runArtifact
	if err := json.Unmarshal(run.Artifacts, &arts); err != nil {
		return false
	}
	for _, a := range arts {
		if a.Bucket == bucket && a.Key == key {
			return true
		}
	}
	return false
}

// artifactOriginUsable reports whether ARTIFACT_ORIGIN is set to something that
// can safely hold hostile bytes. ALLOWED_ORIGINS must not gain the artifact
// origin: an origin in that allowlist has the app's CORS trust, which the separate
// domain exists to avoid, so nothing is minted for it at all.
func (s *Server) artifactOriginUsable() bool {
	if s.ArtifactOrigin == "" {
		return false
	}
	return !originAllowed(s.ArtifactOrigin, s.allowedOrigins())
}

// errArtifactOriginAllowlisted is what the mount logs when it refuses, so a missing route can be diagnosed.
var errArtifactOriginAllowlisted = errors.New(
	"ARTIFACT_ORIGIN is also in ALLOWED_ORIGINS, so artifact bytes would be served to an origin the app trusts: " +
		"the artifact routes stay unmounted until they differ")
