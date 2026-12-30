package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
)

// writeRequest is a JSON write as the SPA sends it, with the header the mux requires.
func writeRequest(method, target, body string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(csrfHeader, "XMLHttpRequest")
	return r
}
