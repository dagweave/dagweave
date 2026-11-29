package api

import (
	"net/http"
	"time"
)

// Transport deadlines for the public listener. Only the two that a long-lived
// stream never trips are set.
//
// ReadHeaderTimeout is the one that matters facing the internet: without it a
// client can open a socket, dribble one header byte a minute and hold a
// goroutine plus a file descriptor forever (Slowloris).
//
// IdleTimeout reclaims keep-alive connections between requests. An h2c
// connection is handed to the stream handler and never returns to the idle
// pool, so the connector's Commands stream is not measured by it.
//
// ReadTimeout and WriteTimeout stay zero. Both are whole-connection
// deadlines, and this listener carries the connector's server-stream and the
// browser's run-event SSE, so either deadline would sever a healthy stream on a
// timer. The cost is that a slow request body is still unbounded in time; the
// handlers bound it in bytes instead (maxBody, webhookMaxBody).
const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
)

// NewHTTPServer wraps a handler in the listener configuration the public
// address needs. It is a function so a test can assert the deadlines, instead of
// them living inline in main.
func NewHTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
	}
}
