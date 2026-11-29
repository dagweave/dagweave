// Every route that reaches the compiler shares this one bound, because they all
// draw on one heap, and a 1 MiB body costs about 100 MiB of it to parse.
// Unbounded, forty in flight is the whole 4 GB host, so forty megabytes of
// upload buys an outage. One slot per core: the work is CPU-bound, so a slot
// past the core count adds heap without adding throughput. Work over the bound
// waits instead of being refused, like the argon2 bound in auth/password.go.
// The waiting room has a ceiling of its own, because a waiter is not free: it
// holds the request body and a goroutine.
package api

import (
	"net/http"
	"runtime"
	"strconv"
)

var publicComputeSlots = make(chan struct{}, runtime.GOMAXPROCS(0))

// Four admitted per core, so three of them are waiting while one runs. A slot
// retires a full 1 MiB compile in about 1.8 s, so three waiters is about five
// and a half seconds of worst-case wait whatever the core count, because the
// ceiling scales with the bound.
const computeAdmittedPerSlot = 4

var publicComputeAdmitted = make(chan struct{}, computeAdmittedPerSlot*runtime.GOMAXPROCS(0))

// computeBusyCode is the machine-readable tag on a shed compile, so the canvas
// can tell "come back later" from "your manifest is wrong" without reading the
// message. Keep in sync with COMPUTE_BUSY_CODE in web/src/api.ts.
const computeBusyCode = "compute_busy"

// computeBusyRetryAfter is the measured drain of a full waiting room, rounded up.
const computeBusyRetryAfter = 6

// boundPublicCompute holds a slot for as long as the handler runs, and refuses
// past a bounded waiting room in front of it.
func boundPublicCompute(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case publicComputeAdmitted <- struct{}{}:
		default:
			writeComputeBusy(w)
			return
		}
		defer func() { <-publicComputeAdmitted }()
		publicComputeSlots <- struct{}{}
		defer func() { <-publicComputeSlots }()
		next(w, r)
	}
}

// writeComputeBusy answers a request the waiting room had no room for. It says
// nothing about the document, because nothing has read it: the body is still on
// the wire, which is why it refuses here and not further in.
func writeComputeBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", strconv.Itoa(computeBusyRetryAfter))
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{
		"error": "The compiler is busy, so this wasn't checked. Try again in " +
			strconv.Itoa(computeBusyRetryAfter) + " seconds.",
		"code": computeBusyCode,
	})
}
