package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteSQLMovesStepTimesWithTheRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backdate.sql")
	if err := writeSQL(path, []seeded{{Run: "r1", HoursAgo: 2}}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sql := string(b)
	for _, f := range []string{"startedAt", "finishedAt", "containerStartedAt", "podCreatedAt", "podScheduledAt"} {
		if !strings.Contains(sql, "'"+f+"', (n->>'"+f+"')::timestamptz - interval '120 minutes'") {
			t.Errorf("step %s is not moved back with its run:\n%s", f, sql)
		}
	}
}
