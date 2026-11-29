//go:build pg_integration

// What a per-node log read costs once the run is in a real Postgres. getNodeLogs on
// store.Memory cannot show that the handler loads the whole run to answer a question
// about one log pointer, and on Postgres the run's two biggest columns are toasted jsonb.
// Same fixture and sizes as api/fanout_scale_test.go, so the tables sit beside each
// other. No timing is asserted; what is asserted is that both stores answer the same
// bytes. Re-run:
//
//	go test -tags pg_integration ./api -run TestFanOutLogRead -v
package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/dagweave/dagweave/store"
	"github.com/jackc/pgx/v5"
)

// startPostgres opens a store on an empty database (migrations applied) and also
// returns its URL, which the EXPLAIN half needs a connection of its own for.
// Where that database comes from is internal/pgtest.
func startPostgres(t *testing.T) (*store.Postgres, string) {
	t.Helper()
	url := pgtest.Fresh(t)
	p, err := store.NewPostgres(context.Background(), url)
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(p.Close)
	return p, url
}

// fanOutFixture is one size seeded into both stores, so every table below reads the
// same rows and the container starts once.
type fanOutFixture struct {
	n        int
	memRun   store.Run
	pgRun    store.Run
	lastNode string
}

// TestFanOutLogReadOnPostgres times GET /api/runs/{id}/nodes/{nodeId}/logs on memory and
// on Postgres, asked for the last node so the pointer scan is the full one. Four tables:
// what the endpoint costs, what the row weighs, what the store call costs, and what
// Postgres builds for the client. The memory column is the control: a sample whose
// memory figures have drifted was taken while something else had the machine, so quote
// a run of its own, never one from make integration-test, where three other container
// suites run beside it.
func TestFanOutLogReadOnPostgres(t *testing.T) {
	pg, url := startPostgres(t)
	mem := store.NewMemory()

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect for the EXPLAIN half: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })

	fixtures := make([]fanOutFixture, 0, len(fanOutSizes))
	for _, n := range fanOutSizes {
		memRun, nodes := fanOutRun(t, mem, n)
		pgRun, _ := fanOutRun(t, pg, n)
		fixtures = append(fixtures, fanOutFixture{n: n, memRun: memRun, pgRun: pgRun, lastNode: nodes[len(nodes)-1].ID})
	}

	memSrv := httptest.NewServer((&Server{Store: store.NewMemory(), Runs: mem, Dispatcher: NewDispatcher()}).Handler())
	defer memSrv.Close()
	pgSrv := httptest.NewServer((&Server{Store: store.NewMemory(), Runs: pg, Dispatcher: NewDispatcher()}).Handler())
	defer pgSrv.Close()

	t.Log("nodes | GET one node's logs, memory | on postgres | postgres/memory | nodePhaseFor, whole run | narrowed")
	for _, f := range fixtures {
		memURL := memSrv.URL + "/api/runs/" + f.memRun.ID + "/nodes/" + f.lastNode + "/logs"
		pgURL := pgSrv.URL + "/api/runs/" + f.pgRun.ID + "/nodes/" + f.lastNode + "/logs"

		// A pointer names the node and not the run, so the two stores owe the same bytes.
		if got, want := logBody(t, pgURL), logBody(t, memURL); got != want {
			t.Fatalf("n=%d: postgres answered %s, memory answered %s", f.n, got, want)
		}
		narrowed := narrowedRun(t, pg, f)

		memMed, memLo, memHi := repeat(func() { getBytes(t, memURL) })
		pgMed, pgLo, pgHi := repeat(func() { getBytes(t, pgURL) })
		// What the Loki source adds on top of either: the node list unmarshalled to read one phase.
		phaseMed, _, _ := repeat(func() { nodePhaseFor(f.pgRun, f.lastNode) })
		narrowMed, _, _ := repeat(func() { nodePhaseFor(narrowed, f.lastNode) })
		t.Logf("%5d | %26s | %22s | %.1fx | %20s | %s",
			f.n, spread(memMed, memLo, memHi), spread(pgMed, pgLo, pgHi), float64(pgMed)/float64(memMed), ms(phaseMed), ms(narrowMed))
	}

	t.Log("nodes | nodes column | stored | logs column | stored | whole row stored")
	for _, f := range fixtures {
		var nodesStored, logsStored, rowStored int
		err := conn.QueryRow(ctx,
			`SELECT pg_column_size(nodes), pg_column_size(logs), pg_column_size(runs.*) FROM runs WHERE id = $1`,
			f.pgRun.ID).Scan(&nodesStored, &logsStored, &rowStored)
		if err != nil {
			t.Fatalf("n=%d: read the stored column sizes: %v", f.n, err)
		}
		t.Logf("%5d | %10d B | %6d B | %9d B | %6d B | %8d B",
			f.n, len(f.pgRun.Nodes), nodesStored, len(f.pgRun.Logs), logsStored, rowStored)
	}

	t.Log("nodes | GetRun, 33 columns | GetRunForNodeLogs | SELECT logs | SELECT the one pointer | SELECT phase")
	for _, f := range fixtures {
		getRunMed, getRunLo, getRunHi := repeat(func() {
			if _, err := pg.GetRun(f.pgRun.ID, ""); err != nil {
				t.Fatalf("GetRun: %v", err)
			}
		})
		// The same 33 columns, two of them cut to the node in the URL: the store call before and after.
		narrowMed, narrowLo, narrowHi := repeat(func() {
			if _, err := pg.GetRunForNodeLogs(f.pgRun.ID, "", f.lastNode); err != nil {
				t.Fatalf("GetRunForNodeLogs: %v", err)
			}
		})
		var raw []byte
		logsMed, logsLo, logsHi := repeat(func() {
			if err := conn.QueryRow(ctx, selectLogs, f.pgRun.ID, "").Scan(&raw); err != nil {
				t.Fatalf("SELECT logs: %v", err)
			}
		})
		var ref []byte
		refMed, refLo, refHi := repeat(func() {
			if err := conn.QueryRow(ctx, selectOnePointer, f.pgRun.ID, "", f.lastNode).Scan(&ref); err != nil {
				t.Fatalf("SELECT the one pointer: %v", err)
			}
		})
		if len(ref) == 0 {
			t.Fatalf("n=%d: the one-pointer projection found nothing for %s", f.n, f.lastNode)
		}
		var phase string
		phaseMed, _, _ := repeat(func() {
			if err := conn.QueryRow(ctx, `SELECT phase FROM runs WHERE id = $1 AND owner_id = $2`, f.pgRun.ID, "").Scan(&phase); err != nil {
				t.Fatalf("SELECT phase: %v", err)
			}
		})
		t.Logf("%5d | %22s | %22s | %19s | %20s | %s",
			f.n, spread(getRunMed, getRunLo, getRunHi), spread(narrowMed, narrowLo, narrowHi),
			spread(logsMed, logsLo, logsHi), spread(refMed, refLo, refHi), ms(phaseMed))
	}

	t.Log("nodes | postgres serialises, 33 columns | logs alone | the two lists whole | the two lists narrowed")
	for _, f := range fixtures {
		// * is the same 33 columns GetRun names, without a second copy of the list to drift.
		wide := serialised(t, conn, `SELECT * FROM runs WHERE id = $1 AND owner_id = $2`, f.pgRun.ID, "")
		logsOnly := serialised(t, conn, selectLogs, f.pgRun.ID, "")
		bothWhole := serialised(t, conn, selectWholeLists, f.pgRun.ID, "")
		bothNarrow := serialised(t, conn, selectNarrowedLists, f.pgRun.ID, "", f.lastNode)
		sameAsTheStore(t, conn, pg, f)
		t.Logf("%5d | %32s | %22s | %22s | %s", f.n, wide, logsOnly, bothWhole, bothNarrow)
	}
}

