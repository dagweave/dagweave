//go:build pg_integration

// The capability contract against a real Postgres. Memory checks the expiry in
// Go, so it cannot vouch for the WHERE clause, for the foreign key to runs, or
// for the columns existing at all. The cases live untagged in
// artifact_token_test.go, so Memory runs them too. Needs docker:
//
//	go test -tags pg_integration ./store/ -run TestPostgresArtifactToken -v
package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPostgresArtifactTokenContractIntegration(t *testing.T) {
	p := startPostgres(t)
	runArtifactTokenContract(t, p, func() string { return dumpArtifactTokens(t, p) })
}

// dumpArtifactTokens reads every column of the table as text, so the case looking for a leaked token looks everywhere a column could hide one.
func dumpArtifactTokens(t *testing.T, p *Postgres) string {
	t.Helper()
	rows, err := p.pool.Query(context.Background(),
		`SELECT token_hash, owner_id, run_id, s3_bucket, s3_key FROM artifact_tokens`)
	if err != nil {
		t.Fatalf("read artifact_tokens: %v", err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var hash, owner, run, bucket, key string
		if err := rows.Scan(&hash, &owner, &run, &bucket, &key); err != nil {
			t.Fatalf("scan artifact_tokens: %v", err)
		}
		b.WriteString(strings.Join([]string{hash, owner, run, bucket, key}, " ") + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read artifact_tokens: %v", err)
	}
	return b.String()
}

// A capability naming a run nobody can load is a stale answer waiting to be given, and the foreign key is the only thing that stops it being given.
func TestPostgresArtifactTokenDiesWithItsRunIntegration(t *testing.T) {
	p := startPostgres(t)
	runID, err := p.CreateRun(Run{OwnerID: "team-a", Phase: "SUCCEEDED"})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	token, err := p.MintArtifactToken("team-a", runID, "artifacts", "runs/r1/report.html", time.Now().Add(time.Minute))
	if err != nil {
		t.Fatalf("MintArtifactToken: %v", err)
	}
	if _, err := p.pool.Exec(context.Background(), `DELETE FROM runs WHERE id = $1`, runID); err != nil {
		t.Fatalf("delete the run: %v", err)
	}
	if held := dumpArtifactTokens(t, p); strings.Contains(held, HashToken(token)) {
		t.Fatalf("the capability outlived its run: %s", held)
	}
}
