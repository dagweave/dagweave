//go:build pg_integration

package pgtest

import (
	"strings"
	"testing"
)

// The diagnostic has to survive the failure it is reporting on, so this pins that df
// really ran (its Use% figure is in the output) and that a container id docker cannot
// resolve leaves a note rather than panicking or emitting an empty block.
func TestContainerDiag(t *testing.T) {
	const cid = "dagweave-no-such-container"
	out := ContainerDiag(cid)
	disk, rest, ok := strings.Cut(out, "$ docker system df\n")
	if !ok {
		t.Fatalf("no docker system df section:\n%s", out)
	}
	if !strings.Contains(disk, "%") {
		t.Fatalf("no Use%% figure, so df never ran:\n%s", disk)
	}
	_, logs, ok := strings.Cut(rest, "$ docker logs --tail 40 "+cid+"\n")
	if !ok {
		t.Fatalf("no container logs section:\n%s", out)
	}
	if !strings.Contains(logs, "(docker failed:") {
		t.Fatalf("an unresolvable container id should leave a note, got:\n%q", logs)
	}
}

// One shared server carries every package's databases at once, so two callers
// must never pick the same name. Nothing here needs a database to exist.
func TestDatabaseNamesAreUniqueAndLegal(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		name := nextDatabaseName("fresh")
		if seen[name] {
			t.Fatalf("%s was handed out twice", name)
		}
		seen[name] = true
		if len(name) > 63 {
			t.Fatalf("%s is longer than Postgres allows an identifier to be", name)
		}
	}
	if got := nextDatabaseName("a-b c!"); !strings.HasSuffix(got, "_a_b_c_") {
		t.Fatalf("a label with punctuation in it has to survive as an identifier, got %q", got)
	}
}

// A DSN carries a password and a failure message goes to a log somebody else reads.
func TestRedactDropsTheCredential(t *testing.T) {
	got := redact("postgres://dagweave:hunter2@127.0.0.1:5432/dagweave?sslmode=disable")
	if strings.Contains(got, "hunter2") {
		t.Fatalf("the password survived redaction: %s", got)
	}
	if !strings.Contains(got, "127.0.0.1:5432") {
		t.Fatalf("the host is the useful half and it went missing: %s", got)
	}
}

// The env path has to reach the database it just created, not the one the
// address named. Getting this wrong shares one database between every caller.
func TestWithDatabaseRepointsTheDSN(t *testing.T) {
	got := withDatabase(t, "postgres://dagweave:dagweave@127.0.0.1:5432/dagweave?sslmode=disable", "dagweave_1_2")
	if !strings.Contains(got, "/dagweave_1_2?") {
		t.Fatalf("the DSN still points at the old database: %s", got)
	}
	if !strings.Contains(got, "sslmode=disable") {
		t.Fatalf("the query string was dropped, so connection options went with it: %s", got)
	}
}
