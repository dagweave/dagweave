//go:build pg_integration

// What GET /api/node-types costs a caller who has proved nothing. The count is
// measured against a real Postgres holding real minted rows, because a saving that
// only appears on an empty database says nothing about a deployment. Both answers
// are held byte for byte, so a cheaper endpoint that stops naming a version
// somebody pinned fails. Re-run:
//
//	go test -tags pg_integration ./api -run TestNodeTypes -v
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
	"github.com/jackc/pgx/v5"
)

// countingPostgres is a real Postgres store that counts the round trips the
// node-types handler makes through it. Every method below issues exactly one
// pool.Query, so the count is queries and not an approximation of them.
type countingPostgres struct {
	*store.Postgres
	calls int
}

func (c *countingPostgres) ListVersions(ownerID, base string) ([]store.TemplateSummary, error) {
	c.calls++
	return c.Postgres.ListVersions(ownerID, base)
}

func (c *countingPostgres) ListVersionsForBases(ownerID string, bases []string) ([]store.TemplateSummary, error) {
	c.calls++
	return c.Postgres.ListVersionsForBases(ownerID, bases)
}

// nodeTypesPerBase is the unbatched read, spelled out per node type: the caller's
// own versions of a base. It is kept so the before column is executed rather than
// remembered, the way api/fanout_postgres_integration_test.go holds a copy of the
// projection it weighs.
func nodeTypesPerBase(t *testing.T, ts store.TemplateStore, owner string) []registry.NodeTypeInfo {
	t.Helper()
	types := registry.NodeTypes()
	for i := range types {
		versions, err := ts.ListVersions(owner, types[i].TypeID)
		if err != nil {
			continue
		}
		if len(versions) == 0 {
			continue
		}
		vs := make([]int, 0, len(versions))
		for _, v := range versions {
			vs = append(vs, v.Version)
		}
		types[i].TemplateVersions = vs
	}
	return types
}

// nodeTypesGET drives the mounted route and returns what it answered, with the
// cookie attached when there is one, so a signed-in caller and a stranger reach
// the endpoint the same way a browser does.
func nodeTypesGET(t *testing.T, srv *httptest.Server, session string) []registry.NodeTypeInfo {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/node-types", nil)
	if err != nil {
		t.Fatalf("build the request: %v", err)
	}
	if session != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/node-types: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/node-types = %d", resp.StatusCode)
	}
	var out []registry.NodeTypeInfo
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

// versionsOf reduces an answer to the part this change can move: which node types
// carry which minted WorkflowTemplate versions. Everything else on the row comes
// off the embedded registry and cannot differ between the two reads.
func versionsOf(types []registry.NodeTypeInfo) map[string][]int {
	out := map[string][]int{}
	for _, ty := range types {
		out[ty.TypeID] = ty.TemplateVersions
	}
	return out
}

// sameAnswer holds the two reads to the same node types, node type versions and
// minted WorkflowTemplate versions, so a cheaper endpoint that dropped a minted
// version fails here rather than showing up as an emptied history somebody
// notices in a month.
func sameAnswer(t *testing.T, state string, got, want []registry.NodeTypeInfo) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: the route answered %d node types, the per-base read answered %d", state, len(got), len(want))
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.TypeID != w.TypeID || g.Version != w.Version {
			t.Fatalf("%s: the route answered %s at v%s, the per-base read answered %s at v%s",
				state, g.TypeID, g.Version, w.TypeID, w.Version)
		}
		if len(g.TemplateVersions) != len(w.TemplateVersions) {
			t.Fatalf("%s: %s has minted versions %v through the route and %v per base", state, g.TypeID, g.TemplateVersions, w.TemplateVersions)
		}
		for j := range w.TemplateVersions {
			if g.TemplateVersions[j] != w.TemplateVersions[j] {
				t.Fatalf("%s: %s has minted versions %v through the route and %v per base", state, g.TypeID, g.TemplateVersions, w.TemplateVersions)
			}
		}
	}
}

// mintedBases is the fixture: what a deployment that has exported a bundle or two
// holds. The bases are real registry typeIds, because a base naming no
// node type is a row this endpoint would never ask about. git-checkout is the one
// the signed-in user never touches, so it is the base that proves GlobalOwner's
// rows do not reach them.
var mintedBases = map[string]int{"run-container": 2, "run-script": 1, "http-request": 3, "git-checkout": 2}

// mintedByTheUser is the same bases at different depths, so what a signed-in
// caller is answered can be told apart from what GlobalOwner holds.
var mintedByTheUser = map[string]int{"run-container": 5, "run-script": 4, "http-request": 6}

// mint writes one owner's versions through the same ResolveOrMint the registry
// compile path writes with.
func mint(t *testing.T, ts store.TemplateStore, owner string, counts map[string]int) {
	t.Helper()
	for base, n := range counts {
		for i := 1; i <= n; i++ {
			body, err := json.Marshal(map[string]any{"base": base, "n": i, "owner": owner})
			if err != nil {
				t.Fatalf("marshal a body: %v", err)
			}
			hash := owner + "-" + base + "-" + strconv.Itoa(i)
			if _, _, err := ts.ResolveOrMint(owner, base, hash, body, nil); err != nil {
				t.Fatalf("mint %s for %q: %v", base, owner, err)
			}
		}
	}
}