// sameAsTheStore holds the projection the table above weighs to the one the store
// actually runs, so a narrowing that changed shape is a failure here rather than a
// byte count that stopped describing the read.
func sameAsTheStore(t *testing.T, conn *pgx.Conn, pg *store.Postgres, f fanOutFixture) {
	t.Helper()
	var nodes, logs []byte
	if err := conn.QueryRow(context.Background(), selectNarrowedLists, f.pgRun.ID, "", f.lastNode).Scan(&nodes, &logs); err != nil {
		t.Fatalf("n=%d: the narrowed projection: %v", f.n, err)
	}
	run, err := pg.GetRunForNodeLogs(f.pgRun.ID, "", f.lastNode)
	if err != nil {
		t.Fatalf("n=%d: GetRunForNodeLogs: %v", f.n, err)
	}
	if string(nodes) != string(run.Nodes) || string(logs) != string(run.Logs) {
		t.Fatalf("n=%d: this file's copy of the narrowing answers %s / %s, the store answers %s / %s",
			f.n, nodes, logs, run.Nodes, run.Logs)
	}
}

// narrowedRun is the run the log endpoint loads. Both sources have to answer off it
// unchanged. A node list that arrives empty makes every node phaseless, which reads
// as a node that is not collecting.
func narrowedRun(t *testing.T, pg *store.Postgres, f fanOutFixture) store.Run {
	t.Helper()
	narrowed, err := pg.GetRunForNodeLogs(f.pgRun.ID, "", f.lastNode)
	if err != nil {
		t.Fatalf("n=%d: GetRunForNodeLogs: %v", f.n, err)
	}
	phase, want := nodePhaseFor(narrowed, f.lastNode), nodePhaseFor(f.pgRun, f.lastNode)
	if want == "" {
		t.Fatalf("n=%d: the fixture's last node has no phase on the whole run, so the comparison below proves nothing", f.n)
	}
	if phase != want {
		t.Fatalf("n=%d: the narrowed run reports node phase %q, the whole run reports %q; Loki reads this for the failed-only plan", f.n, phase, want)
	}
	if got, want := nodeIngesting(narrowed, f.lastNode), nodeIngesting(f.pgRun, f.lastNode); got != want {
		t.Fatalf("n=%d: the narrowed run says ingesting=%v, the whole run says %v; this is the collecting state the row re-polls on", f.n, got, want)
	}
	loc, wantLoc := logLocationFor(narrowed, f.lastNode), logLocationFor(f.pgRun, f.lastNode)
	if wantLoc == "" {
		t.Fatalf("n=%d: the fixture's last node has no log pointer on the whole run", f.n)
	}
	if loc != wantLoc {
		t.Fatalf("n=%d: the narrowed run points at %q, the whole run points at %q", f.n, loc, wantLoc)
	}
	return narrowed
}

