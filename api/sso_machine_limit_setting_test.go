package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

func TestMachineSignInLimitSetting(t *testing.T) {
	const path = "/api/teams/acme/sso/machine-sign-in"
	ctx := context.Background()
	setup := func(t *testing.T) (deviceFixture, *http.Cookie) {
		t.Helper()
		f := newDeviceFixture(t)
		f.s.Auth.Google = fakeGoogle{}
		if err := f.as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "acme", HDDomain: "test"}); err != nil {
			t.Fatal(err)
		}
		return f, f.session(t, f.alice, "")
	}
	read := func(t *testing.T, f deviceFixture, c *http.Cookie) int {
		t.Helper()
		w := do(t, f.s, http.MethodGet, "/api/teams/acme/sso", "", c)
		var v struct {
			MachineSignInDays *int `json:"machineSignInDays"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.MachineSignInDays == nil {
			t.Fatalf("get: %d %s", w.Code, w.Body)
		}
		return *v.MachineSignInDays
	}
	audits := func(t *testing.T, f deviceFixture) []store.AuditEvent {
		t.Helper()
		evs, err := f.ms.ListAudit(store.AuditFilter{OwnerID: "acme", Action: "team.sso.machine_limit"})
		if err != nil {
			t.Fatal(err)
		}
		return evs
	}

	t.Run("default", func(t *testing.T) {
		f, owner := setup(t)
		if got := read(t, f, owner); got != 7 {
			t.Fatalf("saved connection: %d, want 7", got)
		}
		if err := f.as.DeleteSSOConnection(ctx, "acme"); err != nil {
			t.Fatal(err)
		}
		if got := read(t, f, owner); got != 7 {
			t.Fatalf("no connection: %d, want 7", got)
		}
		w := do(t, f.s, http.MethodPut, path, `{"days":3}`, owner)
		if w.Code != http.StatusNotFound {
			t.Fatalf("no connection: put %d %s, want 404", w.Code, w.Body)
		}
	})

	t.Run("accepts", func(t *testing.T) {
		f, owner := setup(t)
		for _, days := range []string{"1", "30", "0"} {
			w := do(t, f.s, http.MethodPut, path, `{"days":`+days+`}`, owner)
			if w.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", days, w.Code, w.Body)
			}
			var v map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
				t.Fatal(err)
			}
			got, _ := json.Marshal(v["machineSignInDays"])
			stored, _ := json.Marshal(read(t, f, owner))
			if string(got) != days || string(stored) != days {
				t.Fatalf("%s: answered %s, read back %s", days, got, stored)
			}
		}
	})

	t.Run("rejects", func(t *testing.T) {
		f, owner := setup(t)
		for _, body := range []string{`{"days":-1}`, `{"days":31}`, `{"days":1.5}`, `{"days":"7"}`, `{"days":null}`, `{}`, ``} {
			w := do(t, f.s, http.MethodPut, path, body, owner)
			if w.Code != http.StatusBadRequest {
				t.Errorf("%q: %d %s, want 400", body, w.Code, w.Body)
			}
			var v struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &v)
			if v.Error != errSSOMachineDays.Error() {
				t.Errorf("%q: message %q", body, v.Error)
			}
		}
		if got := read(t, f, owner); got != 7 {
			t.Fatalf("limit %d after refusals, want 7", got)
		}
		if n := len(audits(t, f)); n != 0 {
			t.Fatalf("%d audit entries after refusals", n)
		}
	})

	t.Run("roles", func(t *testing.T) {
		f, _ := setup(t)
		for _, tc := range []struct {
			email string
			role  authz.Role
			want  int
		}{
			{"owner2@test", auth.RoleOwner, http.StatusOK},
			{"admin@test", auth.RoleAdmin, http.StatusOK},
			{"editor@test", auth.RoleEditor, http.StatusForbidden},
			{"viewer@test", auth.RoleViewer, http.StatusForbidden},
			{"outsider@test", 0, http.StatusNotFound},
		} {
			u := mkTeamUser(t, f.as, tc.email)
			if tc.role != 0 {
				if err := f.as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: u.ID, Role: tc.role}); err != nil {
					t.Fatal(err)
				}
			}
			before, err := f.as.SSOConnectionByTeam(ctx, "acme")
			if err != nil {
				t.Fatal(err)
			}
			days := before.SignInLimitDays + 1
			body, _ := json.Marshal(map[string]int{"days": days})
			w := do(t, f.s, http.MethodPut, path, string(body), f.session(t, u, ""))
			if w.Code != tc.want {
				t.Fatalf("%s: %d %s, want %d", tc.email, w.Code, w.Body, tc.want)
			}
			after, err := f.as.SSOConnectionByTeam(ctx, "acme")
			if err != nil {
				t.Fatal(err)
			}
			if tc.want != http.StatusOK {
				days = before.SignInLimitDays
			}
			if after.SignInLimitDays != days {
				t.Fatalf("%s: stored %d, want %d", tc.email, after.SignInLimitDays, days)
			}
		}
	})

	t.Run("audit", func(t *testing.T) {
		f, owner := setup(t)
		// The repeated 3 changes nothing, so it is not an entry.
		for _, days := range []string{"3", "3", "0"} {
			if w := do(t, f.s, http.MethodPut, path, `{"days":`+days+`}`, owner); w.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", days, w.Code, w.Body)
			}
		}
		evs := audits(t, f)
		got := map[string]bool{}
		for _, e := range evs {
			b, _ := json.Marshal(e.Details)
			got[string(b)] = true
			if e.ActorUserID != f.alice.ID || e.ObjectID != "acme" {
				t.Errorf("entry %+v", e)
			}
		}
		if len(evs) != 2 || !got[`{"new":3,"old":7}`] || !got[`{"new":0,"old":3}`] {
			t.Fatalf("audit details %v (%d entries)", got, len(evs))
		}
	})
}
