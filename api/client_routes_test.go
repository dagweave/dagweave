// Every /api/ path web/src can build has to be one of api/server.go's routes, under the method
// the client sends. The api suite calls its handlers directly, so a renamed segment or a moved
// verb is a 404 nothing in Go can see, and the dispatch-scope routes are not mounted under the
// Playwright config at all. The paths, methods and wrapper defaults all come off disk and go
// at the real Handler(), so an edit to either side moves the answer. 405 is the one code the
// mux answers before a handler runs, so it tells a moved verb from a refusal's own 404.
package api

import (
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const clientSrcDir = "../web/src"

// A segment no route spells out, so a drifted path cannot match one by luck.
const clientPathProbe = "probe1"

// A reformat that defeated the scan would find nothing and pass, so the count is pinned.
const clientPathFloor = 80

// Paths the client builds that resolve to nothing, each for a reason that is not drift.
var clientPathWaivers = map[string]string{
	"/api/" + clientPathProbe + "/" + clientPathProbe + "/grants": "the first segment is an objType out of grantableTypes, " +
		"which the mount spells out once per type; TestHandlerMountsEveryRouteWithoutConflict walks all three",
	"/api/" + clientPathProbe + "/" + clientPathProbe + "/grants/" + clientPathProbe:        "an objType path, see /api/<objType>/<id>/grants",
	"/api/" + clientPathProbe + "/" + clientPathProbe + "/grants/groups/" + clientPathProbe: "an objType path, see /api/<objType>/<id>/grants",
	"/api/sa-specs/" + clientPathProbe + "/" + clientPathProbe: "the last segment is one of submit, approve, reject, " +
		"revoke and fork, which the mount registers as five literal patterns",
	"/api/dispatch-scopes/" + clientPathProbe + "/grants": "the revokeDispatchScope base, spliced into the user, " +
		"group and role revoke paths below it and never requested on its own",
	"/api/v1": "the base address the API tokens page shows to a person, never requested",
}

var clientProbeMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}

var constTemplateRe = regexp.MustCompile("(?m)^\\s*const (\\w+) = `")

// A path a ternary picks between. The request is made where the name is used.
var constTernaryRe = regexp.MustCompile("(?m)^\\s*const (\\w+) = [^`;]*\\?\\s*`")

var quotedPathRe = regexp.MustCompile(`"(/api/[^"\n]*)"`)

// A call whose path argument is a name rather than a literal.
var identCallRe = regexp.MustCompile(`(\w+)(?:<[^()]*>)?\(\s*(\w+)\s*,`)

var helperRe = regexp.MustCompile(`(?m)^(?:async )?function (\w+)`)

var methodKeyRe = regexp.MustCompile(`\bmethod:\s*"([A-Z]+)"`)

// Where the client builds a path, and which methods it asks for it under.
type clientPath struct {
	site    string            // the first place the path was seen
	methods map[string]string // method -> the call site that sends it
}

// A const template and where it was declared. api.ts declares base twice, and a
// ternary declares one name with a body on each arm.
type constDecl struct {
	name    string
	off     int // where the declaration starts
	bodyOff int // where this body's opening backtick is
	body    string
}

// constAt resolves a name the way the file does, to the last declaration above it.
func constAt(decls []constDecl, name string, at int) ([]string, bool) {
	best := -1
	for _, d := range decls {
		if d.name == name && d.off < at && d.off > best {
			best = d.off
		}
	}
	if best < 0 {
		return nil, false
	}
	var out []string
	for _, d := range decls {
		if d.name == name && d.off == best {
			out = append(out, d.body)
		}
	}
	return out, true
}

// clientAPIPaths returns every /api/ path the client can build, mapped to where.
func clientAPIPaths(t *testing.T, dir string) map[string]*clientPath {
	t.Helper()
	paths := map[string]*clientPath{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !strings.HasSuffix(p, ".ts") && !strings.HasSuffix(p, ".tsx") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		scanClientFile(string(b), "web/src"+strings.TrimPrefix(p, dir), paths)
		return nil
	})
	if err != nil {
		t.Fatalf("reading the client source: %v", err)
	}
	return paths
}

// recordClientPath keeps the first site of each path and of each method on it.
func recordClientPath(paths map[string]*clientPath, path, site, method string) {
	use := paths[path]
	if use == nil {
		use = &clientPath{site: site, methods: map[string]string{}}
		paths[path] = use
	}
	if _, seen := use.methods[method]; method != "" && !seen {
		use.methods[method] = site
	}
}