// nodeTypesState is one of the three ways this endpoint is served. owner is the
// id resolveOwner hands the store for that caller, which the before column has to
// be asked with for the two columns to be the same read.
type nodeTypesState struct {
	name    string
	srv     *httptest.Server
	session string
	owner   string
}

// TestNodeTypesQueryCountOnPostgres measures what one GET costs in queries against
// workflow_templates, in each of the three states the endpoint is served in, before
// and after.
//
// Auth off is the state at risk, because with auth off the empty owner id is not a
// stranger: it is store.GlobalOwner, where a quickstart's own minted rows live. A
// skip keyed on the empty string would empty the version picker on every quickstart
// and every browser run. The skip is keyed on auth instead: with auth on and no
// session there is no owner, so that state asks nothing.
func TestNodeTypesQueryCountOnPostgres(t *testing.T) {
	pg, url := startPostgres(t)

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect for the plans: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })

	as := auth.NewMemoryStore()
	seedUser(t, as, "picker@test", "correct-horse")
	u, err := as.UserByEmail(ctx, "picker@test")
	if err != nil {
		t.Fatalf("look the user up: %v", err)
	}
	sessions := auth.NewSessions(as, 0)
	session, err := sessions.Issue(ctx, u.ID)
	if err != nil {
		t.Fatalf("issue a session: %v", err)
	}

	// Both owners get rows: the auth-off box's own, and a signed-in user's.
	mint(t, pg, store.GlobalOwner, mintedBases)
	mint(t, pg, u.ID, mintedByTheUser)

	counter := &countingPostgres{Postgres: pg}
	authOff := httptest.NewServer((&Server{Store: store.NewMemory(), Templates: counter}).Handler())
	defer authOff.Close()
	authOn := httptest.NewServer((&Server{
		Store:     store.NewMemory(),
		Templates: counter,
		Auth:      &Auth{Sessions: sessions, Store: as},
	}).Handler())
	defer authOn.Close()

	states := []nodeTypesState{
		{"auth off, no session", authOff, "", store.GlobalOwner},
		{"auth on, with a session", authOn, session, u.ID},
	}

	t.Log("state | owner asked about | queries per GET, per base | through the route | node types carrying a minted version")
	for _, st := range states {
		counter.calls = 0
		want := nodeTypesPerBase(t, counter, st.owner)
		perBase := counter.calls

		counter.calls = 0
		got := nodeTypesGET(t, st.srv, st.session)
		batched := counter.calls

		sameAnswer(t, st.name, got, want)

		minted := 0
		for _, vs := range versionsOf(got) {
			if len(vs) > 1 {
				minted++
			}
		}
		who := "GlobalOwner"
		if st.owner != store.GlobalOwner {
			who = "the signed-in caller"
		}
		t.Logf("%24s | %20s | %25d | %18d | %d", st.name, who, perBase, batched, minted)

		if perBase != len(registry.NodeTypes()) {
			t.Errorf("%s: the per-base read cost %d queries, want one per registered node type (%d): the before column is not measuring the loop this replaced",
				st.name, perBase, len(registry.NodeTypes()))
		}
		if batched != 1 {
			t.Errorf("%s: one GET cost %d queries, want 1: a caller is paying per node type again",
				st.name, batched)
		}
	}

	// A saving taken out of the answer is the worse bug; these are GlobalOwner's rows.
	answered := versionsOf(nodeTypesGET(t, authOff, ""))
	for base, n := range mintedBases {
		if len(answered[base]) != n {
			t.Errorf("auth off: %s came back with versions %v, want the %d minted under GlobalOwner: this is the empty picker every quickstart would get from a skip keyed on the empty owner",
				base, answered[base], n)
		}
	}

	counter.calls = 0
	for base, vs := range versionsOf(nodeTypesGET(t, authOn, "")) {
		if len(vs) != 0 {
			t.Errorf("auth on, no session: %s came back with versions %v, want none: a stranger has no owner, and GlobalOwner's rows are not theirs", base, vs)
		}
	}
	if counter.calls != 0 {
		t.Errorf("auth on, no session: one GET cost %d queries, want 0", counter.calls)
	}

	reportWhatPostgresDoes(t, conn)
	theSignedInReader(t, pg, u.ID, session, authOn)
}

// sharedHit matches the buffer line of a plan, which is where a probe that only
// looks cheap from Go shows what it read.
var sharedHit = regexp.MustCompile(`shared hit=([0-9]+)`)

