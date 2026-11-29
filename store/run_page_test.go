// One table for the run-listing page clamp and one for the three lists that go through it, driven
// over both implementations. The clamp is the only thing between `?limit=` on a query string and a
// LIMIT Postgres will honour, and every way it can be wrong is quiet: a limit that reaches the SQL
// unclamped selects as many rows as the caller typed, a zero that reaches it as LIMIT 0 empties
// every list, and a negative offset is an error in Postgres and a slice bound below zero in
// Memory. Nothing errors out, so row counts are the assertion.
package store

import (
	"fmt"
	"math"
	"slices"
	"testing"
	"time"
)

// pageFixtureRows is five rows more than the ceiling admits, so a page that comes back at the
// ceiling was clipped, not exhausted. A test asserting an expensive thing did not happen has to
// arrange something that would otherwise cause it.
const pageFixtureRows = maxRunPageSize + 5

// runRunPageWindow drives the clamp through every list that takes a page window from a caller.
// Memory slices a sorted Go slice and Postgres sends LIMIT/OFFSET to the server, so the two can
// disagree about a window neither of them rejects, and the api suite runs on memory only. Calling
// the clamp is also not the same fact as the clamp being right: a list that spells its own partial
// copy, with the default page size and the offset guard but no ceiling, passes every test of the
// clamp.
func runRunPageWindow(t *testing.T, s RunStore) {
	t.Helper()
	const owner, wf, conn = "alice", "wf-page", "conn-page"
	base := time.Date(2026, 8, 8, 9, 0, 0, 0, time.UTC)
	for i := 0; i < pageFixtureRows; i++ {
		at := base.Add(-time.Duration(i) * time.Second)
		if _, err := s.CreateRun(Run{OwnerID: owner, WorkflowID: wf, Phase: "SUCCEEDED", CreatedAt: at}); err != nil {
			t.Fatalf("CreateRun dispatched %d: %v", i, err)
		}
		adopted := Run{OwnerID: owner, ConnectorID: conn, ArgoUID: fmt.Sprintf("uid-%d", i), Adopted: true, Phase: "SUCCEEDED", CreatedAt: at}
		if _, err := s.CreateRun(adopted); err != nil {
			t.Fatalf("CreateRun adopted %d: %v", i, err)
		}
	}

	// Fatal and ahead of the subtests: on a table under the ceiling every case below passes with the ceiling deleted.
	all, err := s.ListRuns(owner)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(all) != 2*pageFixtureRows {
		t.Fatalf("the fixture holds %d rows, want %d; under the %d-row ceiling nothing here can tell a clipped page from an exhausted one",
			len(all), 2*pageFixtureRows, maxRunPageSize)
	}

	for _, list := range []struct {
		name string
		page func(limit, offset int) ([]Run, error)
	}{
		{"ListRunsPaged", func(l, o int) ([]Run, error) { return s.ListRunsPaged(owner, "", l, o, false, RunFilter{}) }},
		{"ListAdoptedRuns", func(l, o int) ([]Run, error) { return s.ListAdoptedRuns(owner, "", []string{conn}, l, o, RunFilter{}) }},
		{"ListRunsByWorkflow", func(l, o int) ([]Run, error) {
			return s.ListRunsByWorkflow(owner, wf, "", false, time.Time{}, l, o, nil)
		}},
	} {
		t.Run(list.name, func(t *testing.T) {
			page := func(t *testing.T, limit, offset int) []Run {
				t.Helper()
				got, err := list.page(limit, offset)
				if err != nil {
					t.Fatalf("%s(limit %d, offset %d): %v", list.name, limit, offset, err)
				}
				return got
			}

			for _, tc := range []struct {
				name          string
				limit, offset int
				want          int
				why           string
			}{
				{"a page the caller can have arrives whole", 25, 0, 25,
					"the browser asks for 25 a page, so a clamp tightened past that costs a legitimate reader rows nobody decided to withhold"},
				{"the ceiling itself is not clipped", maxRunPageSize, 0, maxRunPageSize,
					"clamping at the boundary rather than above it takes a row off the largest page anybody is allowed to ask for"},
				{"more than the ceiling is the ceiling", 1000, 0, maxRunPageSize,
					"this is the number off the query string, and unclamped it is what Postgres selects and what the api holds in one slice"},
				{"the largest int there is, is still the ceiling", math.MaxInt, 1, maxRunPageSize,
					"the window is offset+limit, so an uncapped MaxInt wraps past zero and the page becomes a negative bound rather than a big one"},
				{"an omitted limit is the default page", 0, 0, defaultRunPageSize,
					"a zero the clamp lets through is LIMIT 0, which reads as a tenant with no runs rather than as a broken page size"},
				{"a negative limit is the default page too", -1, 0, defaultRunPageSize,
					"?limit=-1 parses cleanly, so the handler passes it down and only the <= here separates it from LIMIT -1"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					if got := len(page(t, tc.limit, tc.offset)); got != tc.want {
						t.Fatalf("%s(limit %d, offset %d) returned %d rows, want %d; %s",
							list.name, tc.limit, tc.offset, got, tc.want, tc.why)
					}
				})
			}

			// A count cannot tell offset -1 from 0 apart from 1, so this one compares the rows.
			t.Run("a negative offset is the first page", func(t *testing.T) {
				first := runIDs(page(t, 3, 0))
				if got := runIDs(page(t, 3, -1)); !slices.Equal(got, first) {
					t.Fatalf("%s(limit 3, offset -1) returned %v, want the first page %v; OFFSET -1 is an error Postgres raises and a bound Memory slices past",
						list.name, got, first)
				}
			})
		})
	}
}

