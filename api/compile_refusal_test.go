// What a failing compile answers. The validator names every failure including the
// same one at every array index, so an unbounded report is the document again and
// then some: 5.4 MB for a 1 MiB post, and fifty identical lines for one wrong field
// in a fifty-step DAG. Truncating fixes neither; each fault has to be said once.
package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// refusalOf posts ir to compile and returns the whole answer plus its error text.
func refusalOf(t *testing.T, url, ir string) (int, string, int) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(ir))
	if err != nil {
		t.Fatalf("POST /api/compile: %v", err)
	}
	defer resp.Body.Close()
	var body struct {
		Error  string `json:"error"`
		Detail string `json:"detail"`
	}
	raw := make([]byte, 0)
	buf := make([]byte, 1<<16)
	for {
		n, err := resp.Body.Read(buf)
		raw = append(raw, buf[:n]...)
		if err != nil {
			break
		}
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("refusal is not JSON (%d B): %v", len(raw), err)
	}
	return resp.StatusCode, body.Error + "\n" + body.Detail, len(raw)
}

// nodesMissingConfig is the cheapest way to be wrong at every index: a node with
// neither config nor raw fails the schema's oneOf, which the validator reports as
// both branches, so each node costs three lines of report and 24 bytes of post.
func nodesMissingConfig(n int) string {
	var b strings.Builder
	b.WriteString(`{"name":"f","nodes":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":"%d","typeId":"x"}`, i)
	}
	b.WriteString(`],"edges":[]}`)
	return b.String()
}

// maxRefusalBytes is what a refusal may cost. It is a ceiling on a constant: the
// sentence is five faults of three places each whatever the document holds, so a
// refusal that scales with the post has stopped collapsing rather than grown.
const maxRefusalBytes = 4 << 10

func TestAFailedCompileDoesNotAnswerTheWholeDocument(t *testing.T) {
	s := productionConfigServer(t)
	srv := httptest.NewServer(s.browserMux())
	defer srv.Close()

	n := 1000
	for len(nodesMissingConfig(n+1000)) <= maxBody {
		n += 1000
	}
	ir := nodesMissingConfig(n)

	code, msg, size := refusalOf(t, srv.URL+"/api/compile", ir)
	t.Logf("%d nodes, %d B posted, answered %d in %d B", n, len(ir), code, size)
	if code != http.StatusBadRequest {
		t.Fatalf("a document that does not validate answered %d, want 400", code)
	}
	if size > maxRefusalBytes {
		t.Fatalf("a %d-byte post that fails validation is answered with %d bytes (%.1fx): the report names every failure rather than each distinct one, so the front door is an egress multiplier and the message is unreadable",
			len(ir), size, float64(size)/float64(len(ir)))
	}
	// Fewer bytes has to mean the same thing said once, not less said.
	for _, want := range []string{"config", "raw", "/nodes/0", "more places"} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal %q does not mention %q, so it says less rather than shorter", msg, want)
		}
	}
}

// The case a person hits: one field wrong at every step of a real canvas. The
// fault is one thing to fix and has to read as one thing.
func TestOneWrongFieldInFiftyStepsIsSaidOnce(t *testing.T) {
	s := productionConfigServer(t)
	srv := httptest.NewServer(s.browserMux())
	defer srv.Close()

	var b strings.Builder
	b.WriteString(`{"name":"nightly-etl","nodes":[`)
	for i := 0; i < 50; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":"step-%d","typeId":"run-script","name":"step %d","retries":3,`+
			`"config":{"language":"bash","source":"echo %d"}}`, i, i, i)
	}
	b.WriteString(`],"edges":[]}`)

	_, msg, size := refusalOf(t, srv.URL+"/api/compile", b.String())
	t.Logf("50 steps, one wrong field in each: %d B answered\n%s", size, msg)

	if got := strings.Count(msg, "additional properties"); got != 1 {
		t.Fatalf("the same fault is named %d times: a reader has to scroll fifty near-identical lines to learn there is one thing to fix\n%s", got, msg)
	}
	if !strings.Contains(msg, "47 more places") {
		t.Errorf("the refusal does not say how many other steps carry the same fault, so collapsing lost what it collapsed\n%s", msg)
	}
}

// A refusal that is not the validator's is the compiler's own, and that is the
// sentence worth reading. Wrapping it in schema wording would send an author looking
// for a schema fault that is not there.
func TestACompilerRefusalIsNotDressedAsASchemaFailure(t *testing.T) {
	s := productionConfigServer(t)
	srv := httptest.NewServer(s.browserMux())
	defer srv.Close()

	ir := `{"name":"w","nodes":[{"id":"a","typeId":"no-such-node-type","config":{}}],"edges":[]}`
	code, msg, _ := refusalOf(t, srv.URL+"/api/compile", ir)
	if code != http.StatusBadRequest {
		t.Fatalf("an uncompilable document answered %d, want 400", code)
	}
	if strings.Contains(msg, "doesn't match the schema") {
		t.Fatalf("a compiler refusal is worded as a schema failure, so the author looks for the wrong thing: %q", msg)
	}
}