// planCost runs one query under EXPLAIN (ANALYZE, BUFFERS) and returns the buffers
// it touched and the milliseconds Postgres spent, so the two shapes are compared
// inside the server as well as in round trips.
//
// Buffers is the largest number in the plan body, not their sum. Every node reports
// what everything under it read, so summing counts the same page once per level,
// and a two-node plan would read as dearer than a one-node plan over the same rows.
// The planning block is cut for the same reason: those buffers are a catalog read
// paid once per statement shape per session, so they land on whichever query ran
// first rather than on the query that deserves them.
func planCost(t *testing.T, conn *pgx.Conn, sql string, args ...any) (int, float64) {
	t.Helper()
	rows, err := conn.Query(context.Background(), "EXPLAIN (ANALYZE, BUFFERS) "+sql, args...)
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
	body, _, _ := strings.Cut(plan.String(), "\nPlanning:")
	buffers := 0
	for _, m := range sharedHit.FindAllStringSubmatch(body, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("parse %q: %v", m[1], err)
		}
		if n > buffers {
			buffers = n
		}
	}
	e := executionTime.FindStringSubmatch(plan.String())
	if e == nil {
		t.Fatalf("no execution time in the plan for %s:\n%s", sql, plan.String())
	}
	ms, err := strconv.ParseFloat(e[1], 64)
	if err != nil {
		t.Fatalf("parse %q: %v", e[1], err)
	}
	return buffers, ms
}

// The two store reads, held here so the plans below weigh what the store runs
// rather than something like it. ownerExactSQL is what the endpoint runs.
const perBaseSQL = `SELECT name, base, version, content_hash, vetted, published FROM workflow_templates
	 WHERE owner_id = $1 AND base = $2 ORDER BY version`

const ownerExactSQL = `SELECT name, base, version, content_hash, vetted, published FROM workflow_templates
	 WHERE owner_id = $1 AND base = ANY($2) ORDER BY base, version`

// reportWhatPostgresDoes answers the question a round-trip count cannot: whether
// one query over fifteen bases is really one probe inside the server, or fifteen
// descents wearing one statement. Nothing is asserted: a plan shape is the
// planner's to choose, and a timing is not a gate.
func reportWhatPostgresDoes(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	bases := make([]string, 0, len(registry.NodeTypes()))
	for _, ty := range registry.NodeTypes() {
		bases = append(bases, ty.TypeID)
	}
	// Run twice, count the second: a shape's first run in a session carries its warm-up.
	cost := func(sql string, args ...any) (int, float64) {
		planCost(t, conn, sql, args...)
		return planCost(t, conn, sql, args...)
	}
	perBaseBuffers, perBaseMs := 0, 0.0
	for _, base := range bases {
		b, ms := cost(perBaseSQL, store.GlobalOwner, base)
		perBaseBuffers += b
		perBaseMs += ms
	}
	exactBuffers, exactMs := cost(ownerExactSQL, store.GlobalOwner, bases)
	t.Log("shape | queries | buffers | postgres time")
	t.Logf("%38s | %7d | %7d | %s", "one per node type", len(bases), perBaseBuffers, fmt.Sprintf("%.3f ms", perBaseMs))
	t.Logf("%38s | %7d | %7d | %s", "all bases at once, owner-exact", 1, exactBuffers, fmt.Sprintf("%.3f ms", exactMs))
}

// theSignedInReader asserts the middle state. GET /api/node-types is mounted with no
// session wrapper, so the handler must read the session itself; otherwise an
// authenticated caller resolves the same empty owner a stranger does and is
// answered GlobalOwner's versions instead of the ones minted under their own id.
// GlobalOwner's rows are not theirs, so git-checkout, which this user never minted,
// comes back empty.
func theSignedInReader(t *testing.T, pg *store.Postgres, userID, session string, authOn *httptest.Server) {
	t.Helper()
	bases := make([]string, 0, len(mintedBases))
	for base := range mintedBases {
		bases = append(bases, base)
	}
	sort.Strings(bases)
	own, err := pg.ListVersions(userID, "run-container")
	if err != nil {
		t.Fatalf("read the signed-in caller's own rows: %v", err)
	}
	if len(own) != mintedByTheUser["run-container"] {
		t.Fatalf("the fixture holds %d versions of run-container for this user, want %d", len(own), mintedByTheUser["run-container"])
	}
	answered := versionsOf(nodeTypesGET(t, authOn, session))
	t.Log("base | minted under the signed-in caller | GlobalOwner holds | what the route answers them")
	for _, base := range bases {
		mine := mintedByTheUser[base]
		t.Logf("%16s | %34d | %17d | %s", base, mine, mintedBases[base], fmt.Sprint(answered[base]))
		if len(answered[base]) != mine {
			t.Errorf("%s: the route answered %v, want the caller's own %d versions and none of GlobalOwner's %d",
				base, answered[base], mine, mintedBases[base])
		}
	}
	if len(answered["git-checkout"]) != 0 {
		t.Errorf("git-checkout came back as %v: a signed-in caller who minted none of a base was handed GlobalOwner's", answered["git-checkout"])
	}
	if len(answered["run-container"]) != mintedByTheUser["run-container"] {
		t.Errorf("run-container came back as %v, want the %d minted under this caller: this is the bug, a signed-in user handed the anonymous answer",
			answered["run-container"], mintedByTheUser["run-container"])
	}
}
