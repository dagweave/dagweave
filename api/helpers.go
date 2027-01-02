package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// 1 MiB. An authored canvas reaches it at about 4,350 nodes, so somebody can
// actually hit this.
const maxBody = 1 << 20

// errBodyTooLarge is what a caller gets instead of a body with its tail cut off.
// A truncated document is still JSON up to the cut, so the parse that follows
// fails in the middle and the sender reads a syntax error about their own
// document for a limit that is ours.
var errBodyTooLarge = fmt.Errorf("that request is over the %d-byte limit. Send something smaller", maxBody)

func readBody(r *http.Request) ([]byte, error) {
	return readBodyUpTo(r, maxBody)
}

// readBodyUpTo is readBody for the one route that takes a file, which is bigger.
func readBodyUpTo(r *http.Request, limit int) ([]byte, error) {
	// One byte past is what tells a body at the limit from one over it.
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(body) > limit {
		if limit == maxBody {
			return nil, errBodyTooLarge
		}
		return nil, fmt.Errorf("that request is over the %d-byte limit. Send something smaller", limit)
	}
	return body, nil
}

// nameOf pulls the workflow name out of raw IR, tolerating malformed input
// (the compiler validates properly; this is only for the list view).
func nameOf(raw []byte) string {
	var v struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.Name
}

// withName sets the document's name, leaving its other fields as they are.
func withName(raw []byte, name string) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	quoted, err := json.Marshal(name)
	if err != nil {
		return nil, err
	}
	doc["name"] = quoted
	return json.Marshal(doc)
}

// withOwnName is withName for a copy, whose runs go under the copy's name and not an imported
// generateName. A CronWorkflow keeps it: that names the object a trigger has deployed.
func withOwnName(raw []byte, name string) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if string(doc["kind"]) != `"CronWorkflow"` {
		delete(doc, "generateName")
		var err error
		if raw, err = json.Marshal(doc); err != nil {
			return nil, err
		}
	}
	return withName(raw, name)
}

