// Package failopen reports a decision returned from inside an error-or-absence
// guard by a function with no error result to report the failure through. That
// function cannot say "I could not tell", so whatever it returns on that branch
// is what every caller reads as the answer. Which of the two legal answers is
// the permissive one is not in the AST and no pass can derive it, so each site
// is either fixed or carries a written verdict.
package failopen

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/analysis"
)

const Doc = `report an error or absence answered as a decision

Flags a return from inside an err != nil, err == nil, !ok or == "" guard, in a
function with no error result, where the guarded value came from a seam outside
this package. In an http handler, which returns nothing, it flags a store read's
failure answered below a 500 instead, whichever way round its guard is written.
Record a deliberate one with a //failopen:allow line.`

var Analyzer = &analysis.Analyzer{
	Name: "failopen",
	Doc:  Doc,
	Run:  run,
}

// //failopen:allow <func> open=<value> <adr>.md -- <reason>
var annotation = regexp.MustCompile(`^//failopen:allow\s+(\S+)\s+open=(\S+)\s+(0[0-9]{3}-[a-z0-9-]+\.md)\s+--\s+(\S.*)$`)

type allow struct {
	fn, open, reason string
	pos              token.Pos
	used             bool
}

func run(pass *analysis.Pass) (any, error) {
	local := localSeams(pass)
	for _, f := range pass.Files {
		allows := annotations(pass, f)
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			switch {
			case decides(fd):
				checkFunc(pass, fd, allows, local)
			default:
				if w := responseWriter(pass, fd); w != "" {
					checkHandler(pass, fd, w, allows, local)
				}
			}
		}
		for _, a := range allows {
			if !a.used {
				pass.Reportf(a.pos, "failopen: this allow sits on a line the pass does not flag, so it is recording a decision that is no longer here; delete it")
			}
		}
	}
	return nil, nil
}

// Keyed by the line the annotation governs, which is the one below it.
func annotations(pass *analysis.Pass, f *ast.File) map[int]*allow {
	out := map[int]*allow{}
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			if !strings.HasPrefix(c.Text, "//failopen:") {
				continue
			}
			line := pass.Fset.Position(c.Pos()).Line
			governed := nextLine(pass, c.Pos(), line)
			m := annotation.FindStringSubmatch(strings.TrimRight(c.Text, " \t"))
			if m == nil {
				pass.Reportf(governed, "failopen: an allow reads `//failopen:allow <func> open=<value> <adr>.md -- <reason>`; this one does not, so it suppresses nothing")
				continue
			}
			out[line+1] = &allow{fn: m[1], open: m[2], reason: m[4], pos: governed}
		}
	}
	return out
}

// The start of the line below the comment, which is the one it speaks for. An
// allow reported against itself points at prose; this points at the branch.
func nextLine(pass *analysis.Pass, pos token.Pos, line int) token.Pos {
	f := pass.Fset.File(pos)
	if f == nil || line+1 > f.LineCount() {
		return pos
	}
	return f.LineStart(line + 1)
}

// A function with an error result can say it could not tell, so it is not this
// shape. What is left decides when it answers a verdict or a lone identity: a
// bool last, or a single string, which is this codebase's "nobody".
func decides(fd *ast.FuncDecl) bool {
	if fd.Type.Results == nil || len(fd.Type.Results.List) == 0 {
		return false
	}
	var names []string
	for _, r := range fd.Type.Results.List {
		id, ok := r.Type.(*ast.Ident)
		if !ok {
			names = append(names, "")
			continue
		}
		if id.Name == "error" {
			return false
		}
		n := 1
		if len(r.Names) > 1 {
			n = len(r.Names)
		}
		for i := 0; i < n; i++ {
			names = append(names, id.Name)
		}
	}
	if names[len(names)-1] == "bool" {
		return true
	}
	return len(names) == 1 && names[0] == "string"
}

func checkFunc(pass *analysis.Pass, fd *ast.FuncDecl, allows map[int]*allow, local map[*types.Func]string) {
	origins := origins(pass, fd)
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		is, ok := n.(*ast.IfStmt)
		if !ok {
			return true
		}
		seam, kind := guard(pass, origins, local, is.Cond)
		if seam == "" {
			return true
		}
		for _, st := range is.Body.List {
			rs, ok := st.(*ast.ReturnStmt)
			if ok {
				report(pass, fd, rs, seam, kind, allows)
			}
		}
		return true
	})
}