func runIDs(runs []Run) []string {
	out := make([]string, len(runs))
	for i, r := range runs {
		out[i] = r.ID
	}
	return out
}

// TestNormRunPage is the clamp on its own, which is where the branches are. The
// table above proves each list calls it; this one proves what it does when called.
func TestNormRunPage(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		limit, offset         int
		wantLimit, wantOffset int
		why                   string
	}{
		{"an omitted limit is the default page", 0, 0, defaultRunPageSize, 0,
			"the handlers pass 0 for a missing or unparseable ?limit, so this branch is what every ordinary request lands on"},
		{"a negative limit is the default page too", -1, 0, defaultRunPageSize, 0,
			"strconv.Atoi accepts -1 without complaint, so nothing upstream of here rejects it"},
		{"a limit under the ceiling is the caller's own", 25, 0, 25, 0,
			"the clamp is a bound, not a page size: a caller who asks for less gets less"},
		{"the ceiling itself passes through", maxRunPageSize, 0, maxRunPageSize, 0,
			"a > that becomes a >= costs the largest allowed page its last row and nothing says so"},
		{"one over the ceiling is the ceiling", maxRunPageSize + 1, 0, maxRunPageSize, 0,
			"the boundary is where an off-by-one lives, and either side of it has to answer 200"},
		{"a huge limit is the ceiling", 1_000_000, 0, maxRunPageSize, 0,
			"?limit=1000000 is one keystroke away in the browser's own URL bar and it must not become a million-row SELECT"},
		{"the largest int there is, is still the ceiling", math.MaxInt, 1, maxRunPageSize, 1,
			"Memory computes offset+limit on what came back, so an uncapped MaxInt overflows to a negative slice bound and panics the handler"},
		{"a negative offset is the first page", 50, -1, 50, 0,
			"OFFSET -1 is a Postgres error rather than a zero, and Memory slices from below the start of the list"},
		{"an offset the caller can have is left alone", 50, 5, 50, 5,
			"clamping a legitimate offset to 0 hands the caller page one again every time they ask for page two"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limit, offset := normRunPage(tc.limit, tc.offset)
			if limit != tc.wantLimit || offset != tc.wantOffset {
				t.Fatalf("normRunPage(%d, %d) = (%d, %d), want (%d, %d); %s",
					tc.limit, tc.offset, limit, offset, tc.wantLimit, tc.wantOffset, tc.why)
			}
		})
	}
}

// The memory half of the table, in `go test ./store/...` with no tag.
func TestMemoryRunPageWindow(t *testing.T) {
	runRunPageWindow(t, NewMemory())
}
