// Log ingest from a connected cluster. With Loki's auth_enabled it honours
// X-Scope-OrgID, which selects a tenant and proves nothing, so a Loki published on
// a public address accepts writes against any tenant the caller names. This is the
// write side of the isolation logsource_loki.go already has on the read side: the
// cluster proves who it is with the key it enrolled, and the tenant is resolved
// from that here and not read off the request.
package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/dagweave/dagweave/store"
)

// logIngestAudience is the JWT `aud` on an assertion minted for pushing logs. It
// is not connectorAudience: an ingest assertion is long-lived enough to sit in a
// push loop, so one must never be presentable to the channel that dispatches work,
// and a channel assertion must not be usable to write logs.
const logIngestAudience = "dagweave-log-ingest"

// maxLogPushBytes caps one push. Vector batches to a megabyte by default and this
// leaves generous room over it; past here the caller is not shipping a batch.
const maxLogPushBytes = 8 << 20

// maxLogIngestTTL is how far ahead an ingest assertion's expiry may sit. Unlike a
// channel assertion this one is not spent by its jti, so the only thing bounding
// how long a captured copy keeps working is its expiry, and the connector picks
// that. A ceiling here is what turns that from a convention into a property.
const maxLogIngestTTL = 15 * time.Minute

// logIngestTimeout bounds the forward to Loki, well under the connector's own
// retry cadence so a stalled Loki surfaces as a retry and not a held handler.
const logIngestTimeout = 30 * time.Second

// LokiIngest terminates a connector's log push and forwards it to Loki under the
// tenant that connector belongs to.
//
// The one line that matters is the X-Scope-OrgID it sets. Everything else is a
// relay. The tenant comes from the connector row the assertion authenticated, so a
// cluster can only ever write into its own team's logs, and a caller that has
// proven nothing writes nowhere. Whatever tenant the request itself named is
// dropped: the outbound headers are an allowlist, not a copy.
type LokiIngest struct {
	pushURL    string
	connectors store.ConnectorStore
	client     *http.Client
	now        func() time.Time // injectable for tests; nil means time.Now
	// localGate turns away a machine whose owner has left the team, has a role that can't run workflows or has gone past its single sign-on limit; nil lets everyone in.
	localGate func(context.Context, store.Connector) error
}

// NewLokiIngest builds the ingest endpoint over the same LOKI_URL the log source
// and the usage sampler read, appending the push path itself so the three cannot
// point at different deployments.
func NewLokiIngest(lokiBaseURL string, connectors store.ConnectorStore) *LokiIngest {
	return &LokiIngest{
		pushURL:    strings.TrimRight(lokiBaseURL, "/") + "/loki/api/v1/push",
		connectors: connectors,
		client:     &http.Client{Timeout: logIngestTimeout},
	}
}

// ServeHTTP authenticates the pushing connector and forwards its body to Loki.
//
// Loki's own status comes back unchanged, because the connector is a retrying
// client and the retry decision is that status: a 429 or a 5xx has to stay a 429
// or a 5xx or the batch is dropped instead of resent.
//
// Nothing here is audited and nothing is counted. An audit row per batch would be
// a table growing with log volume, and a byte count kept here would be a second
// meter disagreeing with the one that reads Loki's own counters.
func (in *LokiIngest) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c, claims, err := verifyConnectorAssertion(in.connectors, r.Header.Get("Authorization"), logIngestAudience, in.now)
	if err == nil {
		err = withinIngestTTL(claims, in.clock())
	}
	if err != nil {
		writeError(w, http.StatusUnauthorized, err)
		return
	}
	if in.localGate != nil {
		if err := in.localGate(r.Context(), c); err != nil {
			writeError(w, http.StatusForbidden, err)
			return
		}
	}

	out, err := http.NewRequestWithContext(r.Context(), http.MethodPost, in.pushURL,
		http.MaxBytesReader(w, r.Body, maxLogPushBytes))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out.ContentLength = r.ContentLength
	// How the batch is framed and compressed; nothing else the caller sent is repeated.
	for _, h := range []string{"Content-Type", "Content-Encoding"} {
		if v := r.Header.Get(h); v != "" {
			out.Header.Set(h, v)
		}
	}
	out.Header.Set("X-Scope-OrgID", c.OwnerID)

	resp, err := in.client.Do(out)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, tooBig)
			return
		}
		writeError(w, http.StatusBadGateway, err)
		return
	}
	defer resp.Body.Close()

	// A relay should not be what runs out of memory on a reply it did not write.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}

// withinIngestTTL refuses a verified assertion that expires further ahead than
// maxLogIngestTTL. The signature check has already run, so this only ever refuses
// a connector's own over-long assertion, and the connector's answer is to mint a
// shorter one. The leeway is the same skew allowance the expiry check itself uses.
func withinIngestTTL(claims *jwt.RegisteredClaims, now time.Time) error {
	exp, err := claims.GetExpirationTime()
	if err != nil || exp == nil {
		return errors.New("assertion has no expiry")
	}
	if exp.After(now.Add(maxLogIngestTTL + connectorLeeway)) {
		return fmt.Errorf("assertion outlives the %s log-ingest ceiling", maxLogIngestTTL)
	}
	return nil
}

// clock is the time TTLs are measured against; nil Now means time.Now.
func (in *LokiIngest) clock() time.Time {
	if in.now != nil {
		return in.now()
	}
	return time.Now()
}