func report(pass *analysis.Pass, fd *ast.FuncDecl, rs *ast.ReturnStmt, seam, kind string, allows map[int]*allow) {
	var vals []string
	for _, r := range rs.Results {
		vals = append(vals, types.ExprString(r))
	}
	answer := strings.Join(vals, ", ")
	if answer == "" {
		return
	}
	line := pass.Fset.Position(rs.Pos()).Line
	if a, ok := allows[line]; ok {
		a.used = true
		switch {
		case a.fn != fd.Name.Name:
			pass.Reportf(rs.Pos(), "failopen: the allow above names %s but sits in %s, so it was pasted from somewhere else", a.fn, fd.Name.Name)
		case !contains(vals, a.open):
			pass.Reportf(rs.Pos(), "failopen: the allow above says open=%s but the branch returns %s, so the value it vouches for is not the one here", a.open, answer)
		}
		return
	}
	pass.Reportf(rs.Pos(), "failopen: %s answers %s on a %s from %s, and has no error result to report the failure through; fix it or record the verdict with //failopen:allow %s open=%s <adr>.md -- <reason>",
		fd.Name.Name, answer, kind, seam, fd.Name.Name, vals[0])
}

func contains(vals []string, want string) bool {
	for _, v := range vals {
		if v == want {
			return true
		}
	}
	return false
}

// responseWriter names the http.ResponseWriter parameter, or "" for a function that
// takes none. A handler answers by writing a status, not by returning, so decides()
// never sees it: this is how the pass finds a store error folded into a refusal.
func responseWriter(pass *analysis.Pass, fd *ast.FuncDecl) string {
	if fd.Type.Params == nil {
		return ""
	}
	for _, p := range fd.Type.Params.List {
		named, ok := pass.TypesInfo.TypeOf(p.Type).(*types.Named)
		if !ok || named.Obj().Pkg() == nil || len(p.Names) == 0 {
			continue
		}
		if named.Obj().Pkg().Path() == "net/http" && named.Obj().Name() == "ResponseWriter" {
			return p.Names[0].Name
		}
	}
	return ""
}

// checkHandler flags a store read whose failure branch answers below a 500, which turns
// "we could not tell" into a refusal the caller reads as a verdict. The failure branch is
// the body of an err != nil guard, or what an err == nil guard leaves: its else, or the
// statements after a body that returns. A 5xx on that branch, or on an earlier guard over
// the same read, reports the outage, so a sub-500 answer beside it is the miss.
func checkHandler(pass *analysis.Pass, fd *ast.FuncDecl, w string, allows map[int]*allow, local map[*types.Func]string) {
	origins := origins(pass, fd)
	lists := stmtLists(fd.Body)
	var ifs []*ast.IfStmt
	elseOf := map[*ast.IfStmt]*ast.IfStmt{}
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if is, ok := n.(*ast.IfStmt); ok {
			ifs = append(ifs, is)
			if e, ok := is.Else.(*ast.IfStmt); ok {
				elseOf[e] = is
			}
		}
		return true
	})
	for _, is := range ifs {
		seam, failure := failureBranch(pass, origins, local, is, lists)
		if seam == "" || !readsIO(pass, origins, is.Cond) {
			continue
		}
		s, pos, ok := firstStatus(pass, w, failure)
		if !ok || s >= 500 {
			continue
		}
		if fivexx(pass, w, failure) || reportedBefore(pass, w, origins, is, lists, elseOf) {
			continue
		}
		reportHandler(pass, fd, pos, s, seam, "store error", allows)
	}
}

type siblings struct {
	list []ast.Stmt
	i    int
}

// stmtLists records where each if sits in the list that holds it, so a guard can see the statements around it.
func stmtLists(body *ast.BlockStmt) map[*ast.IfStmt]siblings {
	out := map[*ast.IfStmt]siblings{}
	ast.Inspect(body, func(n ast.Node) bool {
		var list []ast.Stmt
		switch b := n.(type) {
		case *ast.BlockStmt:
			list = b.List
		case *ast.CaseClause:
			list = b.Body
		case *ast.CommClause:
			list = b.Body
		}
		for i, st := range list {
			if is, ok := st.(*ast.IfStmt); ok {
				out[is] = siblings{list, i}
			}
		}
		return true
	})
	return out
}