// scanClientFile adds the paths one file builds, with the methods it sends them under.
func scanClientFile(src, name string, paths map[string]*clientPath) {
	consts := clientConsts(src)
	helpers := clientHelperMethods(src)
	site := func(off int) string { return fmt.Sprintf("%s:%d", name, lineOf(src, off)) }

	for _, m := range quotedPathRe.FindAllStringSubmatchIndex(src, -1) {
		method := methodOf(src, helpers, calleeBefore(src, m[0]), m[1])
		recordClientPath(paths, src[m[2]:m[3]], site(m[0]), method)
	}
	for i := 0; i < len(src); i++ {
		if src[i] != '`' {
			continue
		}
		body, ok := clientTemplateBody(src[i:])
		if !ok {
			continue
		}
		start := i
		i += len(body) + 1
		if !strings.HasPrefix(body, "/api/") && !strings.HasPrefix(body, "${") {
			continue
		}
		method := methodOf(src, helpers, calleeBefore(src, start), i+1)
		// A const's template is a fragment; the request is made where the name is used.
		if slices.ContainsFunc(consts, func(d constDecl) bool { return d.bodyOff == start }) {
			method = ""
		}
		for _, p := range resolveTemplate(body, consts, start, 0) {
			p, _, _ = strings.Cut(p, "?")
			if strings.HasPrefix(p, "/api/") {
				recordClientPath(paths, p, site(i), method)
			}
		}
	}
	// The path argument as a name, which is how revokeDispatchScope sends its ternary.
	for _, m := range identCallRe.FindAllStringSubmatchIndex(src, -1) {
		bodies, ok := constAt(consts, src[m[4]:m[5]], m[0])
		if !ok {
			continue
		}
		method := methodOf(src, helpers, src[m[2]:m[3]], m[5])
		for _, body := range bodies {
			for _, p := range resolveTemplate(body, consts, m[0], 0) {
				p, _, _ = strings.Cut(p, "?")
				if strings.HasPrefix(p, "/api/") {
					recordClientPath(paths, p, site(m[0]), method)
				}
			}
		}
	}
}

// clientConsts collects the path fragments the file names, single and ternary.
func clientConsts(src string) []constDecl {
	var out []constDecl
	for _, m := range constTemplateRe.FindAllStringSubmatchIndex(src, -1) {
		if body, ok := clientTemplateBody(src[m[1]-1:]); ok {
			out = append(out, constDecl{name: src[m[2]:m[3]], off: m[0], bodyOff: m[1] - 1, body: body})
		}
	}
	for _, m := range constTernaryRe.FindAllStringSubmatchIndex(src, -1) {
		first := m[1] - 1
		a, ok := clientTemplateBody(src[first:])
		if !ok {
			continue
		}
		second := first + len(a) + 2
		for second < len(src) && src[second] != '`' {
			second++
		}
		b, ok := clientTemplateBody(src[second:])
		if !ok || strings.Trim(src[first+len(a)+2:second], " \t\r\n") != ":" {
			continue
		}
		name := src[m[2]:m[3]]
		out = append(out,
			constDecl{name: name, off: m[0], bodyOff: first, body: a},
			constDecl{name: name, off: m[0], bodyOff: second, body: b})
	}
	return out
}

// clientHelperMethods reads the method each req-style wrapper pins, so this test
// restates nothing api.ts already says. A wrapper that pins none leaves fetch's.
func clientHelperMethods(src string) map[string]string {
	out := map[string]string{}
	for _, m := range helperRe.FindAllStringSubmatchIndex(src, -1) {
		body := src[m[1]:]
		if end := strings.Index(body, "\n}\n"); end >= 0 {
			body = body[:end]
		}
		if k := methodKeyRe.FindStringSubmatch(body); k != nil {
			out[src[m[2]:m[3]]] = k[1]
		}
	}
	return out
}

// calleeBefore names the function the expression at `at` is an argument to. Empty
// when it is not an argument: an anchor href, an SSE url and a const fragment are
// all requested somewhere else, or not at all.
func calleeBefore(src string, at int) string {
	head := strings.TrimRight(src[:at], " \t\r\n")
	if !strings.HasSuffix(head, "(") {
		return ""
	}
	head = strings.TrimRight(head[:len(head)-1], " \t\r\n")
	if strings.HasSuffix(head, ">") {
		depth, i := 0, len(head)-1
		for ; i >= 0; i-- {
			if head[i] == '>' {
				depth++
			}
			if head[i] == '<' {
				depth--
			}
			if depth == 0 {
				break
			}
		}
		if i < 0 {
			return ""
		}
		head = head[:i]
	}
	i := len(head)
	for i > 0 && isClientIdent(head[i-1]) {
		i--
	}
	return head[i:]
}

