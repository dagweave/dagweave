package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestPublicComputeIsBounded: an unauthenticated POST to decompile is the
// cheapest way to spend the host's memory, so what has to be bounded is the
// route as mounted, not a helper a future route can forget to call. This
// occupies every slot, then asserts the mounted route cannot start until one
// comes free.
func TestPublicComputeIsBounded(t *testing.T) {
	for _, target := range []string{"/api/decompile", "/api/compile"} {
		t.Run(target, func(t *testing.T) {
			s := productionConfigServer(t)
			mux := s.browserMux()

			held := cap(publicComputeSlots)
			for i := 0; i < held; i++ {
				publicComputeSlots <- struct{}{}
			}
			freed := 0
			defer func() {
				for i := freed; i < held; i++ {
					<-publicComputeSlots
				}
			}()

			answered := make(chan int, 1)
			go func() {
				req := httptest.NewRequest(http.MethodPost, target, strings.NewReader("{}"))
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, req)
				answered <- w.Code
			}()

			select {
			case code := <-answered:
				t.Fatalf("POST %s answered %d with every compute slot held: the route is not behind boundPublicCompute, so an anonymous caller can hold as much heap as it can open sockets", target, code)
			case <-time.After(100 * time.Millisecond):
			}

			<-publicComputeSlots
			freed = 1
			select {
			case <-answered:
			case <-time.After(5 * time.Second):
				t.Fatal("a freed slot did not let the waiting request through")
			}
		})
	}
}

// The cap is the ceiling on how much heap an anonymous caller can hold at once,
// so raising it past the core count is a change to that ceiling.
func TestPublicComputeCapIsOneSlotPerCore(t *testing.T) {
	if got, want := cap(publicComputeSlots), runtime.GOMAXPROCS(0); got > want {
		t.Fatalf("%d compute slots on a %d-core box: at about 100 MiB of heap each that is %d MiB an anonymous caller can hold", got, want, got*100)
	}
}

// The waiting room bounds the queue. With it full, the next caller has to be told
// to come back instead of joining a queue nothing bounds, so this occupies every
// admitted place and drives the mounted route again.
func TestTheWaitingRoomHasACeiling(t *testing.T) {
	for _, target := range []string{"/api/decompile", "/api/compile"} {
		t.Run(target, func(t *testing.T) {
			s := productionConfigServer(t)
			mux := s.browserMux()

			admitted := cap(publicComputeAdmitted)
			for i := 0; i < admitted; i++ {
				publicComputeAdmitted <- struct{}{}
			}
			defer func() {
				for i := 0; i < admitted; i++ {
					<-publicComputeAdmitted
				}
			}()

			answered := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				req := httptest.NewRequest(http.MethodPost, target, strings.NewReader("{}"))
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, req)
				answered <- w
			}()

			var w *httptest.ResponseRecorder
			select {
			case w = <-answered:
			case <-time.After(5 * time.Second):
				t.Fatalf("POST %s with all %d places taken never answered: the waiting room has no ceiling, so an anonymous caller can queue as many as it can open sockets", target, admitted)
			}
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("POST %s with all %d places taken answered %d, want 503", target, admitted, w.Code)
			}
			var body struct{ Error, Code string }
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("shed answer is not JSON (%q): %v", w.Body, err)
			}
			if body.Code != computeBusyCode {
				t.Fatalf("shed answer carries code %q, want %q: the canvas reads the code to tell a busy server from a broken manifest", body.Code, computeBusyCode)
			}
			if w.Header().Get("Retry-After") == "" {
				t.Fatal("shed answer carries no Retry-After, so the caller is not told when to come back")
			}
		})
	}
}

// A shed request must not read a byte of the document, or the refusal costs what
// it is meant to avoid. Over real TCP with a full-size body, because that is where
// answering before reading either works or resets the connection.
func TestAShedCompileAnswersBeforeReadingTheBody(t *testing.T) {
	s := productionConfigServer(t)
	srv := httptest.NewServer(s.browserMux())
	defer srv.Close()

	admitted := cap(publicComputeAdmitted)
	for i := 0; i < admitted; i++ {
		publicComputeAdmitted <- struct{}{}
	}
	defer func() {
		for i := 0; i < admitted; i++ {
			<-publicComputeAdmitted
		}
	}()

	body := canvasIR(4300)
	if len(body) < maxBody/2 {
		t.Fatalf("the probe body is %d B, too small to be the case that resets", len(body))
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Post(srv.URL+"/api/compile", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("a shed %d-byte POST failed at the transport (%v), so the caller reads a network error rather than the refusal", len(body), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("POST of %d B answered %d, want 503", len(body), resp.StatusCode)
	}
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the shed answer: %v", err)
	}
	var parsed struct{ Error, Code string }
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("shed answer is not JSON (%q): %v", out, err)
	}
	if parsed.Code != computeBusyCode {
		t.Fatalf("shed answer carries code %q, want %q", parsed.Code, computeBusyCode)
	}
}

// The ceiling is what an anonymous caller can hold in the waiting room and how
// long the last one admitted waits, so raising it changes both numbers. Four per
// slot, the literal here so the constant and the test cannot move together.
func TestTheWaitingRoomCeilingIsFourPerSlot(t *testing.T) {
	slots := cap(publicComputeSlots)
	if got := cap(publicComputeAdmitted); got > 4*slots {
		t.Fatalf("%d admitted places over %d slots: at about 161 KiB of host memory each that is %d KiB an anonymous caller can hold waiting, and the last one admitted waits %d slot-times, about %ds at a full 1 MiB body",
			got, slots, got*161, got/slots, got/slots*2)
	}
}