// folderOf pulls the workflow folder out of raw IR, tolerating malformed input.
// The folder is an optional top-level string sibling of name; absent means "".
func folderOf(raw []byte) string {
	var v struct {
		Folder string `json:"folder"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.Folder
}

// workflowIDOf pulls the stored workflow id out of raw IR, tolerating malformed
// input. An unsaved workflow has no workflowId; absent means "" and the caller
// skips reverse-index bookkeeping.
func workflowIDOf(raw []byte) string {
	var v struct {
		WorkflowID string `json:"workflowId"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.WorkflowID
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	// Every one of these answers is about one user's account, and none of them
	// is worth keeping. Without this a browser is free to decide for itself, and
	// what it decides sits on the disk of whatever machine they were using.
	// artifact_serve.go and health.go already say so for their own routes; this is
	// the same for the rest. Anything that has already chosen keeps it,
	// which leaves run_events.go's no-cache alone.
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	// 500 is the one status that means nobody knew what happened, so its text is
	// whatever the failing layer said and none of it was written for a user.
	// pgx spells its connection failures out in full, host and user and database
	// and port, and the modals put the error field straight on the screen.
	//
	// 502 and 503 are different: they name an upstream that answered badly, and
	// the connector's own reason is worth showing.
	if status == http.StatusInternalServerError {
		log.Printf("500: %v", err)
		writeJSON(w, status, map[string]string{"error": somethingWentWrong})
		return
	}
	body := map[string]string{"error": err.Error()}
	var d interface{ Detail() string }
	if errors.As(err, &d) {
		body["detail"] = d.Detail()
	}
	writeJSON(w, status, body)
}

const somethingWentWrong = "Something went wrong on our side. Try again in a minute."

// writeSignInError is writeError for a sign-in leg the browser lands on. A person
// there gets a page with a way back instead of raw JSON; any other caller gets the JSON.
func writeSignInError(w http.ResponseWriter, r *http.Request, status int, err error) {
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		writeError(w, status, err)
		return
	}
	msg := err.Error()
	if status == http.StatusInternalServerError {
		log.Printf("500: %v", err)
		msg = somethingWentWrong
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><title>Sign-in</title><p>%s</p><p><a href="/">Back to Dagweave</a></p>`, html.EscapeString(msg))
}

// errStoreUnavailable is the 503 body when a read failed before anything was written. The cause goes to the log.
var errStoreUnavailable = errors.New("part of Dagweave isn't responding. Nothing was changed, so try again in a minute")

// storeUnavailable logs the read that failed and returns the body the caller gets instead.
func storeUnavailable(where string, err error) error {
	log.Printf("503: %s: %v", where, err)
	return errStoreUnavailable
}

// writeSentinelErr maps the sentinels that say a resource is absent or already
// taken, whichever package raised them. The status belongs to the sentinel and
// not to the route, so they are answered here and not at each call site.
func writeSentinelErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrGroupExists),
		errors.Is(err, auth.ErrSSODomainTaken),
		errors.Is(err, auth.ErrSSONotVerified),
		errors.Is(err, auth.ErrSSOSetForOrganisation):
		writeError(w, http.StatusConflict, err)
	case errors.Is(err, store.ErrNotFound),
		errors.Is(err, auth.ErrTeamNotFound),
		errors.Is(err, auth.ErrMemberNotFound),
		errors.Is(err, auth.ErrInviteNotFound),
		errors.Is(err, auth.ErrSSONotConfigured),
		errors.Is(err, auth.ErrGroupNotFound):
		writeError(w, http.StatusNotFound, err)
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}

// csrfHeader is the custom request header the SPA sends on every request. A
// cross-site HTML form cannot set a custom header, and SameSite=Lax already
// blocks cross-site cookie sends on subrequests, so requiring this header on
// mutations is a sufficient CSRF defence. Keep the name in sync with
// web/src/api.ts.
const csrfHeader = "X-Requested-With"

// cors allows the frontend to call the API and answers preflight requests
// before routing.
//
// When no ALLOWED_ORIGINS are configured, it keeps a wide-open policy:
// Access-Control-Allow-Origin: * and no credentials. When an allowlist
// is configured (independent of AUTH_ENABLED), a request whose Origin is on the
// list gets that exact Origin echoed back with Access-Control-Allow-Credentials:
// true (the wildcard cannot be used with credentials), plus Vary: Origin so
// caches key on it.
func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.setCORSHeaders(w, r)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) setCORSHeaders(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, "+csrfHeader)

	origins := s.allowedOrigins()
	if len(origins) == 0 {
		// No allowlist configured: preserve the original wide-open behaviour.
		w.Header().Set("Access-Control-Allow-Origin", "*")
		return
	}
	origin := r.Header.Get("Origin")
	if origin != "" && originAllowed(origin, origins) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Add("Vary", "Origin")
	}
}

// allowedOrigins is the credentialed-CORS allowlist. It is read from the Server
// field so it applies regardless of AUTH_ENABLED; auth is not consulted here.
func (s *Server) allowedOrigins() []string {
	return s.AllowedOrigins
}

// originAllowed matches a request Origin against the configured allowlist. A
// browser never sends a trailing slash, and an operator writing the variable by
// hand often does; since this decides whether a write is refused, that typo
// would be an outage and not a quiet CORS failure, so tolerate it.
func originAllowed(origin string, allowed []string) bool {
	for _, a := range allowed {
		if strings.TrimRight(a, "/") == origin {
			return true
		}
	}
	return false
}

// csrf rejects state-changing requests that lack the custom CSRF header, and
// those whose Origin names a site we do not serve. It is wired in only when auth
// is enabled, so auth-off behaviour is unchanged. GETs and preflight (OPTIONS,
// already answered by cors before this runs) are never checked.
func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			// The public surface authenticates by bearer token and never reads a cookie, so a forged form post carries no credential to spend.
			if strings.HasPrefix(r.URL.Path, v1Prefix) {
				break
			}
			// The identity provider posts this from its own origin with a plain form. It reads no cookie, and the signed response is its own proof.
			if r.URL.Path == "/api/auth/saml/acs" {
				break
			}
			if r.Header.Get(csrfHeader) == "" {
				writeError(w, http.StatusForbidden, errors.New("missing CSRF header"))
				return
			}
			if !s.originPermitted(r) {
				writeError(w, http.StatusForbidden, errors.New("origin not allowed"))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// originPermitted is the second half of the CSRF defence: a write whose Origin
// names somebody else is refused outright, so the custom header is not the
// only thing between a cross-site page and a cookie-authenticated mutation.
//
// It can only speak when ALLOWED_ORIGINS is configured. The API sits behind the
// Next rewrite, so its own r.Host is the internal service name and says nothing
// about the public origin. The allowlist is the only place that knowledge
// exists. A request with no Origin at all is let through: not every proxy
// forwards the header, and refusing those would break writes on a topology we
// cannot see from here.
func (s *Server) originPermitted(r *http.Request) bool {
	origins := s.allowedOrigins()
	if len(origins) == 0 {
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	return originAllowed(origin, origins)
}
