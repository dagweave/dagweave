// The API's own liveness probe. Unauthenticated and mounted in OuterHandler, so
// no session, CSRF or bearer gate stands in front of it. A 200 says this process
// took a connection, matched a route and wrote a reply. It says nothing else.
// It is a plain function and not a method on Server so it cannot reach a
// store even by accident: a probe that reads a dependency turns a slow query
// into a page.
package api

import "net/http"

// healthzPath is exact and not a prefix. The public API vhost returns 404 for
// every location it does not name, so this sits under /api with the routes that
// vhost already publishes.
const healthzPath = "/api/healthz"

// healthz reports no version, no build and no dependency status. The request
// goes unread; nothing in it changes the answer.
func healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	// Cloudflare fronts this hostname, and a cached 200 reads green over a dead container.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}
