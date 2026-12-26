package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/authz"
)

// DELETE /api/connectors/{id} is what the share dialog's "Can edit ... Includes Can
// view and Can delete" promises a per-connector grantee. A grant on the one
// connector decides it, whatever the caller's team role, and the team-wide
// "enrol a cluster" check stays admin-only.
func TestDeleteConnectorByPerConnectorGrantee(t *testing.T) {
	for _, role := range []authz.Role{authz.RoleViewer, authz.RoleEditor} {
		for _, tc := range []struct {
			relation string
			want     int
		}{
			{"", http.StatusForbidden},
			{authz.RoleViewer.String(), http.StatusForbidden},
			{authz.RelationRunner, http.StatusForbidden},
			{authz.RoleEditor.String(), http.StatusNoContent},
			{authz.RelationDeleter, http.StatusNoContent},
		} {
			s, _, as, connID, _ := adoptedRunsServer(t, "u1", role)
			if tc.relation != "" {
				if err := as.(authz.TupleStore).Put(context.Background(), authz.Object{Type: "connector", ID: connID},
					tc.relation, authz.Subject{UserID: "u1"}); err != nil {
					t.Fatal(err)
				}
			}
			w := httptest.NewRecorder()
			r := reqAs(http.MethodDelete, "", "u1")
			r.SetPathValue("id", connID)
			s.deleteConnector(w, r)
			if w.Code != tc.want {
				t.Errorf("team %s with %q grant: DELETE connector = %d, want %d", role, tc.relation, w.Code, tc.want)
			}

			// The grant is on one connector, so it never opens the team-wide enrol.
			w = httptest.NewRecorder()
			s.createConnector(w, reqAs(http.MethodPost, `{"name":"new"}`, "u1"))
			if w.Code != http.StatusForbidden {
				t.Errorf("team %s with %q grant: POST connector = %d, want 403", role, tc.relation, w.Code)
			}
		}
	}
}
