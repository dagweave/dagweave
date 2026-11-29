// The S3 trigger source. S3 cannot call dagweave directly, so an S3 trigger is an
// S3 event notification published to an SNS topic that delivers over HTTPS to the
// receiver in trigger_sns.go: same route, same signature check. Only the
// Notification branch differs, and only after the signature is verified.
//
// Routing S3 to SQS and polling it instead would need a poller holding the user's
// AWS keys, which the connector's data-source design forbids.

package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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

// s3RecordMatches reports whether a record satisfies the trigger's
// bucket/prefix/suffix config. Bucket is required at create time, so a record from
// another bucket never fires.
func s3RecordMatches(cfg map[string]string, rec s3EventRecord) bool {
	if want := cfg["bucket"]; want != "" && want != rec.S3.Bucket.Name {
		return false
	}
	key := s3ObjectKey(rec.S3.Object.Key)
	if prefix := cfg["prefix"]; prefix != "" && !strings.HasPrefix(key, prefix) {
		return false
	}
	if suffix := cfg["suffix"]; suffix != "" && !strings.HasSuffix(key, suffix) {
		return false
	}
	return true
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
// idempotency store, and reports how many runs it started.
//
// Dedup is why this is not a plain loop over dispatchRun. S3-to-SNS and SNS-to-us
// are both at-least-once, so one event can arrive twice and on two replicas at
// once. Every fire claims the event's key first: the winner dispatches, and every
// later arrival loses the claim and returns without dispatching. The claim is
// atomic in both backends, so this is a cross-replica guard, not a local one.
func (s *Server) dispatchS3Records(t store.Trigger, msg snsMessage, records []s3EventRecord) (fired, failed int) {
	for _, rec := range records {
		if !s3RecordMatches(t.Config, rec) {
			continue
		}
		key := s3DedupKey(t.ID, msg.MessageId, rec)
		claimed, err := s.claimTriggerEvent(t.OwnerID, key)
		if err != nil {
			s.recordTriggerFire(t.ID, err)
			failed++
			continue
		}
		// Already fired by an earlier delivery or another replica.
		if !claimed {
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
			failed++
			continue
		}
		s.completeTriggerEvent(t.OwnerID, key, runID)
		fired++
	}
	return fired, failed
}

// serveS3Notification answers a signature-verified S3 delivery. A body with no
// records to act on is a 204 and not an error: the setup test event, an
// unmatched prefix and an already-fired duplicate are all deliveries SNS should
// consider done. A delivery whose every dispatch failed is a 503, so SNS retries
// it and the released claims let the retry through.
func (s *Server) serveS3Notification(w http.ResponseWriter, t store.Trigger, msg snsMessage) {
	records := parseS3Event(msg.Message)
	if len(records) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	fired, failed := s.dispatchS3Records(t, msg, records)
	if fired == 0 {
		if failed > 0 {
			writeError(w, http.StatusServiceUnavailable, errors.New("could not dispatch run"))
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int{"dispatched": fired})
}
