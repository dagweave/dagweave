package api

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// A route that is not mounted has to say so in the log. Without it, a run is silently capped at
// 512 KiB across the whole run instead of 3 MiB per file.
func TestUnsignedRunUploadSaysWhyItIsNotThere(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	s := &Server{Runs: store.NewMemory(), Dispatcher: &Dispatcher{}}
	mux := s.Handler()

	// The route itself is absent. GET is used so ServeMux answers from its table without running the
	// handler: a registered path with the wrong method is 405, an unregistered one is 404.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/workflows/w1/inputs", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unsigned upload path answered %d, want 404: no secret means no route", rec.Code)
	}

	got := logged.String()
	if !strings.Contains(got, "RUN_UPLOAD_SECRET") {
		t.Errorf("boot said nothing about RUN_UPLOAD_SECRET; log was %q", got)
	}
	// The numbers are in the message so the reader sees what a missing route costs.
	for _, want := range []string{"512 KiB", "3 MiB"} {
		if !strings.Contains(got, want) {
			t.Errorf("the warning never names %s, so it does not say what is lost; log was %q", want, got)
		}
	}
}

// And with a secret the route mounts and nothing is logged, so the warning stays rare enough to read.
func TestSignedRunUploadMountsQuietly(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	s := &Server{Runs: store.NewMemory(), Dispatcher: &Dispatcher{}, RunUploadSecret: "a-key"}
	mux := s.Handler()

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/workflows/w1/inputs", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("signed upload path answered %d, want 405: the path is registered for POST", rec.Code)
	}
	if strings.Contains(logged.String(), "RUN_UPLOAD_SECRET") {
		t.Errorf("warned about a secret that is set; log was %q", logged.String())
	}
}
