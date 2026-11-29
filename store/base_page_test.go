// One table for the base-listing page clamp and one for the two stores that go through it. GET
// /api/templates hands ?limit= straight to ListBasesPaged, so the clamp is the only thing between
// a query string and the LIMIT Postgres honours. Every failure is quiet: an unclamped limit
// selects as many rows as the caller typed, a zero arrives as LIMIT 0 and empties the workspace,
// and a negative offset errors in Postgres and slices below zero in Memory. Row counts are the
// assertion and every want is a literal, because a case written against maxBasePageSize moves with
// a changed ceiling.
package store

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"testing"
)

// basePageFixtureRows is five more than the ceiling admits, so a page that comes back at 500 was
// clipped, not exhausted. It is a literal because maxBasePageSize + 5 would shrink the fixture
// under exactly the mutation it is meant to catch.
const basePageFixtureRows = 505

// runBasePageWindow drives the clamp through the one list that takes a base page
// window from a caller, over both stores. Memory slices a sorted Go slice and
// Postgres sends LIMIT/OFFSET to the server, so the two can disagree about a window
// neither of them rejects, and the api suite runs on memory only.
func runBasePageWindow(t *testing.T, s TemplateStore) {
	t.Helper()
	const owner = "alice"
	for i := 0; i < basePageFixtureRows; i++ {
		base := fmt.Sprintf("base-%03d", i)
		if _, _, err := s.ResolveOrMint(owner, base, "h-"+base, json.RawMessage(`{}`), nil); err != nil {
			t.Fatalf("ResolveOrMint %s: %v", base, err)
		}
	}

	// Fatal and ahead of the subtests: on a table under the ceiling every case below passes with the ceiling deleted.
	all, err := s.ListBases(owner)
	if err != nil {
		t.Fatalf("ListBases: %v", err)
	}
	if len(all) != basePageFixtureRows {
		t.Fatalf("the fixture holds %d bases, want %d; under the 500-row ceiling nothing here can tell a clipped page from an exhausted one",
			len(all), basePageFixtureRows)
	}

	page := func(t *testing.T, limit, offset int) []string {
		t.Helper()
		got, err := s.ListBasesPaged(owner, limit, offset)
		if err != nil {
			t.Fatalf("ListBasesPaged(limit %d, offset %d): %v", limit, offset, err)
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
			"the clamp is a bound and not a page size, so a ceiling tightened past 25 costs a legitimate reader rows nobody decided to withhold"},
		{"the ceiling itself is not clipped", 500, 0, 500,
			"clamping at the boundary rather than above it takes a row off the largest page anybody is allowed to ask for"},
		{"more than the ceiling is the ceiling", 1000, 0, 500,
			"this is the number off the query string, and unclamped it is what Postgres selects and what the api holds in one slice"},
		{"the largest int there is, is still the ceiling", math.MaxInt, 1, 500,
			"the window is offset+limit, so an uncapped MaxInt wraps past zero and the page becomes a negative bound rather than a big one"},
		{"an omitted limit is the default page", 0, 0, 100,
			"the handler passes atoiOr(q.Get(\"limit\"), 0), so this branch is what every ordinary workspace load lands on"},
		{"a negative limit is the default page too", -1, 0, 100,
			"?limit=-1 parses cleanly, so nothing but the <= here stands between it and LIMIT -1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := len(page(t, tc.limit, tc.offset)); got != tc.want {
				t.Fatalf("ListBasesPaged(limit %d, offset %d) returned %d bases, want %d; %s",
					tc.limit, tc.offset, got, tc.want, tc.why)
			}
		})
	}

	// Counts cannot see where the window sits, and Postgres has no other test that says.
	t.Run("an offset moves the window along the sorted list", func(t *testing.T) {
		if got := page(t, 2, 2); !slices.Equal(got, all[2:4]) {
			t.Fatalf("ListBasesPaged(limit 2, offset 2) returned %v, want %v; an offset the store drops hands the caller page one again every time they ask for page two",
				got, all[2:4])
		}
	})

	// A count cannot tell an offset of -1 from one of 0, so this one compares the names.
	t.Run("a negative offset is the first page", func(t *testing.T) {
		first := page(t, 3, 0)
		if got := page(t, 3, -1); !slices.Equal(got, first) {
			t.Fatalf("ListBasesPaged(limit 3, offset -1) returned %v, want the first page %v; OFFSET -1 is an error Postgres raises and a bound Memory slices past",
				got, first)
		}
	})
}

// TestNormBasePage is the clamp on its own, which is where the branches are. The
// table above proves both stores call it; this one proves what it does when called.
func TestNormBasePage(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		limit, offset         int
		wantLimit, wantOffset int
		why                   string
	}{
		{"an omitted limit is the default page", 0, 0, 100, 0,
			"the handler passes 0 for a missing or unparseable ?limit, so this branch is what every ordinary request lands on"},
		{"a negative limit is the default page too", -1, 0, 100, 0,
			"strconv.Atoi accepts -1 without complaint, so nothing upstream of here rejects it"},
		{"a limit under the ceiling is the caller's own", 25, 0, 25, 0,
			"the clamp is a bound, not a page size: a caller who asks for less gets less"},
		{"the ceiling itself passes through", 500, 0, 500, 0,
			"a > that becomes a >= costs the largest allowed page its last row and nothing says so"},
		{"one over the ceiling is the ceiling", 501, 0, 500, 0,
			"the boundary is where an off-by-one lives, and either side of it has to answer 500"},
		{"a huge limit is the ceiling", 1_000_000, 0, 500, 0,
			"?limit=1000000 is one keystroke away in the browser's own URL bar and it must not become a million-row SELECT"},
		{"the largest int there is, is still the ceiling", math.MaxInt, 1, 500, 1,
			"Memory computes offset+limit on what came back, so an uncapped MaxInt overflows to a negative slice bound and panics the handler"},
		{"a negative offset is the first page", 50, -1, 50, 0,
			"OFFSET -1 is a Postgres error rather than a zero, and Memory slices from below the start of the list"},
		{"an offset the caller can have is left alone", 50, 5, 50, 5,
			"clamping a legitimate offset to 0 hands the caller page one again every time they ask for page two"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limit, offset := normBasePage(tc.limit, tc.offset)
			if limit != tc.wantLimit || offset != tc.wantOffset {
				t.Fatalf("normBasePage(%d, %d) = (%d, %d), want (%d, %d); %s",
					tc.limit, tc.offset, limit, offset, tc.wantLimit, tc.wantOffset, tc.why)
			}
		})
	}
}

// The memory half of the window table, in `go test ./store/...` with no tag.
func TestMemoryBasePageWindow(t *testing.T) {
	runBasePageWindow(t, NewMemory())
}