// failureBranch is the seam behind a store-error guard and what runs when its read
// failed. A !ok or an empty string is a handler naming a miss, its job.
func failureBranch(pass *analysis.Pass, origins map[types.Object][]binding, local map[*types.Func]string, is *ast.IfStmt, lists map[*ast.IfStmt]siblings) (string, []ast.Stmt) {
	if seam, kind := guard(pass, origins, local, is.Cond); seam != "" {
		if kind != "store error" {
			return "", nil
		}
		return seam, is.Body.List
	}
	errs, seam := succeeded(pass, origins, local, is.Cond)
	if seam == "" {
		return "", nil
	}
	switch e := is.Else.(type) {
	case *ast.BlockStmt:
		return seam, e.List
	case *ast.IfStmt:
		return seam, []ast.Stmt{e}
	}
	sib, ok := lists[is]
	if !ok || !returns(is.Body) {
		return "", nil
	}
	// What runs after it, up to a return or the read's error being bound again.
	var after []ast.Stmt
	for _, st := range sib.list[sib.i+1:] {
		if rebinds(pass, st, errs) {
			break
		}
		after = append(after, st)
		if _, ok := st.(*ast.ReturnStmt); ok {
			break
		}
	}
	return seam, after
}

// succeeded is the seam behind an err == nil test on a store read, and the errors it tests.
func succeeded(pass *analysis.Pass, origins map[types.Object][]binding, local map[*types.Func]string, e ast.Expr) ([]types.Object, string) {
	if p, ok := e.(*ast.ParenExpr); ok {
		return succeeded(pass, origins, local, p.X)
	}
	x, ok := e.(*ast.BinaryExpr)
	if !ok || x.Op != token.EQL {
		return nil, ""
	}
	for _, pair := range [][2]ast.Expr{{x.X, x.Y}, {x.Y, x.X}} {
		if id, ok := pair[1].(*ast.Ident); ok && id.Name == "nil" && isError(pass.TypesInfo.TypeOf(pair[0])) {
			return errIdentsIn(pass, pair[0]), seam(pass, origins, local, pair[0])
		}
	}
	return nil, ""
}

func returns(b *ast.BlockStmt) bool {
	if len(b.List) == 0 {
		return false
	}
	_, ok := b.List[len(b.List)-1].(*ast.ReturnStmt)
	return ok
}

func rebinds(pass *analysis.Pass, st ast.Stmt, objs []types.Object) bool {
	as, ok := st.(*ast.AssignStmt)
	if !ok {
		return false
	}
	for _, l := range as.Lhs {
		id, ok := l.(*ast.Ident)
		if !ok {
			continue
		}
		for _, o := range objs {
			if pass.TypesInfo.ObjectOf(id) == o {
				return true
			}
		}
	}
	return false
}

// reportedBefore is true when an earlier guard over the same read, above this one or the
// if it is the else of, answers that read's failure with a 5xx. That is the failedToAsk shape.
func reportedBefore(pass *analysis.Pass, w string, origins map[types.Object][]binding, is *ast.IfStmt, lists map[*ast.IfStmt]siblings, elseOf map[*ast.IfStmt]*ast.IfStmt) bool {
	var earlier []*ast.IfStmt
	if p, ok := elseOf[is]; ok {
		earlier = append(earlier, p)
	}
	if sib, ok := lists[is]; ok {
		for _, st := range sib.list[:sib.i] {
			if p, ok := st.(*ast.IfStmt); ok {
				earlier = append(earlier, p)
			}
		}
	}
	for _, p := range earlier {
		if fivexx(pass, w, p.Body.List) && sameRead(pass, origins, p.Cond, is.Cond) {
			return true
		}
	}
	return false
}

// sameRead is true when both conditions test an error bound by the same call.
func sameRead(pass *analysis.Pass, origins map[types.Object][]binding, a, b ast.Expr) bool {
	for _, oa := range errIdentsIn(pass, a) {
		call := originAt(origins, oa, a.Pos())
		if call == nil {
			continue
		}
		for _, ob := range errIdentsIn(pass, b) {
			if oa == ob && originAt(origins, ob, b.Pos()) == call {
				return true
			}
		}
	}
	return false
}

