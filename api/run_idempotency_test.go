package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// getAs sends a cookie-authenticated GET.
func (f *v1Fixture) getAs(path, session string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

// editorRun is the editor's own run POST: a session cookie, and a key when one is given.
func (f *v1Fixture) editorRun(workflowID, session, key, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/workflows/"+workflowID+"/run", strings.NewReader(body))
	r.Header.Set(csrfHeader, "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	if key != "" {
		r.Header.Set(idempotencyHeader, key)
	}
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

// The Run dialog's Try again re-sends the launch after a 500 or a lost reply. With
// the dialog's key on both sends, the second one reads the first's answer.
func TestEditorRunReplaysARetriedKey(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)

	first := f.editorRun(wfID, sess, "dialog-key-1", runBody(connID))
	if first.Code != http.StatusOK {
		t.Fatalf("first POST = %d, body %s", first.Code, first.Body.String())
	}
	second := f.editorRun(wfID, sess, "dialog-key-1", runBody(connID))
	if second.Code != http.StatusOK {
		t.Fatalf("retry = %d, body %s", second.Code, second.Body.String())
	}
	if first.Body.String() != second.Body.String() {
		t.Fatalf("retry answered %s, want the first reply %s", second.Body.String(), first.Body.String())
	}
	if second.Header().Get(idempotencyReplayed) != "true" {
		t.Fatalf("retry did not say it was replayed: headers %v", second.Header())
	}
	if runs := f.runsFor(t, uid); len(runs) != 1 {
		t.Fatalf("the retry started %d runs, want 1", len(runs))
	}
}

// The key is optional on the editor's route, so a client that sends none keeps working
// and every press is its own run, as before.
func TestEditorRunWithoutAKeyStillRuns(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)

	for i := 0; i < 2; i++ {
		if w := f.editorRun(wfID, sess, "", runBody(connID)); w.Code != http.StatusOK {
			t.Fatalf("keyless POST %d = %d, body %s", i, w.Code, w.Body.String())
		}
	}
	if runs := f.runsFor(t, uid); len(runs) != 2 {
		t.Fatalf("keyless presses started %d runs, want 2", len(runs))
	}
}

// A failed launch releases its key, so Try again with the same key is a real second attempt.
func TestEditorRunKeyIsReleasedByAFailure(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)

	bad := f.editorRun(wfID, sess, "dialog-key-2", `{"connectorId":"nope","namespace":"argo"}`)
	if bad.Code < 400 {
		t.Fatalf("a run on an unknown cluster = %d, want a refusal", bad.Code)
	}
	if w := f.editorRun(wfID, sess, "dialog-key-2", runBody(connID)); w.Code != http.StatusOK {
		t.Fatalf("retry after a refusal = %d, body %s", w.Code, w.Body.String())
	}
}

// F15 depends on these answering 404 and never 500, so the page can tell "gone" from "broken".
func TestUnknownAndMalformedIDsAre404(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	for _, id := range []string{"nope", "not-a-uuid", "00000000-0000-0000-0000-000000000000", "a%20b", "%00", "%FF%FE"} {
		for _, kind := range []string{"workflows", "runs"} {
			path := "/api/" + kind + "/" + id
			if w := f.getAs(path, sess); w.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404 (body %s)", path, w.Code, w.Body.String())
			}
		}
	}
}
