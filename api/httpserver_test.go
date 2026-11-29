package api

import (
	"net/http"
	"testing"
)

// TestNewHTTPServerBoundsTheHandshake: facing the internet, a client that opens
// a socket and dribbles one header byte a minute holds a goroutine and a file
// descriptor for as long as it likes unless a header deadline cuts it off.
func TestNewHTTPServerBoundsTheHandshake(t *testing.T) {
	srv := NewHTTPServer(":8080", http.NotFoundHandler())

	if srv.ReadHeaderTimeout <= 0 {
		t.Error("ReadHeaderTimeout is unset: a stalled request line is free to hold a connection forever")
	}
	if srv.IdleTimeout <= 0 {
		t.Error("IdleTimeout is unset: keep-alive connections are never reclaimed")
	}
}

// TestNewHTTPServerLeavesStreamsAlone: ReadTimeout and WriteTimeout are
// whole-connection deadlines. This listener carries the connector's Commands
// server-stream and the browser's run-event SSE, so either one severs a healthy
// stream on a timer. Adding them looks like hardening and is an outage.
func TestNewHTTPServerLeavesStreamsAlone(t *testing.T) {
	srv := NewHTTPServer(":8080", http.NotFoundHandler())

	if srv.ReadTimeout != 0 {
		t.Errorf("ReadTimeout = %v, want 0: it would cut the connector's Commands stream", srv.ReadTimeout)
	}
	if srv.WriteTimeout != 0 {
		t.Errorf("WriteTimeout = %v, want 0: it would cut run-event SSE mid-run", srv.WriteTimeout)
	}
}