// readsIO is true when an error the guard tests was bound by a call that takes a
// context or the request, or by a method on a store interface, which reads across the
// boundary whether or not it takes a context. A pure parse or validator is none of these,
// so its error is a bad input to refuse, not an outage to report.
func readsIO(pass *analysis.Pass, origins map[types.Object][]binding, cond ast.Expr) bool {
	for _, o := range errIdentsIn(pass, cond) {
		call := originAt(origins, o, cond.Pos())
		if call == nil {
			continue
		}
		if sig, ok := pass.TypesInfo.TypeOf(call.Fun).(*types.Signature); ok {
			for i := 0; i < sig.Params().Len(); i++ {
				if t := sig.Params().At(i).Type(); isContext(t) || isRequest(t) {
					return true
				}
			}
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && !isPackage(pass, sel.X, "") && foreign(pass, pass.TypesInfo.TypeOf(sel.X)) != "" {
			return true
		}
	}
	return false
}

func isContext(t types.Type) bool {
	named, ok := t.(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "context" && named.Obj().Name() == "Context"
}

func isRequest(t types.Type) bool {
	p, ok := t.(*types.Pointer)
	if !ok {
		return false
	}
	named, ok := p.Elem().(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "net/http" && named.Obj().Name() == "Request"
}

func isPackage(pass *analysis.Pass, e ast.Expr, path string) bool {
	id, ok := e.(*ast.Ident)
	if !ok {
		return false
	}
	pn, ok := pass.TypesInfo.Uses[id].(*types.PkgName)
	return ok && (path == "" || pn.Imported().Path() == path)
}

// errIdentsIn is every error-typed identifier the expression names, so a guard that
// hands the same error to a 5xx can be told from one that folds it.
func errIdentsIn(pass *analysis.Pass, e ast.Expr) []types.Object {
	var out []types.Object
	ast.Inspect(e, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && isError(pass.TypesInfo.TypeOf(id)) {
			if o := pass.TypesInfo.ObjectOf(id); o != nil {
				out = append(out, o)
			}
		}
		return true
	})
	return out
}

// firstStatus is the first HTTP status the statements write to w with a constant code.
func firstStatus(pass *analysis.Pass, w string, stmts []ast.Stmt) (int, token.Pos, bool) {
	var status int
	var pos token.Pos
	found := false
	for _, st := range stmts {
		ast.Inspect(st, func(n ast.Node) bool {
			if found {
				return false
			}
			if s, p, ok := statusOfCall(pass, w, n); ok {
				status, pos, found = s, p, true
			}
			return !found
		})
		if found {
			break
		}
	}
	return status, pos, found
}

// fivexx is true when the statements write a >= 500 status anywhere, which reports the outage.
func fivexx(pass *analysis.Pass, w string, stmts []ast.Stmt) bool {
	found := false
	for _, st := range stmts {
		ast.Inspect(st, func(n ast.Node) bool {
			if found {
				return false
			}
			if s, _, ok := statusOfCall(pass, w, n); ok && s >= 500 {
				found = true
			}
			return !found
		})
	}
	return found
}

// statusOfCall reads the HTTP status a single call writes to w, if it is one: writeError,
// writeJSON, w.WriteHeader, http.Error or http.NotFound.
func statusOfCall(pass *analysis.Pass, w string, n ast.Node) (int, token.Pos, bool) {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return 0, 0, false
	}
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		if (fun.Name == "writeError" || fun.Name == "writeJSON") && len(call.Args) >= 2 && isIdentNamed(call.Args[0], w) {
			if s, good := constStatus(pass, call.Args[1]); good {
				return s, call.Pos(), true
			}
		}
	case *ast.SelectorExpr:
		if fun.Sel.Name == "WriteHeader" && isIdentNamed(fun.X, w) && len(call.Args) == 1 {
			if s, good := constStatus(pass, call.Args[0]); good {
				return s, call.Pos(), true
			}
		}
		if isPackage(pass, fun.X, "net/http") && len(call.Args) >= 2 && isIdentNamed(call.Args[0], w) {
			switch fun.Sel.Name {
			case "Error":
				if len(call.Args) == 3 {
					if s, good := constStatus(pass, call.Args[2]); good {
						return s, call.Pos(), true
					}
				}
			case "NotFound":
				return 404, call.Pos(), true
			}
		}
	}
	return 0, 0, false
}

