// The replay guard in front of every /api/v1 write. A client whose response was
// lost has no way to tell a request that never landed from one that started a
// run and then dropped the reply, so retrying is the only thing it can do. The
// key turns that retry into a read of what the first attempt answered. It sits
// under requireAPIToken, so a replay still costs its owner the same rate-limit
// unit a fresh write costs and is never the cheap path.

package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/dagweave/dagweave/store"
)

const (
	idempotencyHeader = "Idempotency-Key"
	// idempotencyReplayed marks a reply that was served from the record rather than run again.
	idempotencyReplayed = "Idempotency-Replayed"
	// A UUID is 36 characters; the cap is only there to keep a hostile key out of the store.
	idempotencyKeyMax = 255
)

var (
	errIdempotencyKeyRequired = errors.New("a write needs an Idempotency-Key header, so a retry cannot repeat it by mistake. " +
		"Send a new unique value, such as a UUID, and send the same one only when retrying.")
	errIdempotencyKeyTooLong = errors.New("Idempotency-Key must be at most 255 characters")
	errIdempotencyKeyReused  = errors.New("this Idempotency-Key was already used for a different request")
	errIdempotencyInFlight   = errors.New("a request with this Idempotency-Key is still in progress. Retry in a moment")
)

// idempotent claims the request's key before the handler runs and holds the
// reply against it afterwards, so the same key never dispatches twice. A reply
// that is not a 2xx releases the key: nothing was started, so the caller
// is free to retry the same request and is not pinned to its refusal.
func (s *Server) idempotent(next http.HandlerFunc) http.HandlerFunc {
	return s.idempotentUpTo(next, maxBody)
}

// idempotentWhenKeyed guards a browser route that never needed a key: the Run dialog
// sends one so its Try again cannot start a second run, and a caller that sends none
// is served as before. With no Idempotency store there is nothing to remember a key in.
func (s *Server) idempotentWhenKeyed(next http.HandlerFunc) http.HandlerFunc {
	guarded := s.idempotent(next)
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Idempotency == nil || strings.TrimSpace(r.Header.Get(idempotencyHeader)) == "" {
			next(w, r)
			return
		}
		guarded(w, r)
	}
}

// idempotentUpTo is idempotent for a route whose body may be bigger than maxBody.
func (s *Server) idempotentUpTo(next http.HandlerFunc, limit int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get(idempotencyHeader))
		if key == "" {
			writeError(w, http.StatusBadRequest, errIdempotencyKeyRequired)
			return
		}
		if len(key) > idempotencyKeyMax {
			writeError(w, http.StatusBadRequest, errIdempotencyKeyTooLong)
			return
		}
		body, err := readBodyUpTo(r, limit)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))

		owner := s.ownerID(r)
		digest := requestDigest(r, body)
		held, won, err := s.Idempotency.ClaimIdempotentWrite(owner, key, digest, time.Now().Add(store.IdempotentWriteTTL))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if !won {
			replayIdempotent(w, held, digest)
			return
		}

		rec := &capturedResponse{header: http.Header{}}
		hold := &heldReply{}
		next(rec, r.WithContext(context.WithValue(r.Context(), heldReplyKey{}, hold)))
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		if rec.status >= http.StatusOK && rec.status < http.StatusMultipleChoices {
			body := rec.body.Bytes()
			if hold.body != nil {
				body = hold.body
			}
			if err := s.Idempotency.CompleteIdempotentWrite(owner, key, rec.status, body); err != nil {
				// The run is already dispatched, so failing the caller now would only invite the retry this record was meant to absorb.
				log.Printf("idempotency: hold reply for key %s: %v", key, err)
			}
		} else if err := s.Idempotency.ReleaseIdempotentWrite(owner, key); err != nil {
			log.Printf("idempotency: release key %s: %v", key, err)
		}
		copyCaptured(w, rec)
	}
}

// heldReply is what the replay guard keeps when a handler asks it not to keep the reply.
type heldReply struct{ body []byte }

type heldReplyKey struct{}

// holdReplyInstead has the replay guard keep v in place of the reply about to be
// written, for a reply that carries a secret shown once: api_idempotent_writes is
// no place for a credential. Outside the guard it does nothing.
func holdReplyInstead(r *http.Request, v any) {
	hold, ok := r.Context().Value(heldReplyKey{}).(*heldReply)
	if !ok {
		return
	}
	body, err := json.Marshal(v)
	if err != nil {
		return
	}
	hold.body = body
}

// replayIdempotent answers from a key someone already holds.
func replayIdempotent(w http.ResponseWriter, held store.IdempotentWrite, digest string) {
	// The same key over a different request is a client bug, and answering it with the first request's run would hide it.
	if held.RequestHash != digest {
		writeError(w, http.StatusConflict, errIdempotencyKeyReused)
		return
	}
	if !held.Done {
		writeError(w, http.StatusConflict, errIdempotencyInFlight)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(idempotencyReplayed, "true")
	w.WriteHeader(held.Status)
	_, _ = w.Write(held.Body)
}

// requestDigest fingerprints what the key was claimed for. Owner scoping lives in
// the store, so the identity is not hashed in here.
func requestDigest(r *http.Request, body []byte) string {
	h := sha256.New()
	h.Write([]byte(r.Method))
	h.Write([]byte{0})
	h.Write([]byte(r.URL.Path))
	h.Write([]byte{0})
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// copyCaptured replays a captured reply onto the real writer, headers first.
func copyCaptured(w http.ResponseWriter, rec *capturedResponse) {
	for k, vs := range rec.header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(rec.status)
	_, _ = w.Write(rec.body.Bytes())
}
