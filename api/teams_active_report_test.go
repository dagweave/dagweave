package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A session that has never switched teams is not a session with no team. The
// server treats it as the personal one (sessionContext: no pin leaves the
// personal team), so the active team reported to the browser must match. Two
// surfaces read "" as no team at all: TeamSettingsModal gates on it and
// ShareModal returns early on it.
//
// The e2e setup in e2e-authed/authed.ts posts to /api/teams/switch, so the
// browser suite only ever sees the pinned state.
func TestTeamsReportsThePersonalTeamWhenTheSessionNeverSwitched(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	// The personal team is an alias (its id is the user id) and needs no row for
	// ownership to resolve, but the switcher lists rows. This is how those rows
	// come to exist, so it is the shape a real deployment is in.
	ts, ok := f.srv.teamStore()
	if !ok {
		t.Fatal("no team store, so the switcher this guards cannot exist")
	}
	if _, err := ts.BackfillPersonalTeams(context.Background()); err != nil {
		t.Fatalf("backfill personal teams: %v", err)
	}

	r := httptest.NewRequest(http.MethodGet, "/api/teams", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/teams = %d, want 200 (%s)", w.Code, w.Body)
	}
	var got struct {
		ActiveTeamID string `json:"activeTeamId"`
		Teams        []struct {
			ID       string `json:"id"`
			Personal bool   `json:"personal"`
		} `json:"teams"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ActiveTeamID == "" {
		t.Fatal("activeTeamId is empty on a session that never switched, so the browser sees no active team")
	}
	if got.ActiveTeamID != uid {
		t.Fatalf("activeTeamId = %q, want the personal team %q", got.ActiveTeamID, uid)
	}
	// It has to resolve against the list, because the UI does teams.find(...).
	var found bool
	for _, tm := range got.Teams {
		if tm.ID == got.ActiveTeamID {
			found = true
			if !tm.Personal {
				t.Errorf("the reported active team %q is not flagged personal", tm.ID)
			}
		}
	}
	if !found {
		t.Fatalf("activeTeamId %q is not in the teams list, so teams.find returns undefined and the pane stays hidden", got.ActiveTeamID)
	}
}
