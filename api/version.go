// The commit this binary was built from, so a running process can say what it is
// and not what a tag claims. A deploy
// pins an image by digest, and "with a pin set nothing forces the digest to be a
// build of the named sha". A value compiled in by the build answers that; an
// environment variable would only repeat what somebody typed.
//
// Deliberately NOT on /api/healthz. That route answers two bytes and
// reads nothing, so it cannot fail for a reason unrelated to the process being up,
// and a probe that grows fields is the failure that ADR is named after.
package api

import "net/http"

// versionPath is unauthenticated because the thing most likely to ask is a person
// diagnosing an outage, or a check that has no session to offer.
const versionPath = "/api/version"

// version reports the build stamp and nothing else. Empty means a build that never
// set it, which is every `go build` a developer runs, and it says so and does not
// invent a value.
func (s *Server) version(w http.ResponseWriter, _ *http.Request) {
	sha := s.BuildSHA
	if sha == "" {
		sha = "unknown"
	}
	writeJSON(w, http.StatusOK, map[string]string{"sha": sha})
}
