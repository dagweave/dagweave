package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// A namespace that refuses the submit is skipped for the next one, and the
// workflow runs as SELFTEST_SERVICE_ACCOUNT.
func TestSelftestSubmitsToTheNamespaceThatTakesIt(t *testing.T) {
	var decompiled string
	var submittedTo, saves []string
	var switchedTo string
	created := false
	clusterCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/login":
		case "/api/teams":
			_, _ = io.WriteString(w, `{"teams":[{"id":"own","name":"Ops's team"},{"id":"t1","name":"Acme"}]}`)
		case "/api/teams/switch":
			b, _ := io.ReadAll(r.Body)
			switchedTo = string(b)
		case "/api/decompile":
			b, _ := io.ReadAll(r.Body)
			decompiled = string(b)
			_, _ = io.WriteString(w, "{}")
		case "/api/workflows":
			if r.Method == http.MethodGet {
				if created {
					_, _ = io.WriteString(w, `[{"id":"other","name":"dagweave-selftest-copy"},{"id":"wf1","name":"dagweave-selftest"}]`)
				} else {
					_, _ = io.WriteString(w, `[]`)
				}
				return
			}
			created = true
			saves = append(saves, "POST")
			_, _ = io.WriteString(w, `{"id":"wf1"}`)
		case "/api/workflows/wf1":
			saves = append(saves, r.Method)
		case "/api/workflows/wf1/clusters":
			// The first look finds the connector not back yet after a server restart.
			if clusterCalls++; clusterCalls == 1 {
				_, _ = io.WriteString(w, `{"clusters":[{"connectorId":"c","argoInstanceId":"a","namespace":"argo","available":false}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"clusters":[
				{"connectorId":"c","argoInstanceId":"a","namespace":"down","available":false},
				{"connectorId":"c","argoInstanceId":"a","namespace":"status-only","available":true},
				{"connectorId":"c","argoInstanceId":"a","namespace":"argo","available":true}]}`)
		case "/api/workflows/wf1/run":
			var in struct{ Namespace string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			submittedTo = append(submittedTo, in.Namespace)
			if in.Namespace == "status-only" {
				http.Error(w, "executor: submit feature disabled", http.StatusConflict)
				return
			}
			_, _ = io.WriteString(w, `{"runId":"r1"}`)
		case "/api/runs/r1":
			_, _ = io.WriteString(w, `{"phase":"FAILED","message":"stop here"}`)
		}
	}))
	defer srv.Close()
	t.Setenv("SELFTEST_URL", srv.URL)
	t.Setenv("ADMIN_EMAIL", "admin@dagweave.com")
	t.Setenv("ADMIN_PASSWORD", "pw")
	t.Setenv("SELFTEST_SERVICE_ACCOUNT", "argo-workflow")

	out := captureStdout(t, func() { selftest() })
	if !strings.Contains(out, "ok   submit it") {
		t.Fatalf("submit did not pass:\n%s", out)
	}
	if clusterCalls != 2 {
		t.Errorf("looked for a cluster %d times, want it to look again when none was available", clusterCalls)
	}
	if strings.Join(submittedTo, ",") != "status-only,argo" {
		t.Errorf("submitted to %v, want status-only then argo", submittedTo)
	}
	if !strings.Contains(decompiled, "\n  serviceAccountName: argo-workflow\n  templates:") {
		t.Errorf("workflow does not run as the service account:\n%s", decompiled)
	}

	t.Setenv("SELFTEST_NAMESPACE", "status-only")
	submittedTo = nil
	out = captureStdout(t, func() { selftest() })
	if !strings.Contains(out, "FAIL submit it: namespace status-only") || len(submittedTo) != 1 {
		t.Errorf("with SELFTEST_NAMESPACE the selftest should try only that namespace, got %v:\n%s", submittedTo, out)
	}
	t.Setenv("SELFTEST_TEAM", "Acme")
	out = captureStdout(t, func() { selftest() })
	if !strings.Contains(out, "ok   switch to team Acme") || !strings.Contains(switchedTo, `"teamId":"t1"`) {
		t.Errorf("SELFTEST_TEAM should switch to team t1, sent %s:\n%s", switchedTo, out)
	}
	t.Setenv("SELFTEST_TEAM", "Nope")
	if out = captureStdout(t, func() { selftest() }); !strings.Contains(out, "FAIL switch to team Nope: admin@dagweave.com is not in a team called Nope; it is in Ops's team, Acme") {
		t.Errorf("an unknown team should fail naming the ones there are:\n%s", out)
	}
	t.Setenv("SELFTEST_TEAM", "")

	// Later runs save over the first one's workflow and none deletes it, so the list keeps one to run.
	if strings.Join(saves, ",") != "POST,PUT,PUT" {
		t.Errorf("saves were %v, want POST then a PUT for each later run", saves)
	}
}

func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	f()
	os.Stdout = old
	_ = w.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}
