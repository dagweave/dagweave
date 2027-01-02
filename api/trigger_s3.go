// The S3 trigger source. S3 cannot call dagweave directly, so an S3 trigger is an
// S3 event notification published to an SNS topic that delivers over HTTPS to the
// receiver in trigger_sns.go: same route, same signature check. Only the
// Notification branch differs, and only after the signature is verified.
//
// Routing S3 to SQS and polling it instead would need a poller holding the user's
// AWS keys, which the connector's data-source design forbids.

package api

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/dagweave/dagweave/store"
)

// s3Event is the envelope S3 puts in the SNS Message body. The configuration test
// event S3 sends on setup has no Records, so the slice is all that matters.
type s3Event struct {
	Records []s3EventRecord `json:"Records"`
}

// s3EventRecord is one object-level event inside an s3Event, field names matching
// S3's own JSON exactly.
type s3EventRecord struct {
	EventName string `json:"eventName"`
	EventTime string `json:"eventTime"`
	AWSRegion string `json:"awsRegion"`
	S3        struct {
		Bucket struct {
			Name string `json:"name"`
		} `json:"bucket"`
		Object struct {
			Key string `json:"key"`
			// A pointer because a delete event omits it, and absent is not zero bytes.
			Size      *int64 `json:"size"`
			ETag      string `json:"eTag"`
			Sequencer string `json:"sequencer"`
		} `json:"object"`
	} `json:"s3"`
}

// parseS3Event pulls the S3 records out of an SNS Message body. A body that is not
// an S3 event, or is the setup test event, yields none and not an error.
// Nothing is wrong with it, there is just nothing to fire on.
func parseS3Event(message string) []s3EventRecord {
	var ev s3Event
	if err := json.Unmarshal([]byte(message), &ev); err != nil {
		return nil
	}
	out := make([]s3EventRecord, 0, len(ev.Records))
	for _, rec := range ev.Records {
		// No bucket or no key is not something to fire on, whatever else it carries.
		if rec.S3.Bucket.Name == "" || rec.S3.Object.Key == "" {
			continue
		}
		out = append(out, rec)
	}
	return out
}

// s3ObjectKey decodes the object key as S3 writes it into a notification:
// URL-encoded, with spaces as "+". An undecodable key is returned as-is.
func s3ObjectKey(raw string) string {
	unescaped, err := url.QueryUnescape(raw)
	if err != nil {
		return raw
	}
	return unescaped
}

// s3Ignored says why a record starts nothing, or "" when it is an upload the
// trigger's bucket, prefix and suffix take.
func s3Ignored(cfg map[string]string, rec s3EventRecord) string {
	if want := cfg["bucket"]; want != "" && want != rec.S3.Bucket.Name {
		return "Bucket " + clip(rec.S3.Bucket.Name) + " is not " + clip(want)
	}
	// A delete or a lifecycle move names a key with nothing new to read.
	if !strings.HasPrefix(rec.EventName, "ObjectCreated:") {
		return clip(cmp.Or(rec.EventName, "An event with no name")) + " is not an upload"
	}
	key := s3ObjectKey(rec.S3.Object.Key)
	if prefix := cfg["prefix"]; prefix != "" && !strings.HasPrefix(key, prefix) {
		return "Key " + clip(key) + " does not start with " + clip(prefix)
	}
	if suffix := cfg["suffix"]; suffix != "" && !strings.HasSuffix(key, suffix) {
		return "Key " + clip(key) + " does not end with " + clip(suffix)
	}
	return ""
}

// s3RecordParams turns a matched record into the run's runtime parameters,
// mirroring snsNotificationParams: empties dropped, nil when nothing is present so
// the dispatch stays byte-identical to a param-free one.
func s3RecordParams(rec s3EventRecord) map[string]string {
	params := map[string]string{}
	set := func(k, v string) {
		if v != "" {
			params[k] = v
		}
	}
	set("s3Bucket", rec.S3.Bucket.Name)
	set("s3Key", s3ObjectKey(rec.S3.Object.Key))
	set("s3ETag", rec.S3.Object.ETag)
	set("s3EventName", rec.EventName)
	set("s3EventTime", rec.EventTime)
	set("s3Region", rec.AWSRegion)
	if rec.S3.Object.Size != nil {
		params["s3Size"] = strconv.FormatInt(*rec.S3.Object.Size, 10)
	}
	if len(params) == 0 {
		return nil
	}
	return params
}

