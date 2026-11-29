// A handler test builds the context it wants, so it cannot prove the context
// arrives through the real mount. This test reads the mount out of the source and
// checks it against what each handler reads off the request context, instead of
// asserting it route by route.
package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// ctxLevel is how much of a session a request carries: nothing, the actor alone,
// or the actor plus the team and overlay that decide what they may touch.
type ctxLevel int

const (
	ctxNothing ctxLevel = iota
	ctxActor
	ctxTenant
)

func (l ctxLevel) String() string {
	switch l {
	case ctxActor:
		return "the actor"
	case ctxTenant:
		return "the actor, the active team and the impersonation overlay"
	}
	return "nothing"
}

// contextReads is the sweep list, each read against the least a mount has
// to have attached for it to answer with anything but a zero value.
//
// impersonationFromContext sits with the actor because recordAudit reads it to
// attribute a row, and the only mount that attaches an actor without an overlay
// is requireSuperadmin, which an impersonated session can never pass
// (TestImpersonateCannotTargetSuperadmin). authorize reads the same overlay to
// refuse a write, and that is a team-scoped read, so the refusal still applies.
var contextReads = map[string]ctxLevel{
	"userFromContext":          ctxActor,
	"impersonationFromContext": ctxActor,
	"activeTeamFromContext":    ctxTenant,
	"ownerID":                  ctxTenant,
	"resolveOwner":             ctxTenant,
	"authorize":                ctxTenant,
	"callerTeamIDs":            ctxTenant,
}

// mountAttaches is what each wrapper puts on the request, whether it is wrapped
// round the handler at the mount or called by the handler itself.
//
// protect is requireAuth whenever auth is on and the identity wrapper when it is
// off, where resolveOwner returning GlobalOwner is the single-tenant behaviour and
// needs no context.
var mountAttaches = map[string]ctxLevel{
	"protect":           ctxTenant,
	"requireAuth":       ctxTenant,
	"requireAPIToken":   ctxTenant,
	"guarded":           ctxTenant,
	"sessionRequest":    ctxTenant,
	"requireSuperadmin": ctxActor,
	// Attaches the user exactly as requireSuperadmin does.
	"requireInstanceAdmin": ctxActor,
}

// mountReadWaivers names each route that reads more than its mount attaches and
// why that is not this defect. The level is the most the waiver excuses, so a
// route that starts reading further up fails with the waiver still in place.
var mountReadWaivers = map[string]struct {
	level ctxLevel
	why   string
}{
	"GET /api/node-types": {ctxTenant, "ownerID is read here for its auth-off answer, the GlobalOwner sentinel; " +
		"with auth on the owner is overwritten from currentUser, which reads the cookie and not " +
		"the context"},
	"POST /api/v1/oidc/github/token": {ctxActor, "the actor is read only by recordAudit on a context the handler builds " +
		"itself, naming the token it has just minted; every refusal names its actor explicitly through auditEvent"},
}

// mountedRoute is one registration: the pattern as the mux will see it, what the
// wrappers attach, and the deepest context read the handler behind them reaches.
type mountedRoute struct {
	pattern string
	rx      *regexp.Regexp
	handler string
	attach  ctxLevel
	read    ctxLevel
	where   string
	// Whether the handler reaches an owner-scoped read of its parent, which is what
	// mounted_parent_resolve_test.go asks of a nested pattern.
	resolves bool
}

// TestEveryMountAttachesWhatItsHandlerReads checks every route on the browser mux
// for a handler that reads more of the session than the wrappers in front of it
// attached.
//
// The registrations are read out of api's own source, because the wrapper is the
// thing under test and a mux hands back patterns without it. The patterns are
// then matched against what productionConfigServer registers, so a walk that
// stopped seeing registrations fails here rather than clearing an empty surface.
func TestEveryMountAttachesWhatItsHandlerReads(t *testing.T) {
	routes := mountedRoutes(t)
	registered := registeredPatterns(t, productionConfigServer(t).browserMux())

	tenantReaders := 0
	for _, rt := range routes {
		if rt.read == ctxTenant {
			tenantReaders++
		}
	}
	// A classifier that stopped resolving reads would clear every route without failing.
	if tenantReaders < 80 {
		t.Fatalf("only %d of %d routes reach a team read: the call graph stopped resolving, and a clean run here means nothing", tenantReaders, len(routes))
	}

	matched := map[string]bool{}
	for _, p := range registered {
		hits := 0
		for _, rt := range routes {
			if !rt.rx.MatchString(p) {
				continue
			}
			hits++
			matched[rt.pattern] = true
			checkRoute(t, p, rt)
		}
		if hits == 0 {
			t.Errorf("%s is registered on browserMux and this guard never saw it: the source walk missed a registration, and everything behind it went unchecked", p)
		}
	}

	for _, rt := range routes {
		if !matched[rt.pattern] {
			t.Errorf("%s (%s) is registered in the source but productionConfigServer mounts nothing matching it: either a seam it needs is unset there, or the pattern is gone", rt.pattern, rt.where)
		}
	}

	for p := range mountReadWaivers {
		waived := false
		for _, rt := range routes {
			if rt.pattern == p {
				waived = true
			}
		}
		if !waived {
			t.Errorf("mountReadWaivers still names %q, which nothing mounts under that pattern any more", p)
		}
	}
}

