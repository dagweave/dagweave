// readBody's ceiling, from the sender's side. A body past maxBody must be refused, not
// truncated and handed on, which would make the next parse report a syntax error in a document
// that was fine when it left.
package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// The parse errors a truncated body would produce. None of them may appear.
var blamesTheSender = []string{
	"unexpected EOF",
	"unexpected end of JSON input",
	"parse IR JSON",
	"invalid request body",
}

// Two of readBody's thirteen callers, and the two a canvas edit reaches.
var bodyLimitRoutes = []struct{ name, path string }{
	{"the compile behind every edit", "/api/compile"},
	{"the save", "/api/workflows"},
}

func TestABodyOverTheLimitIsRefusedAndNotBlamedOnTheSender(t *testing.T) {
	// Two canvases that bracket the ceiling.
	under, over := canvasIR(4300), canvasIR(4400)
	if len(under) > maxBody || len(over) <= maxBody {
		t.Fatalf("the fixtures stopped bracketing maxBody=%d: under=%d over=%d",
			maxBody, len(under), len(over))
	}

	for _, route := range bodyLimitRoutes {
		t.Run(route.name, func(t *testing.T) {
			srv := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
			defer srv.Close()

			status, body := postBody(t, srv.URL+route.path, over)
			if status == http.StatusOK {
				t.Fatalf("a %d-byte body was accepted and maxBody is %d, so this test measures nothing",
					len(over), maxBody)
			}
			if !strings.Contains(body, fmt.Sprintf("%d-byte limit", maxBody)) {
				t.Errorf("the author reads %q, which never names the %d-byte limit that stopped them",
					firstLine(body), maxBody)
			}
			for _, blame := range blamesTheSender {
				if strings.Contains(body, blame) {
					t.Errorf("the author reads %q, which reads as their own document being malformed",
						firstLine(body))
				}
			}

			if status, body := postBody(t, srv.URL+route.path, under); status != http.StatusOK {
				t.Errorf("a %d-byte body under maxBody was refused %d: %s",
					len(under), status, firstLine(body))
			}
		})
	}
}

func postBody(t *testing.T, url, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	return resp.StatusCode, strings.TrimSpace(string(b))
}
