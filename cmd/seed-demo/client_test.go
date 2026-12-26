package main

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// The seed signs in more often than the login throttle's burst allows. do waits
// out each 429 and sends the request again, for the server's Retry-After when
// it names one.
func TestDoWaitsOutTheLoginThrottle(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&hits, 1) <= 2 {
			w.Header().Set("Retry-After", "7")
			http.Error(w, "Too many tries.", http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	var waits []time.Duration
	pause = func(d time.Duration) { waits = append(waits, d) }
	defer func() { pause = time.Sleep }()

	var out struct{ OK bool }
	if err := newClient(srv.URL, "").do("POST", "/api/auth/login", map[string]string{"email": "a"}, &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || hits != 3 {
		t.Fatalf("ok=%v hits=%d, want a third attempt to succeed", out.OK, hits)
	}
	if len(waits) != 2 || waits[0] != 7*time.Second {
		t.Fatalf("waits=%v, want two waits of the Retry-After 7s", waits)
	}
}

func TestDoWithoutRetryAfterUsesTheLimiterRefill(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&hits, 1) == 1 {
			http.Error(w, "Too many tries.", http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	var waits []time.Duration
	pause = func(d time.Duration) { waits = append(waits, d) }
	defer func() { pause = time.Sleep }()

	if err := newClient(srv.URL, "").do("POST", "/x", nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(waits) != 1 || waits[0] != throttleWait {
		t.Fatalf("waits=%v, want one wait of %s", waits, throttleWait)
	}
}

// A limiter that never lets up fails the seed instead of hanging it.
func TestDoGivesUpOnAThrottleThatNeverEnds(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		http.Error(w, "Too many tries.", http.StatusTooManyRequests)
	}))
	defer srv.Close()
	pause = func(time.Duration) {}
	defer func() { pause = time.Sleep }()

	if err := newClient(srv.URL, "").do("POST", "/x", nil, nil); err == nil {
		t.Fatal("want an error once the retries run out")
	}
	if hits != maxThrottleRetries+1 {
		t.Fatalf("hits=%d, want %d", hits, maxThrottleRetries+1)
	}
}