// checkRoute is the whole rule: a handler may not read further into the session
// than the mount in front of it attached.
func checkRoute(t *testing.T, pattern string, rt mountedRoute) {
	t.Helper()
	w, waived := mountReadWaivers[rt.pattern]
	if rt.read <= rt.attach {
		if waived && rt.read <= w.level {
			t.Errorf("mountReadWaivers excuses %s, which no longer over-reads, so delete the entry: %s", rt.pattern, w.why)
		}
		return
	}
	if waived && rt.read <= w.level {
		return
	}
	t.Errorf("%s reads %s off the request context and its mount attaches %s: %s resolves a zero value there, "+
		"and a handler test that builds the context by hand agrees with production about everything except that (%s)",
		pattern, rt.read, rt.attach, rt.handler, rt.where)
}

// mountedRoutes reads every browserMux registration out of api's source: the
// pattern, the wrappers round it, and how deep the handler behind them reads.
func mountedRoutes(t *testing.T) []mountedRoute {
	t.Helper()
	fset := token.NewFileSet()
	funcs := map[string][]*ast.FuncDecl{}
	consts := map[string]ast.Expr{}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("reading the api package directory: %v", err)
	}
	parsed := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}
		parsed++
		collectDecls(f, funcs, consts)
	}
	if parsed == 0 {
		t.Fatal("no api sources parsed: this guard reads the mount out of the source next to it")
	}
	for _, seed := range []string{"browserMux", "resolveOwner", "authorize", "sessionRequest"} {
		if len(funcs[seed]) == 0 {
			t.Fatalf("api has no %s: this guard is keyed to names that have been renamed out from under it", seed)
		}
	}

	reads := levelsFrom(funcs, contextReads)
	selfAttach := levelsFrom(funcs, mountAttaches)
	var out []mountedRoute
	for _, mounter := range []string{"browserMux", "mountTokenAPI", "mountMCP"} {
		for _, fd := range funcs[mounter] {
			out = append(out, registrationsIn(fset, fd, consts, reads, selfAttach)...)
		}
	}
	out = append(out, v1TableRoutes(t, fset, funcs, reads)...)
	if len(out) == 0 {
		t.Fatal("no registrations found in the source: the walk is looking for the wrong shape and would clear whatever the mount does")
	}
	resolvers := reachesParentResolve(funcs)
	for i := range out {
		out[i].resolves = resolvers[out[i].handler]
	}
	sort.Slice(out, func(i, j int) bool { return out[i].pattern < out[j].pattern })
	return out
}

func collectDecls(f *ast.File, funcs map[string][]*ast.FuncDecl, consts map[string]ast.Expr) {
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Body != nil {
				funcs[d.Name.Name] = append(funcs[d.Name.Name], d)
			}
		case *ast.GenDecl:
			if d.Tok != token.CONST {
				continue
			}
			for _, sp := range d.Specs {
				vs, ok := sp.(*ast.ValueSpec)
				if !ok || len(vs.Names) != len(vs.Values) {
					continue
				}
				for i, n := range vs.Names {
					consts[n.Name] = vs.Values[i]
				}
			}
		}
	}
}

// levelsFrom answers, for every function in the package, the deepest level it
// reaches through any call. A handler that reads nothing itself still reads
// whatever the helper it hands the request to reads.
func levelsFrom(funcs map[string][]*ast.FuncDecl, seeds map[string]ctxLevel) map[string]ctxLevel {
	calls := map[string]map[string]bool{}
	level := map[string]ctxLevel{}
	for name, decls := range funcs {
		calls[name] = map[string]bool{}
		for _, fd := range decls {
			for c := range calleesOf(fd) {
				calls[name][c] = true
				if l := seeds[c]; l > level[name] {
					level[name] = l
				}
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for name := range calls {
			for c := range calls[name] {
				if level[c] > level[name] {
					level[name] = level[c]
					changed = true
				}
			}
		}
	}
	return level
}

// calleesOf is every name a function calls, method or plain, receiver ignored.
func calleesOf(n ast.Node) map[string]bool {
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
		}
		return true
	})
	return out
}

