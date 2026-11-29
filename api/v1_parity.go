// Public routes for the rest of what the UI does to runs, triggers and clusters.
// Each one hands the request to the handler the UI calls, so the authz and feature
// checks are that handler's.

package api

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/dagweave/dagweave/store"
)

var (
	errWebhookTriggerOverAPI = errors.New("Create webhook triggers in the app, where you'll see the secret once.")
	errTokenOverAPI          = errors.New("Make API tokens in the app. A token can't make another token.")
	errConnectorOverAPI      = errors.New("Add a connector in the app, where you'll see its enrolment token once.")
)

// pointToApp answers a request for something only the app does, and says where.
func pointToApp(err error) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusBadRequest, err)
	}
}

// v1CancelRun is the run view's Cancel button. Like stop, it takes no body.
func (s *Server) v1CancelRun(w http.ResponseWriter, r *http.Request) {
	if _, err := decodeStrict(r, &struct{}{}); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.cancelRun(w, r)
}

// v1CreateTrigger refuses a webhook trigger and hands the rest to the Triggers
// page's handler. A webhook's secret is shown once, and the replay guard would
// keep a copy of that reply for a day.
func (s *Server) v1CreateTrigger(w http.ResponseWriter, r *http.Request) {
	var req triggerCreateRequest
	body, err := decodeStrict(r, &req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.Type) == store.TriggerTypeWebhook {
		writeError(w, http.StatusBadRequest, errWebhookTriggerOverAPI)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.createTrigger(w, r)
}

// v1FireTrigger is Run now: an optional body of params and nothing else.
func (s *Server) v1FireTrigger(w http.ResponseWriter, r *http.Request) {
	var req fireTriggerRequest
	body, err := decodeStrict(r, &req)
	if err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.fireTrigger(w, r)
}
