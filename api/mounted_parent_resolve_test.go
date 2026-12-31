// A sub-resource that queries by its parent's id and returns what comes back
// answers 200 and an empty list for a parent the caller may not see, where the
// parent's own route answers 404. An empty list is a fact about the parent and a
// 404 is a fact about the caller, so a script reading the list would take
// unreadable rows for none. Passing the parent id to authorize does not close it:
// ownerResolver.OwnerTeam resolves every type but repo to the caller's own team, so
// the owner-scoped store read is the only thing in the way.
// So the nesting is read off the mount, the way TestEveryMountAttachesWhatItsHandlerReads
// reads the wrappers, instead of one test per route.
package api

import (
	"go/ast"
	"strings"
	"testing"
)

// parentResolveReads names the reads that answer "is this parent this caller's".
// Each takes the parent's id and an owner and returns a not-found for a row that
// is missing or somebody else's, which is what a 404 on the sub-resource is made
// of. A helper that wraps one of these is reached through it, so only the bottom
// of each chain is named.
//
// A name here is a claim about a store method, not about a handler. Adding one
// that is not owner-scoped would clear every route that calls it, so the test
// below counts how many routes the set clears and fails if that collapses.
var parentResolveReads = map[string]bool{
	// Workflows. Qualified, because Get is also how a query string is read.
	"Store.Get":              true,
	"Store.SetLabels":        true,
	"Store.Update":           true,
	"Store.Delete":           true,
	"Templates.SetVetted":    true,
	"Templates.SetPublished": true,

	// Runs.
	"Runs.GetRun":            true,
	"Runs.GetRunForNodeLogs": true,
	"Runs.DeleteQueuedRun":   true,
	"requireMaySeeRun":       true,

	// Everything else with an id in a path.
	"Sources.GetSource":           true,
	"Connectors.GetConnectorByID": true,
	"Triggers.GetTrigger":         true,
	"GetDispatchScope":            true,
	"GetSASpec":                   true,
	"GetTeam":                     true,
	"SSOConnectionByTeam":         true,
	// A team's parent read is its membership: every roster, group, invite and SSO
	// route bottoms out here, and a non-member gets the same 404 a missing team does.
	"GetMembership": true,

	// The same reads again, wrapped so they also mint the authz.Object naming what
	// they read. Each is one of the calls above with the
	// object built from its result, so a route reaching one resolves its parent for
	// exactly the reason the bare read did.
	"store.OwnedWorkflow":       true,
	"store.OwnedRun":            true,
	"store.OwnedRunForNodeLogs": true,
	"store.OwnedTemplate":       true,
	"store.OwnedTeamTemplate":   true,
	"store.OwnedConnector":      true,
	"store.OwnedTrigger":        true,
	"store.OwnedSource":         true,
	"store.OwnedSASpec":         true,
}

// nestedRouteWaivers names each nested route that resolves no parent and why that
// is not this defect. An exception costs a sentence rather than being invisible,
// the way mountReadWaivers does it.
var nestedRouteWaivers = map[string]string{
	"DELETE /api/admin/organisations/{id}/sso": "superadmin only, so no organisation is hidden from the caller, and one with no connection is already a 404",
}

// minNestedRoutes is the floor under the walk. A classifier that stopped
// recognising nesting would clear the whole surface without failing.
const minNestedRoutes = 40

// TestEveryNestedRouteResolvesItsParent checks every registration whose wildcard
// is not its last segment for a handler that reaches an owner-scoped read of the
// thing that wildcard names.
//
// It reads the mount out of api's own source instead of driving requests, because
// the defect is a missing read and not a wrong answer to some particular id: a
// route that has never been given an id it may not see answers every test
// correctly and is still wrong.
func TestEveryNestedRouteResolvesItsParent(t *testing.T) {
	routes := mountedRoutes(t)

	nested := 0
	resolving := 0
	for _, rt := range routes {
		if !isNestedPattern(rt.pattern) {
			continue
		}
		nested++
		if rt.resolves {
			resolving++
		}
	}
	if nested < minNestedRoutes {
		t.Fatalf("only %d registrations read as nested, want at least %d: isNestedPattern stopped recognising the shape and a clean run here means nothing", nested, minNestedRoutes)
	}
	// A seed set that stopped resolving would waive the surface by clearing nobody, not by failing.
	if resolving < nested/2 {
		t.Fatalf("only %d of %d nested routes reach a parent read: parentResolveReads is keyed to names that have been renamed out from under it", resolving, nested)
	}

	for _, rt := range routes {
		if !isNestedPattern(rt.pattern) {
			continue
		}
		why, waived := nestedRouteWaivers[rt.pattern]
		if rt.resolves {
			if waived {
				t.Errorf("nestedRouteWaivers excuses %s, which now resolves its parent, so delete the entry: %s", rt.pattern, why)
			}
			continue
		}
		if waived {
			continue
		}
		t.Errorf("%s queries by %s and never resolves it, so a parent this caller may not see comes back 200 with whatever the query found, "+
			"where the parent's own route answers 404 (%s at %s)",
			readablePattern(rt.pattern), parentWildcard(rt.pattern), rt.handler, rt.where)
	}

	for p := range nestedRouteWaivers {
		listed := false
		for _, rt := range routes {
			if rt.pattern == p {
				listed = true
			}
		}
		if !listed {
			t.Errorf("nestedRouteWaivers still names %q, which nothing mounts under that pattern any more", p)
		}
	}
}