// s3DedupKey names the EVENT rather than the delivery that carried it, which is
// what lets two deliveries of one event claim the same key. S3's sequencer is
// unique per object-key event. The SNS MessageId is the fallback for a record
// without one, and dedups the delivery only.
func s3DedupKey(triggerID, snsMessageID string, rec s3EventRecord) string {
	h := sha256.New()
	h.Write([]byte(triggerID))
	h.Write([]byte{0})
	h.Write([]byte(rec.S3.Bucket.Name))
	h.Write([]byte{0})
	h.Write([]byte(rec.S3.Object.Key))
	h.Write([]byte{0})
	if seq := rec.S3.Object.Sequencer; seq != "" {
		h.Write([]byte(seq))
	} else {
		h.Write([]byte(snsMessageID))
	}
	return "s3:" + hex.EncodeToString(h.Sum(nil))
}

// dispatchS3Records fires one run per matching record, deduplicated through the
// idempotency store, and reports what came of them.
//
// Dedup is why this is not a plain loop over dispatchRun. S3-to-SNS and SNS-to-us
// are both at-least-once, so one event can arrive twice and on two replicas at
// once. Every fire claims the event's key first: the winner dispatches, and every
// later arrival loses the claim and returns without dispatching. The claim is
// atomic in both backends, so this is a cross-replica guard, not a local one.
func (s *Server) dispatchS3Records(t store.Trigger, msg snsMessage, records []s3EventRecord) (res s3Result) {
	for _, rec := range records {
		if why := s3Ignored(t.Config, rec); why != "" {
			res.ignored++
			res.why = cmp.Or(res.why, why)
			continue
		}
		key := s3DedupKey(t.ID, msg.MessageId, rec)
		claimed, err := s.claimTriggerEvent(t.OwnerID, key)
		if err != nil {
			s.recordTriggerFire(t.ID, err)
			res.failed++
			res.failure = "Couldn't check for a duplicate delivery"
			continue
		}
		// Already fired by an earlier delivery or another replica.
		if !claimed {
			res.repeated++
			continue
		}
		runID, derr := s.dispatchRun(t.OwnerID, t.WorkflowID, t.ConnectorID, t.Namespace,
			t.ArgoInstanceID, t.ID, "s3", "", nil, s3RecordParams(rec), nil, false, nil)
		// No request threaded this far, and the object key stays out: it is the user's data.
		s.auditDispatch(nil, t.OwnerID, t.WorkflowID, t.ID, "s3", runID, derr, nil)
		s.recordTriggerFire(t.ID, derr)
		if derr != nil {
			// Nothing ran, so free the key rather than swallow the next delivery.
			s.releaseTriggerEvent(t.OwnerID, key)
			res.failed++
			res.failure = derr.Error()
			continue
		}
		s.completeTriggerEvent(t.OwnerID, key, runID)
		res.fired++
	}
	return res
}

type s3Result struct {
	fired, failed, ignored, repeated int
	// why is the first ignored record's reason, failure the last failed one's.
	why, failure string
}

// event is the row's account of a delivery. A delivery that was all duplicates has
// none, so what the first one did stays on the row.
func (r s3Result) event() (outcome, detail string) {
	switch {
	case r.fired > 0:
		detail = fmt.Sprintf("%d runs", r.fired)
		if r.fired == 1 {
			detail = "1 run"
		}
		if r.ignored > 0 {
			detail += fmt.Sprintf(", ignored %d", r.ignored)
		}
		if r.failed > 0 {
			detail += fmt.Sprintf(", %d failed: %s", r.failed, r.failure)
		}
		return store.EventStarted, detail
	case r.failed > 0:
		return store.EventRefused, r.failure
	case r.repeated > 0:
	case r.ignored > 1:
		return store.EventIgnored, fmt.Sprintf("%s (and %d more)", r.why, r.ignored-1)
	case r.ignored == 1:
		return store.EventIgnored, r.why
	}
	return "", ""
}

// serveS3Notification answers a signature-verified S3 delivery. A body with no
// records to act on is a 204 and not an error: the setup test event, a delete, an
// unmatched prefix and an already-fired duplicate are all deliveries SNS should
// consider done. A delivery whose every dispatch failed is a 503, so SNS retries
// it and the released claims let the retry through.
func (s *Server) serveS3Notification(w http.ResponseWriter, t store.Trigger, msg snsMessage) {
	records := parseS3Event(msg.Message)
	if len(records) == 0 {
		why := "The message has no S3 records"
		var test struct{ Event string }
		if json.Unmarshal([]byte(msg.Message), &test) == nil && test.Event == "s3:TestEvent" {
			why = "S3 test event. The subscription works."
		}
		s.recordTriggerEvent(t.ID, store.EventIgnored, why)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	res := s.dispatchS3Records(t, msg, records)
	if outcome, detail := res.event(); outcome != "" {
		s.recordTriggerEvent(t.ID, outcome, detail)
	}
	if res.fired == 0 {
		if res.failed > 0 {
			writeError(w, http.StatusServiceUnavailable, errors.New("could not dispatch run"))
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int{"dispatched": res.fired})
}
