package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/dagweave/dagweave/expression"
)

// maxExpressionBody fits the longest expression, a full scope and every sample value.
const maxExpressionBody = 64 << 10

// expressionRequest is the body of both expression calls. Only evaluate reads Sample.
type expressionRequest struct {
	Kind   expression.Kind   `json:"kind"`
	Text   string            `json:"text"`
	Scope  expression.Scope  `json:"scope"`
	Sample map[string]string `json:"sample,omitempty"`
}

// expressionAnswer is a problem, or for evaluate, a result.
type expressionAnswer struct {
	OK      bool                `json:"ok"`
	Problem *expression.Problem `json:"problem,omitempty"`
	Result  *expression.Result  `json:"result,omitempty"`
}

func readExpressionRequest(w http.ResponseWriter, r *http.Request) (expressionRequest, bool) {
	var req expressionRequest
	body, err := io.ReadAll(io.LimitReader(r.Body, maxExpressionBody+1))
	if err == nil && len(body) > maxExpressionBody {
		err = errors.New("this request is too big to check")
	}
	if err == nil {
		err = json.Unmarshal(body, &req)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return req, false
	}
	switch req.Kind {
	case expression.When, expression.List, expression.Depends, expression.Value:
		return req, true
	}
	writeError(w, http.StatusBadRequest, errors.New(`kind must be "when", "withParam", "depends" or "value"`))
	return req, false
}

// checkExpression parses and scope-checks one field, so a field that won't parse
// always says so.
func (s *Server) checkExpression(w http.ResponseWriter, r *http.Request) {
	req, ok := readExpressionRequest(w, r)
	if !ok {
		return
	}
	p := expression.Check(req.Kind, req.Text, req.Scope)
	writeJSON(w, http.StatusOK, expressionAnswer{OK: p == nil, Problem: p})
}

// evaluateExpression is the builder's Try it, run against the sample values.
func (s *Server) evaluateExpression(w http.ResponseWriter, r *http.Request) {
	req, ok := readExpressionRequest(w, r)
	if !ok {
		return
	}
	res, p := expression.Evaluate(req.Kind, req.Text, req.Scope, req.Sample)
	writeJSON(w, http.StatusOK, expressionAnswer{OK: p == nil, Problem: p, Result: res})
}

// expressionWords is what autocomplete offers on top of the step's own names.
func (s *Server) expressionWords(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, expression.Words())
}