// registrationsIn pulls every mux.HandleFunc out of one mounting function.
func registrationsIn(fset *token.FileSet, fd *ast.FuncDecl, consts map[string]ast.Expr, reads, selfAttach map[string]ctxLevel) []mountedRoute {
	var out []mountedRoute
	ast.Inspect(fd, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "HandleFunc" || len(call.Args) != 2 {
			return true
		}
		pattern, resolved := resolvePattern(call.Args[0], consts)
		if !resolved {
			// The /api/v1 loop registers rt.method and rt.pattern; v1TableRoutes reads that table itself.
			return true
		}
		attach, handler := chainOf(call.Args[1])
		if l := selfAttach[handler]; l > attach {
			attach = l
		}
		out = append(out, mountedRoute{
			pattern: pattern,
			rx:      patternRegexp(pattern),
			handler: handler,
			attach:  attach,
			read:    reads[handler],
			where:   fset.Position(call.Pos()).String(),
		})
		return true
	})
	return out
}

// v1TableRoutes reads the public surface off v1Routes, which the mux registers in
// a loop through guarded: a bearer token, an active team and the scope check.
func v1TableRoutes(t *testing.T, fset *token.FileSet, funcs map[string][]*ast.FuncDecl, reads map[string]ctxLevel) []mountedRoute {
	t.Helper()
	var out []mountedRoute
	// v1Routes appends v1TeamRoutes, so both are the table.
	for _, fd := range append(funcs["v1Routes"], funcs["v1TeamRoutes"]...) {
		ast.Inspect(fd, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			id, ok := lit.Type.(*ast.Ident)
			if !ok || id.Name != "v1Route" || len(lit.Elts) < 4 {
				return true
			}
			method, ok := lit.Elts[0].(*ast.SelectorExpr)
			if !ok {
				return true
			}
			path, ok := stringOf(lit.Elts[1])
			if !ok {
				return true
			}
			_, handler := chainOf(lit.Elts[3])
			pattern := strings.ToUpper(strings.TrimPrefix(method.Sel.Name, "Method")) + " " + path
			out = append(out, mountedRoute{
				pattern: pattern,
				rx:      patternRegexp(pattern),
				handler: handler,
				attach:  ctxTenant,
				read:    reads[handler],
				where:   fset.Position(lit.Pos()).String(),
			})
			return true
		})
	}
	if len(out) == 0 {
		t.Fatal("v1Routes yielded no routes: the public surface would be checked by nothing")
	}
	return out
}

// chainOf reads a registration expression: the deepest thing its wrappers attach,
// and the handler underneath them.
func chainOf(e ast.Expr) (ctxLevel, string) {
	attach := ctxNothing
	handler := ""
	ast.Inspect(e, func(n ast.Node) bool {
		var name string
		switch n := n.(type) {
		case *ast.SelectorExpr:
			name = n.Sel.Name
		case *ast.Ident:
			name = n.Name
		default:
			return true
		}
		if l, ok := mountAttaches[name]; ok {
			if l > attach {
				attach = l
			}
			return true
		}
		if _, ok := n.(*ast.SelectorExpr); ok {
			handler = name
		}
		return true
	})
	return attach, handler
}

// resolvePattern spells out a registration's pattern, following string consts and
// leaving a loop variable as the one segment it stands for.
func resolvePattern(e ast.Expr, consts map[string]ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		return stringOf(e)
	case *ast.Ident:
		if v, ok := consts[e.Name]; ok {
			return resolvePattern(v, consts)
		}
		// A range variable over literal segments, which the mux spells out one pattern per value.
		return "\x00", true
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		l, ok := resolvePattern(e.X, consts)
		if !ok {
			return "", false
		}
		r, ok := resolvePattern(e.Y, consts)
		if !ok {
			return "", false
		}
		return l + r, true
	}
	return "", false
}

// patternRegexp turns a resolved pattern into a matcher, where the segment a loop
// variable stood for matches whatever the mux ended up registering.
func patternRegexp(pattern string) *regexp.Regexp {
	parts := strings.Split(pattern, "\x00")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	return regexp.MustCompile("^" + strings.Join(parts, "[^/ ]+") + "$")
}

func stringOf(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return s, true
}
