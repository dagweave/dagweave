package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

const exprScope = `"scope":{"params":["env"],"steps":[{"name":"fetch","parameters":["count"]}],"later":["publish"]}`

func expressionCall(t *testing.T, h http.HandlerFunc, body, uid string) (int, expressionAnswer) {
	t.Helper()
	w := httptest.NewRecorder()
	h(w, reqAs(http.MethodPost, body, uid))
	var got expressionAnswer
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("decoding %s: %v", w.Body.String(), err)
		}
	}
	return w.Code, got
}

func TestCheckExpressionEndpoint(t *testing.T) {
	s := &Server{Store: store.NewMemory()}
	cases := []struct {
		text, want string
	}{
		{`{{tasks.fetch.outputs.parameters.count}} > 3`, ""},
		{`{{=asInt(tasks.fetch.outputs.parameters.count) > 3}}`, ""},
		{`{{tasks.fetch.outputs.parameters.rows}} > 3`, "The step 'fetch' has no output called 'rows'."},
		{`{{tasks.publish.outputs.result}} == x`, "doesn't finish before this one"},
		{`{{workflow.parameters.env}} == \"prod`, "Missing closing quote."},
	}
	for _, c := range cases {
		body := `{"kind":"when","text":"` + c.text + `",` + exprScope + `}`
		code, got := expressionCall(t, s.checkExpression, body, "u1")
		if code != http.StatusOK {
			t.Fatalf("%s: status %d", c.text, code)
		}
		if c.want == "" && !got.OK {
			t.Errorf("%s: %+v", c.text, got.Problem)
		}
		if c.want != "" && (got.OK || !strings.Contains(got.Problem.Message, c.want)) {
			t.Errorf("%s: %+v, want %q", c.text, got.Problem, c.want)
		}
	}
}

func TestExpressionEndpointsRefuseWhatTheyShouldNotRead(t *testing.T) {
	s := &Server{Store: store.NewMemory()}
	huge := `{"kind":"when","text":"` + strings.Repeat("a", maxExpressionBody) + `"}`
	for name, body := range map[string]string{
		"oversized body": huge,
		"unknown kind":   `{"kind":"script","text":"1"}`,
		"not json":       `{"kind":`,
	} {
		if code, _ := expressionCall(t, s.checkExpression, body, "u1"); code != http.StatusBadRequest {
			t.Errorf("check, %s: status %d, want 400", name, code)
		}
		if code, _ := expressionCall(t, s.evaluateExpression, body, "u1"); code != http.StatusBadRequest {
			t.Errorf("evaluate, %s: status %d, want 400", name, code)
		}
	}
	// A body under the cap with an expression over the text limit is answered, not run.
	long := `{"kind":"when","text":"` + strings.Repeat("a", 3000) + `"}`
	if code, got := expressionCall(t, s.evaluateExpression, long, "u1"); code != http.StatusOK || got.OK {
		t.Errorf("long text: %d %+v", code, got)
	}
	getHost := `{"kind":"when","text":"{{=sprig.getHostByName(workflow.parameters.env) == ''}}",` + exprScope + `,"sample":{"workflow.parameters.env":"example.com"}}`
	if _, got := expressionCall(t, s.evaluateExpression, getHost, "u1"); got.OK || !strings.Contains(got.Problem.Message, "doesn't look up hostnames") {
		t.Errorf("network lookup: %+v", got.Problem)
	}
}

func TestExpressionVocabulary(t *testing.T) {
	s := &Server{Store: store.NewMemory()}
	w := httptest.NewRecorder()
	s.expressionWords(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(w.Body.String(), `"workflow.name"`) || !strings.Contains(w.Body.String(), `"sprig.upper"`) {
		t.Errorf("vocabulary: %s", w.Body.String()[:200])
	}
}