func isIdentNamed(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

func constStatus(pass *analysis.Pass, e ast.Expr) (int, bool) {
	tv, ok := pass.TypesInfo.Types[e]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.Int {
		return 0, false
	}
	n, ok := constant.Int64Val(tv.Value)
	return int(n), ok
}

func reportHandler(pass *analysis.Pass, fd *ast.FuncDecl, pos token.Pos, status int, seam, kind string, allows map[int]*allow) {
	answer := strconv.Itoa(status)
	line := pass.Fset.Position(pos).Line
	if a, ok := allows[line]; ok {
		a.used = true
		switch {
		case a.fn != fd.Name.Name:
			pass.Reportf(pos, "failopen: the allow above names %s but sits in %s, so it was pasted from somewhere else", a.fn, fd.Name.Name)
		case a.open != answer:
			pass.Reportf(pos, "failopen: the allow above says open=%s but the handler answers %s, so the value it vouches for is not the one here", a.open, answer)
		}
		return
	}
	pass.Reportf(pos, "failopen: %s answers %s on a %s from %s, and has no error result to report the failure through; fix it or record the verdict with //failopen:allow %s open=%s <adr>.md -- <reason>",
		fd.Name.Name, answer, kind, seam, fd.Name.Name, answer)
}

type binding struct {
	pos  token.Pos
	call *ast.CallExpr
}

// Every variable bound from a call, in order, because `on, err :=` beside an
// earlier `err` reuses the one object and only position tells the two apart.
func origins(pass *analysis.Pass, fd *ast.FuncDecl) map[types.Object][]binding {
	out := map[types.Object][]binding{}
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Rhs) != 1 {
			return true
		}
		call, ok := as.Rhs[0].(*ast.CallExpr)
		if !ok {
			return true
		}
		for _, l := range as.Lhs {
			if id, ok := l.(*ast.Ident); ok {
				if obj := pass.TypesInfo.ObjectOf(id); obj != nil {
					out[obj] = append(out[obj], binding{pos: id.Pos(), call: call})
				}
			}
		}
		return true
	})
	for _, bs := range out {
		sort.Slice(bs, func(i, j int) bool { return bs[i].pos < bs[j].pos })
	}
	return out
}

// The call that last bound this variable before the guard read it.
func originAt(origins map[types.Object][]binding, obj types.Object, at token.Pos) *ast.CallExpr {
	var found *ast.CallExpr
	for _, b := range origins[obj] {
		if b.pos < at {
			found = b.call
		}
	}
	return found
}

// The seam the condition tests, or "" where it tests something this package owns.
func guard(pass *analysis.Pass, origins map[types.Object][]binding, local map[*types.Func]string, e ast.Expr) (string, string) {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return guard(pass, origins, local, x.X)
	case *ast.BinaryExpr:
		if x.Op == token.LAND || x.Op == token.LOR {
			if s, k := guard(pass, origins, local, x.X); s != "" {
				return s, k
			}
			return guard(pass, origins, local, x.Y)
		}
		if x.Op != token.NEQ && x.Op != token.EQL {
			return "", ""
		}
		subj, kind := absence(pass, x)
		if subj == nil {
			return "", ""
		}
		return seam(pass, origins, local, subj), kind
	case *ast.UnaryExpr:
		// !ok, and only where ok came out of a call beside another value.
		if x.Op != token.NOT {
			return "", ""
		}
		id, ok := x.X.(*ast.Ident)
		if !ok || !isBool(pass.TypesInfo.TypeOf(x.X)) {
			return "", ""
		}
		call := originAt(origins, pass.TypesInfo.ObjectOf(id), id.Pos())
		if call == nil || countResults(pass, call) < 2 {
			return "", ""
		}
		return seam(pass, origins, local, id), "missing seam"
	}
	return "", ""
}

// The failure the condition asserts happened. `err == nil` is the branch success
// takes, so it is not one: verifyStepUpCode reaches its `return true` through one.
func absence(pass *analysis.Pass, x *ast.BinaryExpr) (ast.Expr, string) {
	for _, pair := range [][2]ast.Expr{{x.X, x.Y}, {x.Y, x.X}} {
		subj, lit := pair[0], pair[1]
		if id, ok := lit.(*ast.Ident); ok && id.Name == "nil" {
			if isError(pass.TypesInfo.TypeOf(subj)) {
				if x.Op == token.NEQ {
					return subj, "store error"
				}
				return nil, ""
			}
			if x.Op == token.EQL {
				return subj, "missing seam"
			}
			return nil, ""
		}
		if b, ok := lit.(*ast.BasicLit); ok && b.Kind == token.STRING && b.Value == `""` && x.Op == token.EQL {
			return subj, "empty identifier"
		}
	}
	return nil, ""
}