func isClientIdent(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// methodOf is the method a call sends: its wrapper's, or the GET a fetch and a
// navigation both default to, unless the options object after the path names one.
func methodOf(src string, helpers map[string]string, callee string, argEnd int) string {
	method, pinned := helpers[callee]
	if !pinned {
		method = http.MethodGet
	}
	rest := strings.TrimLeft(src[argEnd:], " \t\r\n")
	if !strings.HasPrefix(rest, ",") {
		return method
	}
	if end := strings.IndexByte(rest, ';'); end >= 0 {
		rest = rest[:end]
	}
	if m := methodKeyRe.FindStringSubmatch(rest); m != nil {
		method = m[1]
	}
	return method
}

// resolveTemplate turns a template literal body into the URLs it builds. A name
// bound to a ternary splices two ways, so one literal can be two paths.
func resolveTemplate(body string, consts []constDecl, at, depth int) []string {
	if depth > 3 {
		return nil
	}
	out := []string{""}
	for i := 0; i < len(body); {
		h := strings.Index(body[i:], "${")
		if h < 0 {
			return appendEach(out, body[i:])
		}
		out = appendEach(out, body[i:i+h])
		i += h
		end, ok := closeBrace(body[i+1:])
		if !ok {
			return nil
		}
		expr := strings.TrimSpace(body[i+2 : i+1+end])
		i += 1 + end + 1
		// One level of const splicing, which is how the two revoke paths are built.
		if bodies, ok := constAt(consts, expr, at); ok {
			var next []string
			for _, inner := range bodies {
				for _, spliced := range resolveTemplate(inner, consts, at, depth+1) {
					next = append(next, appendEach(slices.Clone(out), spliced)...)
				}
			}
			out = next
			continue
		}
		// A slash before the hole makes it a segment; anything else is a query suffix.
		for j, p := range out {
			if strings.HasSuffix(p, "/") {
				out[j] = p + clientPathProbe
			}
		}
	}
	return out
}

func appendEach(out []string, s string) []string {
	for i := range out {
		out[i] += s
	}
	return out
}

// clientTemplateBody returns the text between the backtick s starts with and its match.
func clientTemplateBody(s string) (string, bool) {
	if len(s) == 0 || s[0] != '`' {
		return "", false
	}
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '`':
			return s[1:i], true
		case '$':
			if i+1 < len(s) && s[i+1] == '{' {
				end, ok := closeBrace(s[i+1:])
				if !ok {
					return "", false
				}
				i += end + 1
			}
		}
	}
	return "", false
}

// closeBrace returns the offset of the brace matching the one s starts with.
func closeBrace(s string) (int, bool) {
	depth, tick := 0, false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '`':
			tick = !tick
		case '{':
			if !tick {
				depth++
			}
		case '}':
			if !tick {
				depth--
				if depth == 0 {
					return i, true
				}
			}
		}
	}
	return 0, false
}

func lineOf(src string, off int) int { return strings.Count(src[:off], "\n") + 1 }

// TestEveryClientPathIsRouted probes each path the client builds against the real
// route table, under the method it sends. A path no pattern matches is drift, and so
// is a path only some other method answers, whichever side moved.
func TestEveryClientPathIsRouted(t *testing.T) {
	paths := clientAPIPaths(t, clientSrcDir)
	if len(paths) < clientPathFloor {
		t.Fatalf("found only %d /api/ paths under %s, want at least %d: the scan has stopped reading the source rather than the routes having gone away",
			len(paths), clientSrcDir, clientPathFloor)
	}

	h := productionConfigServer(t).Handler()
	checked := 0
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		if _, waived := clientPathWaivers[path]; waived {
			continue
		}
		checked++
		use := paths[path]
		codes := map[string]int{}
		var report []string
		routed := false
		for _, method := range clientProbeMethods {
			r := httptest.NewRequest(method, path, nil)
			r.Header.Set(csrfHeader, "dagweave")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			codes[method] = w.Code
			report = append(report, method+"="+http.StatusText(w.Code))
			// A 405 still means the path matched, so only a 404 under every method is drift.
			if w.Code != http.StatusNotFound {
				routed = true
			}
		}
		if !routed {
			t.Errorf("%s builds %s, which no pattern in api/server.go matches (%s); either the client or the mount renamed a segment and the other did not follow",
				use.site, path, strings.Join(report, " "))
			continue
		}
		if len(use.methods) == 0 {
			t.Errorf("%s builds %s and the scan read no method for it, so nothing here checks more than that the path exists; the extractor has stopped following how the client asks for it",
				use.site, path)
			continue
		}
		for _, method := range slices.Sorted(maps.Keys(use.methods)) {
			// The mux answers 405 before any handler, so it alone means a mounted path.
			if codes[method] == http.StatusMethodNotAllowed {
				t.Errorf("%s sends %s %s, which no pattern in api/server.go accepts under that method (%s); either the client or the mount moved the verb and the other did not follow",
					use.methods[method], method, path, strings.Join(report, " "))
			}
		}
	}
	t.Logf("%d paths from %s resolved against the production route table, %d waived", checked, clientSrcDir, len(clientPathWaivers))

	for path, why := range clientPathWaivers {
		if _, ok := paths[path]; !ok {
			t.Errorf("clientPathWaivers still excuses %s (%s), which the client no longer builds", path, why)
		}
	}
}