// isNestedPattern says whether a pattern names something under a wildcard: the
// first wildcard segment is not the last one. A wildcard in the final position is
// the resource itself, and its own handler is what has to refuse.
func isNestedPattern(pattern string) bool {
	i := firstWildcard(pattern)
	segs := pathSegments(pattern)
	return i >= 0 && i < len(segs)-1
}

// parentWildcard is the segment a nested route hangs off, for the failure message.
func parentWildcard(pattern string) string {
	segs := pathSegments(pattern)
	if i := firstWildcard(pattern); i >= 0 {
		return segs[i]
	}
	return ""
}

func firstWildcard(pattern string) int {
	for i, s := range pathSegments(pattern) {
		if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
			return i
		}
	}
	return -1
}

// readablePattern spells the NUL resolvePattern leaves where a loop variable
// stood, so a failure names a route somebody can go and find.
func readablePattern(pattern string) string {
	return strings.ReplaceAll(pattern, "\x00", "{type}")
}

// pathSegments splits the path half of a "METHOD /path" pattern.
func pathSegments(pattern string) []string {
	path := pattern
	if _, rest, ok := strings.Cut(pattern, " "); ok {
		path = rest
	}
	return strings.Split(strings.Trim(path, "/"), "/")
}

// refusalWriters are the ways a handler turns a store's not-found into a status.
// A function that reads a parent and calls none of them, and returns no error
// either, has swallowed the answer and resolved nothing.
var refusalWriters = map[string]bool{
	"writeSentinelErr": true,
	"writeAuthzErr":    true,
	"writeGateErr":     true,
	"writeError":       true,
	"http.NotFound":    true,
}

// reachesParentResolve answers, for every function in the package, whether it can
// reach a parent resolve through any call. It is the same fixpoint levelsFrom
// runs, over a set rather than a level, with one extra condition: reading the
// parent is not resolving it unless the miss can leave the function.
//
// Counting the call alone is not enough: needsOf in api/placement.go reads the
// workflow through the same Store.Get dispatch uses and returns an empty runNeeds
// on the error, so the read happens, the caller learns nothing, and GET
// /api/workflows/{id}/clusters would answer 200 with the caller's own connector
// list for a workflow id that never existed.
func reachesParentResolve(funcs map[string][]*ast.FuncDecl) map[string]bool {
	calls := map[string]map[string]bool{}
	hit := map[string]bool{}
	for name, decls := range funcs {
		calls[name] = map[string]bool{}
		reads, refuses := false, false
		for _, fd := range decls {
			for c := range calleesOf(fd) {
				calls[name][c] = true
			}
			for c := range callTokensOf(fd) {
				if parentResolveReads[c] {
					reads = true
				}
				if refusalWriters[c] {
					refuses = true
				}
			}
			if returnsError(fd) {
				refuses = true
			}
		}
		hit[name] = reads && refuses
	}
	for changed := true; changed; {
		changed = false
		for name := range calls {
			if hit[name] {
				continue
			}
			for c := range calls[name] {
				if hit[c] {
					hit[name] = true
					changed = true
					break
				}
			}
		}
	}
	return hit
}

// callTokensOf is every call in a function, spelled both bare and qualified by the
// selector in front of it. The qualified form is what a store read needs: Get is
// also how a query string is read, and matching it bare would clear every route in
// the package.
func callTokensOf(n ast.Node) map[string]bool {
	out := map[string]bool{}
	ast.Inspect(n, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.Ident:
			out[fun.Name] = true
		case *ast.SelectorExpr:
			out[fun.Sel.Name] = true
			if inner, ok := fun.X.(*ast.SelectorExpr); ok {
				out[inner.Sel.Name+"."+fun.Sel.Name] = true
			}
			if inner, ok := fun.X.(*ast.Ident); ok {
				out[inner.Name+"."+fun.Sel.Name] = true
			}
		}
		return true
	})
	return out
}

// returnsError says whether a miss can leave this function by its signature.
func returnsError(fd *ast.FuncDecl) bool {
	if fd.Type.Results == nil {
		return false
	}
	for _, f := range fd.Type.Results.List {
		if id, ok := f.Type.(*ast.Ident); ok && id.Name == "error" {
			return true
		}
	}
	return false
}
