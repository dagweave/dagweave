package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
)

// counted flushes what the handlers accumulated and returns the stored rows for
// one user, which is the same path the history endpoint reads through.
func counted(t *testing.T, f *v1Fixture, uid string) map[auth.APIUsageKey]int64 {
	t.Helper()
	if err := f.srv.APIUsage.Flush(context.Background()); err != nil {
		t.Fatalf("flush the counters: %v", err)
	}
	rows, err := f.auth.APIUsageSince(context.Background(), uid, time.Time{})
	if err != nil {
		t.Fatalf("read the counters: %v", err)
	}
	out := map[auth.APIUsageKey]int64{}
	for _, r := range rows {
		out[r.APIUsageKey] = r.Requests
	}
	return out
}

// bucket looks one counter up, ignoring the hour, so a test straddling the top of
// an hour does not fail for it.
func bucket(rows map[auth.APIUsageKey]int64, tokenID, endpoint, outcome string) int64 {
	var n int64
	for key, v := range rows {
		if key.TokenID == tokenID && key.Endpoint == endpoint && key.Outcome == outcome {
			n += v
		}
	}
	return n
}

// The four things the live gauge cannot answer, counted through the real handler
// chain: which token, which endpoint, and the two outcomes nothing recorded before.
func TestV1CountsEveryCallAgainstItsToken(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "counted@test")
	f.srv.APIUsage = NewAPIUsageRecorder(f.auth)

	reader := f.mint(t, sess, scopeWorkflowsRead)
	other := f.mint(t, sess, scopeWorkflowsRead)

	for i := 0; i < 3; i++ {
		if w := f.get("/api/v1/workflows", reader.Token); w.Code != http.StatusOK {
			t.Fatalf("read #%d = %d", i, w.Code)
		}
	}
	if w := f.get("/api/v1/workflows", other.Token); w.Code != http.StatusOK {
		t.Fatalf("the second token's read = %d", w.Code)
	}
	// A live token at an endpoint whose scope it lacks: a 403 with a token to charge.
	if w := f.get("/api/v1/audit", reader.Token); w.Code != http.StatusForbidden {
		t.Fatalf("scopeless call = %d, want 403", w.Code)
	}
	// A token that does not exist has nobody to charge, so it must count nowhere.
	if w := f.get("/api/v1/workflows", "dwk_nope"); w.Code != http.StatusUnauthorized {
		t.Fatalf("unknown token = %d, want 401", w.Code)
	}

	rows := counted(t, f, uid)
	if got := bucket(rows, reader.ID, "GET /api/v1/workflows", auth.APIUsageOK); got != 3 {
		t.Errorf("the first token's reads counted %d, want 3", got)
	}
	if got := bucket(rows, other.ID, "GET /api/v1/workflows", auth.APIUsageOK); got != 1 {
		t.Errorf("the second token's reads counted %d, want 1; the two are not being told apart", got)
	}
	if got := bucket(rows, reader.ID, "GET /api/v1/audit", auth.APIUsageDenied); got != 1 {
		t.Errorf("the scope refusal counted %d, want 1", got)
	}
	var total int64
	for _, v := range rows {
		total += v
	}
	if total != 5 {
		t.Errorf("counted %d requests in all, want 5: the unauthenticated call was charged to somebody", total)
	}
}

// The 429 count is what a user looks for when a script starts failing.
func TestV1CountsRateLimitedCalls(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "throttled@test")
	f.srv.APIUsage = NewAPIUsageRecorder(f.auth)
	tok := f.mint(t, sess, scopeWorkflowsRead)

	perUser := apiRateLimitDefault.user
	for i := 0; i < perUser+2; i++ {
		f.get("/api/v1/workflows", tok.Token)
	}

	rows := counted(t, f, uid)
	if got := bucket(rows, tok.ID, "GET /api/v1/workflows", auth.APIUsageOK); got != int64(perUser) {
		t.Errorf("served calls counted %d, want %d", got, perUser)
	}
	if got := bucket(rows, tok.ID, "GET /api/v1/workflows", auth.APIUsageRateLimited); got != 2 {
		t.Errorf("429s counted %d, want 2", got)
	}
}