// selectLogs is the read a log click would make if it stopped loading the node
// list: the pointer column on its own, without the fan-out beside it.
const selectLogs = `SELECT logs FROM runs WHERE id = $1 AND owner_id = $2`

// selectWholeLists and selectNarrowedLists are the two per-node columns as the log
// read could carry them whole and as GetRunForNodeLogs asks for them narrowed. Only
// these two columns differ, so what the pair weighs is what narrowing saves.
// store/run_columns.go builds the read itself; TestFanOutLogReadOnPostgres holds this
// copy of the projection to it.
const selectWholeLists = `SELECT nodes, logs FROM runs WHERE id = $1 AND owner_id = $2`

const selectNarrowedLists = `SELECT
	 jsonb_path_query_array(nodes, 'strict $[*] ? (@.id == $n)', jsonb_build_object('n', $3::text), true),
	 jsonb_path_query_array(logs, 'strict $[*] ? (@.nodeId == $n)', jsonb_build_object('n', $3::text), true)
	 FROM runs WHERE id = $1 AND owner_id = $2`

// selectOnePointer is the same question asked entirely in SQL, so what crosses the
// wire is one pointer rather than every pointer the run has.
const selectOnePointer = `SELECT (SELECT l FROM jsonb_array_elements(logs) l WHERE l->>'nodeId' = $3)
	 FROM runs WHERE id = $1 AND owner_id = $2`

// serialisedOutput matches the line Postgres 17 added: the bytes the server built for
// the client, which is where a toasted column's uncompressed size shows up.
var serialisedOutput = regexp.MustCompile(`output=([0-9]+)kB`)

// executionTime matches the plan's own total, which includes the serialisation
// above and stops at the socket, so the rest of a store call's cost is the wire
// and Go.
var executionTime = regexp.MustCompile(`Execution Time: ([0-9.]+) ms`)