// The interface behind the expression, when it is declared outside this package
// and outside the standard library. A fault arrives across that boundary; an
// absent field on a struct is data, and registry.Matches reads 16 of those.
func seam(pass *analysis.Pass, origins map[types.Object][]binding, local map[*types.Func]string, e ast.Expr) string {
	if id, ok := e.(*ast.Ident); ok {
		if call := originAt(origins, pass.TypesInfo.ObjectOf(id), id.Pos()); call != nil {
			if s := fromCall(pass, local, call); s != "" {
				return s
			}
		}
	}
	return foreign(pass, pass.TypesInfo.TypeOf(e))
}

func fromCall(pass *analysis.Pass, local map[*types.Func]string, call *ast.CallExpr) string {
	// The receiver first: it is the thing being called through, and the results are its data.
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
		id, isIdent := sel.X.(*ast.Ident)
		_, isPkg := pass.TypesInfo.Uses[id].(*types.PkgName)
		if !isIdent || !isPkg {
			if s := foreign(pass, pass.TypesInfo.TypeOf(sel.X)); s != "" {
				return s
			}
		}
	}
	// An accessor hands back the seam rather than being one, as teamStore() does.
	if sig, ok := pass.TypesInfo.TypeOf(call.Fun).(*types.Signature); ok {
		for i := 0; i < sig.Results().Len(); i++ {
			if s := foreign(pass, sig.Results().At(i).Type()); s != "" {
				return s
			}
		}
	}
	// A local helper is a seam when its own body reaches one, however many hops.
	if fn, ok := callee(pass, call); ok {
		if s, ok := local[fn]; ok {
			return s
		}
	}
	return ""
}

func foreign(pass *analysis.Pass, t types.Type) string {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return ""
	}
	if !types.IsInterface(named) {
		return ""
	}
	path := named.Obj().Pkg().Path()
	if path == pass.Pkg.Path() || !strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
		return ""
	}
	return fmt.Sprintf("%s.%s", named.Obj().Pkg().Name(), named.Obj().Name())
}

func isError(t types.Type) bool {
	named, ok := t.(*types.Named)
	return ok && named.Obj().Pkg() == nil && named.Obj().Name() == "error"
}

func isBool(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Kind() == types.Bool
}

func countResults(pass *analysis.Pass, call *ast.CallExpr) int {
	sig, ok := pass.TypesInfo.TypeOf(call.Fun).(*types.Signature)
	if !ok {
		return 0
	}
	return sig.Results().Len()
}

func callee(pass *analysis.Pass, call *ast.CallExpr) (*types.Func, bool) {
	var id *ast.Ident
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		id = fun
	case *ast.SelectorExpr:
		id = fun.Sel
	default:
		return nil, false
	}
	fn, ok := pass.TypesInfo.Uses[id].(*types.Func)
	return fn, ok
}

// Functions of this package that reach a foreign seam, named by the seam they
// reach. Without this a fault that arrives through a local helper looks local,
// and clusterFullFor's disagreement with queue.hold is invisible.
func localSeams(pass *analysis.Pass) map[*types.Func]string {
	type body struct {
		fn *types.Func
		fd *ast.FuncDecl
	}
	var bodies []body
	for _, f := range pass.Files {
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
				if fn, ok := pass.TypesInfo.Defs[fd.Name].(*types.Func); ok {
					bodies = append(bodies, body{fn, fd})
				}
			}
		}
	}
	// By name, because a map hands back a different seam each run and so does file
	// order, and either churns the baseline on a gate nobody has touched.
	sort.Slice(bodies, func(i, j int) bool { return bodies[i].fn.FullName() < bodies[j].fn.FullName() })
	out := map[*types.Func]string{}
	for changed := true; changed; {
		changed = false
		for _, b := range bodies {
			if _, done := out[b.fn]; done {
				continue
			}
			if s := reaches(pass, out, b.fd); s != "" {
				out[b.fn] = s
				changed = true
			}
		}
	}
	return out
}

// The first foreign seam the body touches. A seam it reaches directly wins over
// one a helper reaches, so the answer does not depend on what resolved first.
func reaches(pass *analysis.Pass, known map[*types.Func]string, fd *ast.FuncDecl) string {
	if s := scan(pass, nil, fd); s != "" {
		return s
	}
	return scan(pass, known, fd)
}

func scan(pass *analysis.Pass, known map[*types.Func]string, fd *ast.FuncDecl) string {
	found := ""
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || found != "" {
			return found == ""
		}
		if s := fromCall(pass, known, call); s != "" {
			found = s
			return false
		}
		return true
	})
	return found
}
