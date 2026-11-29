package api

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

// What a user's browser is handed when a query fails. The modals render the
// error field directly, so whatever the store returned ends up on their screen.
// pgx spells its connection failures out in full, host and user and database, and
// none of that is theirs to see.
func TestInternalErrorBodyKeepsPlumbingToItself(t *testing.T) {
	// The shape pgx returns when it cannot reach the database.
	pgxish := errors.New(
		`failed to connect to ` + "`host=db.internal user=dagweave database=dagweave`" +
			`: dial error (dial tcp 10.0.3.4:5432: connect: connection refused)`)
	rec := httptest.NewRecorder()
	writeSentinelErr(rec, pgxish)
	if rec.Code != 500 {
		t.Fatalf("an unrecognised error should be a 500, got %d", rec.Code)
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body was not json: %v", err)
	}
	for _, secret := range []string{"db.internal", "dagweave database", "10.0.3.4", "5432", "dial tcp"} {
		if strings.Contains(body.Error, secret) {
			t.Errorf("the 500 body hands the caller %q: %s", secret, body.Error)
		}
	}
	if body.Error == "" {
		t.Error("the body should still say something, just not that")
	}
}