// serialised runs sql under EXPLAIN (ANALYZE, BUFFERS, SERIALIZE BINARY) and
// reports what Postgres says it handed the client, and how long its own half of
// the read took.
func serialised(t *testing.T, conn *pgx.Conn, sql string, args ...any) string {
	t.Helper()
	rows, err := conn.Query(context.Background(),
		"EXPLAIN (ANALYZE, BUFFERS, SERIALIZE BINARY) "+sql, args...)
	if err != nil {
		t.Fatalf("EXPLAIN %s: %v", sql, err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan the plan: %v", err)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the plan: %v", err)
	}
	m := serialisedOutput.FindStringSubmatch(plan.String())
	if m == nil {
		t.Fatalf("no serialisation line in the plan for %s:\n%s", sql, plan.String())
	}
	kb, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("parse %q: %v", m[1], err)
	}
	e := executionTime.FindStringSubmatch(plan.String())
	if e == nil {
		t.Fatalf("no execution time in the plan for %s:\n%s", sql, plan.String())
	}
	return fmt.Sprintf("%d kB in %s ms", kb, e[1])
}

// logBody does one GET and returns the body, which is how the two stores are held
// to the same answer rather than to the same length.
func logBody(t *testing.T, url string) string {
	t.Helper()
	return strings.TrimSpace(string(getBody(t, url)))
}

// getBody is the same GET without the trim, for a table that weighs the response.
func getBody(t *testing.T, url string) []byte {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %s", url, resp.StatusCode, body)
	}
	return body
}

// TestFanOutRunDetailReadOnPostgres weighs the run detail read. The log read narrows
// to the node in the URL; this endpoint cannot, because the page draws every node and
// wants all of those bytes. What is left to ask about is the wire, so the response is
// weighed uncompressed and gzipped beside its own timing. Memory is the control, taken
// beside the reading.
func TestFanOutRunDetailReadOnPostgres(t *testing.T) {
	pg, url := startPostgres(t)
	mem := store.NewMemory()

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect for the EXPLAIN half: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })

	fixtures := make([]fanOutFixture, 0, len(fanOutSizes))
	for _, n := range fanOutSizes {
		memRun, nodes := fanOutRun(t, mem, n)
		pgRun, _ := fanOutRun(t, pg, n)
		fixtures = append(fixtures, fanOutFixture{n: n, memRun: memRun, pgRun: pgRun, lastNode: nodes[len(nodes)-1].ID})
	}

	memSrv := httptest.NewServer((&Server{Store: store.NewMemory(), Runs: mem, Dispatcher: NewDispatcher()}).Handler())
	defer memSrv.Close()
	pgSrv := httptest.NewServer((&Server{Store: store.NewMemory(), Runs: pg, Dispatcher: NewDispatcher()}).Handler())
	defer pgSrv.Close()

	t.Log("nodes | GET /api/runs/{id}, memory | on postgres | postgres/memory | response | gzipped | to gzip it")
	for _, f := range fixtures {
		memURL := memSrv.URL + "/api/runs/" + f.memRun.ID
		pgURL := pgSrv.URL + "/api/runs/" + f.pgRun.ID

		body, memBody := getBody(t, pgURL), getBody(t, memURL)
		if got, want := sameRun(t, body, f.pgRun.ID), sameRun(t, memBody, f.memRun.ID); got != want {
			t.Fatalf("n=%d: the two stores answer different runs, %d bytes against %d", f.n, len(got), len(want))
		}
		memMed, memLo, memHi := repeat(func() { getBytes(t, memURL) })
		pgMed, pgLo, pgHi := repeat(func() { getBytes(t, pgURL) })
		var gz int
		gzMed, _, _ := repeat(func() { gz = gzipped(t, body) })
		t.Logf("%5d | %26s | %22s | %.1fx | %9d B | %8d B | %s",
			f.n, spread(memMed, memLo, memHi), spread(pgMed, pgLo, pgHi),
			float64(pgMed)/float64(memMed), len(body), gz, ms(gzMed))
	}

	t.Log("nodes | GetRun, the whole row | postgres serialises the whole row")
	for _, f := range fixtures {
		getRunMed, getRunLo, getRunHi := repeat(func() {
			if _, err := pg.GetRun(f.pgRun.ID, ""); err != nil {
				t.Fatalf("GetRun: %v", err)
			}
		})
		// * is the same columns GetRun names, without a second copy of the list to drift.
		wide := serialised(t, conn, `SELECT * FROM runs WHERE id = $1 AND owner_id = $2`, f.pgRun.ID, "")
		t.Logf("%5d | %22s | %s", f.n, spread(getRunMed, getRunLo, getRunHi), wide)
	}
}