// The endpoint is the route pattern. A path would put a run id in a primary key
// and the table would then carry a row per run, for ever.
func TestV1CountsTheRoutePatternNotThePath(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "patterns@test")
	f.srv.APIUsage = NewAPIUsageRecorder(f.auth)
	tok := f.mint(t, sess, scopeRunsRead)

	for _, phase := range []string{"SUCCEEDED", "FAILED"} {
		id := f.seedRun(t, uid, phase)
		if w := f.get("/api/v1/runs/"+id, tok.Token); w.Code != http.StatusOK {
			t.Fatalf("read run %s: %d", id, w.Code)
		}
	}

	rows := counted(t, f, uid)
	if len(rows) != 1 {
		t.Fatalf("two runs produced %d counter rows, want 1: %v", len(rows), rows)
	}
	if got := bucket(rows, tok.ID, "GET /api/v1/runs/{id}", auth.APIUsageOK); got != 2 {
		t.Errorf("the pattern bucket counted %d, want 2", got)
	}
}

// The history endpoint is the read half: one caller's tokens, no one else's.
func TestAPITokenUsageHistory(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "history@test")
	f.srv.APIUsage = NewAPIUsageRecorder(f.auth)
	tok := f.mint(t, sess, scopeWorkflowsRead)

	_, strangerSess := f.user(t, "stranger@test")
	stranger := f.mint(t, strangerSess, scopeWorkflowsRead)
	f.get("/api/v1/workflows", tok.Token)
	f.get("/api/v1/workflows", stranger.Token)
	if err := f.srv.APIUsage.Flush(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}

	w := f.session("/api/tokens/usage/history", sess)
	if w.Code != http.StatusOK {
		t.Fatalf("history = %d body %s", w.Code, w.Body.String())
	}
	var got apiUsageHistoryView
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.BucketSeconds != 3600 {
		t.Errorf("bucketSeconds = %d, want 3600", got.BucketSeconds)
	}
	if len(got.Buckets) != 1 {
		t.Fatalf("got %d buckets, want only this caller's 1: %+v", len(got.Buckets), got.Buckets)
	}
	b := got.Buckets[0]
	if b.TokenID != tok.ID || b.Endpoint != "GET /api/v1/workflows" || b.Outcome != auth.APIUsageOK || b.Requests != 1 {
		t.Fatalf("bucket came back as %+v", b)
	}

	// The window is bounded by retention, since asking for more returns the same rows.
	if w := f.session("/api/tokens/usage/history?days=0", sess); w.Code != http.StatusBadRequest {
		t.Errorf("days=0 = %d, want 400", w.Code)
	}
	if w := f.session("/api/tokens/usage/history?days=9999", sess); w.Code != http.StatusBadRequest {
		t.Errorf("days=9999 = %d, want 400", w.Code)
	}
	if w := f.session("/api/tokens/usage/history?days=1", sess); w.Code != http.StatusOK {
		t.Errorf("days=1 = %d, want 200", w.Code)
	}
}

// Retention is a sweep on the flush loop, and it has to cut by age, not by token, or a quiet token's history would outlive a busy one's.
func TestAPIUsageSweepCutsByAge(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "swept@test")
	rec := NewAPIUsageRecorder(f.auth)
	rec.Retention = 24 * time.Hour
	f.srv.APIUsage = rec
	tok := f.mint(t, sess, scopeWorkflowsRead)

	now := time.Now()
	rec.Record(tok.ID, "GET /api/v1/workflows", auth.APIUsageOK, now.Add(-48*time.Hour))
	rec.Record(tok.ID, "GET /api/v1/workflows", auth.APIUsageOK, now)
	if err := rec.Flush(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	rec.Sweep(context.Background(), now)

	rows, err := f.auth.APIUsageSince(context.Background(), uid, time.Time{})
	if err != nil {
		t.Fatalf("read after the sweep: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("%d rows survived a 24h retention, want 1: %+v", len(rows), rows)
	}
	if rows[0].BucketStart.Before(auth.APIUsageBucketStart(now.Add(-24 * time.Hour))) {
		t.Fatalf("the surviving row is %v, which is older than the window", rows[0].BucketStart)
	}
}
