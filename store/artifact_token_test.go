// One table for the artifact capability, driven over both implementations. Memory checks the
// expiry in Go after a map read and Postgres spells it as a WHERE clause, so they can drift, and
// the api suite runs on memory only. Every case here is a way a capability stops being valid.
package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// artifactTokenStore is the pair of seams the table needs: the capability itself, and a run to hang it off (Postgres has a foreign key, Memory does not).
type artifactTokenStore interface {
	ArtifactTokenStore
	CreateRun(r Run) (string, error)
}

// dump hands back everything the backend holds for these tokens, so one case can look for the plaintext wherever a backend might have put it.
func runArtifactTokenContract(t *testing.T, s artifactTokenStore, dump func() string) {
	t.Helper()
	const (
		owner  = "team-a"
		bucket = "artifacts"
		report = "runs/r1/report.html"
		logs   = "runs/r1/main.log"
	)
	live := time.Now().Add(15 * time.Minute)

	runID, err := s.CreateRun(Run{OwnerID: owner, Phase: "SUCCEEDED"})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	other, err := s.CreateRun(Run{OwnerID: owner, Phase: "SUCCEEDED"})
	if err != nil {
		t.Fatalf("CreateRun (second): %v", err)
	}

	reportToken, err := s.MintArtifactToken(owner, runID, bucket, report, live)
	if err != nil {
		t.Fatalf("MintArtifactToken: %v", err)
	}

	// Fatal, and first: every refusal below means something only if a live token opens what it names.
	t.Run("a live token names the one object it was minted for", func(t *testing.T) {
		got, err := s.ArtifactTokenByHash(HashToken(reportToken), time.Now())
		if err != nil {
			t.Fatalf("a token minted a moment ago = %v, want the artifact it names", err)
		}
		if got.OwnerID != owner || got.RunID != runID || got.Bucket != bucket || got.Key != report {
			t.Fatalf("resolved %+v, want owner %q run %q %s/%s", got, owner, runID, bucket, report)
		}
	})

	t.Run("a token for another artifact of the same run opens only that one", func(t *testing.T) {
		logsToken, err := s.MintArtifactToken(owner, runID, bucket, logs, live)
		if err != nil {
			t.Fatalf("MintArtifactToken: %v", err)
		}
		got, err := s.ArtifactTokenByHash(HashToken(logsToken), time.Now())
		if err != nil {
			t.Fatalf("resolve the second token: %v", err)
		}
		if got.Key != logs {
			t.Fatalf("the token minted for %s resolved to %s; a capability that answers for the run's "+
				"other artifacts is a capability for the run, which is what the object columns exist to stop", logs, got.Key)
		}
		again, err := s.ArtifactTokenByHash(HashToken(reportToken), time.Now())
		if err != nil || again.Key != report {
			t.Fatalf("after minting a second token on the same run the first resolved to %+v (%v), want %s; "+
				"one row per capability, never one per run", again, err, report)
		}
	})

	t.Run("a token for the same object on another run opens only that run", func(t *testing.T) {
		otherToken, err := s.MintArtifactToken(owner, other, bucket, report, live)
		if err != nil {
			t.Fatalf("MintArtifactToken: %v", err)
		}
		got, err := s.ArtifactTokenByHash(HashToken(otherToken), time.Now())
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if got.RunID != other {
			t.Fatalf("resolved run %q, want %q; the run is half of what the redeeming side loads, and "+
				"the wrong half sends it to another run's row", got.RunID, other)
		}
	})

	t.Run("an expired token is refused", func(t *testing.T) {
		dead, err := s.MintArtifactToken(owner, runID, bucket, report, time.Now().Add(-time.Second))
		if err != nil {
			t.Fatalf("MintArtifactToken: %v", err)
		}
		if _, err := s.ArtifactTokenByHash(HashToken(dead), time.Now()); !errors.Is(err, ErrNotFound) {
			t.Fatalf("a token past its expiry = %v, want ErrNotFound; a capability in a URL outlives the "+
				"tab it was opened in, through history and logs, and only this clause takes it back", err)
		}
	})

	t.Run("the expiry is read at the moment of the request, not at mint", func(t *testing.T) {
		if _, err := s.ArtifactTokenByHash(HashToken(reportToken), live.Add(time.Second)); !errors.Is(err, ErrNotFound) {
			t.Fatalf("a live token read after its expiry = %v, want ErrNotFound; a window checked only "+
				"when the row is written is not a window", err)
		}
	})

	t.Run("a token nobody minted is refused the same way", func(t *testing.T) {
		if _, err := s.ArtifactTokenByHash(HashToken("not-a-token-anyone-minted"), time.Now()); !errors.Is(err, ErrNotFound) {
			t.Fatalf("an unminted token = %v, want ErrNotFound", err)
		}
	})

	t.Run("the token is never stored, only its hash", func(t *testing.T) {
		held := dump()
		if strings.Contains(held, reportToken) {
			t.Fatalf("the store holds the token itself; a bearer credential is stored as its SHA-256 the "+
				"way sessions and enrollment tokens are, so a copy of this table is not a set of working URLs.\nheld: %s", held)
		}
		if !strings.Contains(held, HashToken(reportToken)) {
			t.Fatalf("the store holds neither the token nor its hash, so this case proves nothing.\nheld: %s", held)
		}
	})

	t.Run("prune takes the expired and leaves the live", func(t *testing.T) {
		stale, err := s.MintArtifactToken(owner, runID, bucket, logs, time.Now().Add(-time.Minute))
		if err != nil {
			t.Fatalf("MintArtifactToken: %v", err)
		}
		if err := s.PruneArtifactTokens(time.Now()); err != nil {
			t.Fatalf("PruneArtifactTokens: %v", err)
		}
		if strings.Contains(dump(), HashToken(stale)) {
			t.Fatal("prune left an expired token behind; nothing else bounds this table")
		}
		if _, err := s.ArtifactTokenByHash(HashToken(reportToken), time.Now()); err != nil {
			t.Fatalf("prune took a token still inside its window (%v); a sweep that does that closes the "+
				"viewer on whoever happens to be reading", err)
		}
	})
}

// The memory half of the table, in `go test ./store/...` with no tag.
func TestMemoryArtifactTokenContract(t *testing.T) {
	m := NewMemory()
	runArtifactTokenContract(t, m, func() string {
		m.mu.RLock()
		defer m.mu.RUnlock()
		var b strings.Builder
		for hash, tok := range m.artifactTokens {
			b.WriteString(hash + " " + tok.OwnerID + " " + tok.RunID + " " + tok.Bucket + " " + tok.Key + "\n")
		}
		return b.String()
	})
}