// sameRun is a run detail with the two values two separately seeded stores cannot
// match taken out: the run's own id, and everything from its createdAt on, where
// Postgres has rounded the timestamp to microseconds and memory still holds the
// nanoseconds. Everything before that, all n nodes and every log pointer, is held
// byte for byte, so a round trip that changed a node fails here.
//
// It cuts at the last createdAt, because a node carries startedAt and finishedAt of
// its own. createdAt is the run's alone today, and LastIndex stays right if a node
// ever gains one.
func sameRun(t *testing.T, body []byte, runID string) string {
	t.Helper()
	s := string(body)
	from, to := strings.Index(s, `"nodes":`), strings.LastIndex(s, `"createdAt":`)
	if from < 0 || to <= from {
		t.Fatalf("a run detail with no node list in it: %.200s", s)
	}
	return strings.ReplaceAll(s[:to], runID, "")
}

// gzipped is what a response would weigh compressed, at the level the run stream
// already compresses its frames at (api/run_events.go), so the two are comparable.
func gzipped(t *testing.T, body []byte) int {
	t.Helper()
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		t.Fatalf("gzip writer: %v", err)
	}
	if _, err := zw.Write(body); err != nil {
		t.Fatalf("gzip: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Len()
}

// statusFixture is one size seeded as a run a connector can report on: the patch
// matches on command_id, and the fanOutRun fixture carries none.
type statusFixture struct {
	n         int
	commandID string
	nodes     json.RawMessage
	memID     string
	pgID      string
}

const statusConnector = "conn-fanout"

// TestFanOutStatusWriteOnPostgres times a mid-flight status report. A connector
// reporting a fan-out re-sends every node, and the store writes the whole list as one
// jsonb parameter and returns the whole row back so the caller can publish it. Both
// are timed together, because together is what the connector waits on, and the same
// write returning the id alone is the column that separates them. Every report writes
// the same bytes.
func TestFanOutStatusWriteOnPostgres(t *testing.T) {
	pg, url := startPostgres(t)
	mem := store.NewMemory()

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect for the EXPLAIN half: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })

	fixtures := make([]statusFixture, 0, len(fanOutSizes))
	for _, n := range fanOutSizes {
		f := statusFixture{n: n, commandID: fmt.Sprintf("cmd-fanout-%d", n)}
		nodes, err := json.Marshal(fanOutNodes(n))
		if err != nil {
			t.Fatalf("marshal nodes: %v", err)
		}
		f.nodes = nodes
		logs, err := json.Marshal(fanOutLogRefs(fanOutNodes(n)))
		if err != nil {
			t.Fatalf("marshal logs: %v", err)
		}
		// Logs as well as nodes, because that is the row a real report patches, and the write returns all of it.
		seed := store.Run{
			ConnectorID: statusConnector,
			CommandID:   f.commandID,
			WorkflowID:  "wf-fanout",
			Phase:       "PENDING",
			Logs:        logs,
		}
		if f.memID, err = mem.CreateRun(seed); err != nil {
			t.Fatalf("seed memory: %v", err)
		}
		if f.pgID, err = pg.CreateRun(seed); err != nil {
			t.Fatalf("seed postgres: %v", err)
		}
		fixtures = append(fixtures, f)
	}

	t.Log("nodes | UpdateRunStatus, postgres | the same write returning the id alone | on memory | node list written | GetRun, for scale")
	for _, f := range fixtures {
		u := store.RunStatusUpdate{
			ConnectorID: statusConnector,
			CommandID:   f.commandID,
			Phase:       "RUNNING",
			Progress:    fmt.Sprintf("%d/%d", f.n/2, f.n),
			Nodes:       f.nodes,
		}
		// Both stores have to answer the same run, or the two columns are timing different work.
		memRun, err := mem.UpdateRunStatus(u)
		if err != nil {
			t.Fatalf("n=%d: memory UpdateRunStatus: %v", f.n, err)
		}
		pgRun, err := pg.UpdateRunStatus(u)
		if err != nil {
			t.Fatalf("n=%d: postgres UpdateRunStatus: %v", f.n, err)
		}
		if len(pgRun.Nodes) == 0 || pgRun.Phase != memRun.Phase {
			t.Fatalf("n=%d: postgres returned phase %q with %d bytes of nodes, memory returned %q with %d",
				f.n, pgRun.Phase, len(pgRun.Nodes), memRun.Phase, len(memRun.Nodes))
		}
		// Memory has nothing to write: it assigns the slice it was handed, so its column is a sanity check and not a ratio.
		memMed, _, _ := repeat(func() {
			if _, err := mem.UpdateRunStatus(u); err != nil {
				t.Fatalf("memory UpdateRunStatus: %v", err)
			}
		})
		pgMed, pgLo, pgHi := repeat(func() {
			if _, err := pg.UpdateRunStatus(u); err != nil {
				t.Fatalf("postgres UpdateRunStatus: %v", err)
			}
		})
		// The same write with nothing to read back, timed from Go rather than by EXPLAIN, so it sits beside the column before it.
		var wroteID string
		idMed, idLo, idHi := repeat(func() {
			if err := conn.QueryRow(ctx, statusWrite+"id", statusWriteArgs(f)...).Scan(&wroteID); err != nil {
				t.Fatalf("the write returning the id alone: %v", err)
			}
		})
		if wroteID != f.pgID {
			t.Fatalf("n=%d: this file's copy of the write patched %q, the fixture is %q", f.n, wroteID, f.pgID)
		}
		getMed, _, _ := repeat(func() {
			if _, err := pg.GetRun(f.pgID, ""); err != nil {
				t.Fatalf("GetRun: %v", err)
			}
		})
		t.Logf("%5d | %24s | %24s | %10s | %9d B | %s",
			f.n, spread(pgMed, pgLo, pgHi), spread(idMed, idLo, idHi),
			memMed.String(), len(f.nodes), ms(getMed))
	}

	t.Log("nodes | the write returning the whole row | returning the id alone")
	for _, f := range fixtures {
		whole := serialised(t, conn, statusWrite+"*", statusWriteArgs(f)...)
		idOnly := serialised(t, conn, statusWrite+"id", statusWriteArgs(f)...)
		t.Logf("%5d | %34s | %s", f.n, whole, idOnly)
	}
}

// statusWrite is the store's status write with its RETURNING clause left open, so
// the only thing separating the two columns above is what Postgres builds for the
// client once the write itself has already happened. The SET list is patchRun's,
// copy for copy, the way selectNarrowedLists holds a copy of the narrowed read.
const statusWrite = `UPDATE runs SET
	 phase = CASE WHEN $2 = '' THEN phase ELSE $2 END,
	 message = CASE WHEN $3 = '' THEN message ELSE $3 END,
	 progress = CASE WHEN $4 = '' THEN progress ELSE $4 END,
	 argo_uid = CASE WHEN $5 = '' THEN argo_uid ELSE $5 END,
	 argo_name = CASE WHEN $6 = '' THEN argo_name ELSE $6 END,
	 argo_namespace = CASE WHEN $7 = '' THEN argo_namespace ELSE $7 END,
	 argo_instance_id = CASE WHEN $8 = '' THEN argo_instance_id ELSE $8 END,
	 nodes = COALESCE($9::jsonb, nodes),
	 artifacts = COALESCE($10::jsonb, artifacts),
	 logs = COALESCE($11::jsonb, logs),
	 started_at = COALESCE($12::timestamptz, started_at),
	 finished_at = COALESCE($13::timestamptz, finished_at)
	 WHERE command_id = $1 AND owner_id = $14 AND connector_id = $15
	 RETURNING `

// statusWriteArgs is one mid-flight report as patchRun would bind it: phase,
// progress and the node list set, and every other column left holding its value.
func statusWriteArgs(f statusFixture) []any {
	return []any{
		f.commandID, "RUNNING", "", fmt.Sprintf("%d/%d", f.n/2, f.n),
		"", "", "", "",
		f.nodes, nil, nil, nil, nil,
		"", statusConnector,
	}
}
