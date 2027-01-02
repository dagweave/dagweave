package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/dagweave/dagweave/store"
)

// webhookSecretHeader carries the per-trigger shared secret. The trigger id in
// the path is non-secret; authority is the secret, verified against the stored
// SHA-256 hash in constant time.
const webhookSecretHeader = "X-Dagweave-Webhook-Secret"

// Webhook rate-limit parameters, applied independently per-trigger-id and
// per-source-IP. Where each is spent is the point: byIP gates every request
// before any store read, byID is spent only when a request is refused, so a
// delivery that authenticates never asks it. The SNS receiver shares both the
// numbers and that division of labour.
const (
	webhookRatePerSec = rate.Limit(5)
	webhookBurst      = 15
)

// webhookMaxBody caps the pre-auth body read for the webhook receiver, well below
// the 1 MiB graph-IR limit (maxBody). After the caller authenticates, the body's
// top-level JSON fields are threaded into the run as parameters, so it also
// carries the event payload, but it stays a small control-plane event, and this
// cap doubles as the bound on that param payload. The id in the path is
// non-secret, so this is read before the caller is authenticated: keeping the cap
// small means an unauthenticated caller cannot make the server buffer a megabyte
// per request.
const webhookMaxBody = 64 << 10 // 64 KiB

// webhookDummyHash is a fixed 64-hex-char SHA-256 the not-found path compares a
// presented secret against, so an unknown id runs the same HashToken +
// constant-time compare the found-but-wrong-secret path does (timing uniformity).
var webhookDummyHash = store.HashToken("webhook-not-found")

// webhookLimiterMax caps the distinct keys tracked per bucket space. The id key
// is attacker-controlled: it comes from the URL path, and an id nobody has ever
// issued still gets a bucket, because refusing it is what charges one. So the map
// must be bounded or a flood of distinct ids would grow it without limit and OOM
// the process. keyedLimiter keeps two generations and drops the oldest when the
// active one exceeds this cap, so total tracked keys stay ~2x the cap. Evicting a
// bucket only forgets a refusal, which is a safe eviction. 8192 is far above real webhook usage.
const webhookLimiterMax = 8192

// keyedLimiter is a memory-bounded set of per-key token buckets. It is an
// approximate-LRU: a fresh generation collects new keys and, once it exceeds the
// cap, is demoted to prev (and a new empty generation started). A key seen in
// prev is promoted back to cur. This bounds memory without a background sweeper.
// The rate/burst/max are per-instance so the same structure backs both the
// webhook receiver and the auth (login/signup) throttle at different limits.
type keyedLimiter struct {
	mu    sync.Mutex
	rate  rate.Limit
	burst int
	max   int
	cur   map[string]*rate.Limiter
	prev  map[string]*rate.Limiter
}

func newKeyedLimiter(r rate.Limit, burst, max int) *keyedLimiter {
	return &keyedLimiter{
		rate:  r,
		burst: burst,
		max:   max,
		cur:   map[string]*rate.Limiter{},
		prev:  map[string]*rate.Limiter{},
	}
}

// maxLimiterKey bounds a bucket key's LENGTH. The map already bounds how many
// keys it holds, but not how big one is, and every key here is attacker-supplied:
// a login email out of a 1 MiB JSON body, a trigger id out of the URL. Sixteen
// thousand keys of a megabyte apiece is more memory than the box has. 256 is past
// the longest address RFC 5321 permits, so a real key is never touched.
const maxLimiterKey = 256

// boundKey substitutes a digest for anything oversized. Which key it is does not
// matter to a token bucket, only that the same input keeps landing on it.
func boundKey(key string) string {
	if len(key) <= maxLimiterKey {
		return key
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func (k *keyedLimiter) allow(key string) bool {
	key = boundKey(key)
	k.mu.Lock()
	defer k.mu.Unlock()
	lim, ok := k.cur[key]
	if !ok {
		if lim, ok = k.prev[key]; !ok {
			lim = rate.NewLimiter(k.rate, k.burst)
		}
		k.cur[key] = lim
		if len(k.cur) > k.max {
			k.prev = k.cur
			k.cur = map[string]*rate.Limiter{}
		}
	}
	return lim.Allow()
}

// Signed-webhook headers (opt-in replay protection). A signed trigger carries a
// plaintext HMAC key; the caller signs "timestamp.rawBody" and sends the two
// headers below instead of the plain bearer secret.
const (
	webhookTimestampHeader = "X-Dagweave-Timestamp"
	webhookSignatureHeader = "X-Dagweave-Signature-256"
)

// webhookNonceWindow is the accepted timestamp skew AND the nonce retention. A
// signed request is rejected if its timestamp is outside ±window; within the
// window each (trigger, signature) may be accepted at most once.
const webhookNonceWindow = 300 * time.Second

// errNoWebhookNonceStore is what a signed trigger, and the GitHub
// App receiver, answers with when the trigger store carries no spend-once seam.
// Both shipped stores implement it and store asserts that at compile time, so
// this is a third store arriving without one rather than a state production can
// reach. Refusing beats falling back to a per-process map, which is the bug this
// replaced in both receivers.
var errNoWebhookNonceStore = errors.New("no shared spend-once record behind signed webhooks")

// errReplayCheckUnavailable is what an authenticated caller is told when the
// record cannot be reached. Not the uniform 404: a sender told "not found" stops
// retrying and eventually disables the hook, and we cannot say it was a replay.
var errReplayCheckUnavailable = errors.New("replay check temporarily unavailable")

// webhookLimiter holds per-key token buckets keyed separately by trigger id and
// by source IP. Both maps are memory-bounded (see keyedLimiter) since the id key
// is unauthenticated and attacker-controlled. Both receivers now spend them the
// same way: byIP up front, byID only on a refusal, through refuseWebhook and
// refuseSNS respectively.
type webhookLimiter struct {
	byID *keyedLimiter
	byIP *keyedLimiter
}

func newWebhookLimiter() *webhookLimiter {
	return &webhookLimiter{
		byID: newKeyedLimiter(webhookRatePerSec, webhookBurst, webhookLimiterMax),
		byIP: newKeyedLimiter(webhookRatePerSec, webhookBurst, webhookLimiterMax),
	}
}

// webhookHandler is the unauthenticated webhook receiver, mounted in OuterHandler
// so it bypasses the browser CSRF + session gates. It authenticates each request
// with the per-trigger secret and dispatches a run on success.
//
// Validation order (cheapest/safest first):
//  1. rate-limit per-source-IP                            -> 429
//  2. bound the request body                              -> 413 if oversized
//  3. look up the trigger unscoped; absent / not a webhook -> refuseWebhook
//  4. constant-time compare of HashToken(presented secret) vs the stored hash;
//     mismatch                                            -> refuseWebhook
//     then a disabled trigger                             -> 409
//  5. dispatchRun (which re-validates the connector owner + enrolled) -> 202
//
// The per-trigger bucket is missing from that list because it is not a gate any
// more. It is spent inside refuseWebhook, past the credential check, so nothing
// an unauthenticated caller sends stands between a real delivery and its run.
// Step 1 is what bounds the body read, the lookup and the MAC for everyone else.
// Unknown id, wrong type, bad secret and a replayed signature are all
// indistinguishable (the same 404, or the same 429 once the bucket is empty), so
// a trigger id cannot be enumerated. No DB write happens before the secret validates.
func (s *Server) webhookHandler() http.HandlerFunc {
	limiter := newWebhookLimiter()
	// Resolved once at mount time, where a process-local cache would otherwise be built.
	nonces, haveNonces := s.Triggers.(store.WebhookNonceStore)
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")

		// (1) Per-source rate limit before any work. refuseWebhook spends the per-trigger one.
		if !limiter.byIP.allow(s.rateLimitIP(r)) {
			writeError(w, http.StatusTooManyRequests, errors.New("rate limited"))
			return
		}

		// (2) Bound the body. We read one byte past the cap to detect an oversized
		//     payload and reject it and not silently truncate. The body verifies a
		//     signed trigger's HMAC (the plain secret travels in a header) and, post-auth,
		//     becomes the run's event parameters. The cap (webhookMaxBody) is small so
		//     this pre-auth read cannot be used to make the server buffer a megabyte.
		body, err := io.ReadAll(io.LimitReader(r.Body, webhookMaxBody+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, errors.New("could not read body"))
			return
		}
		if len(body) > webhookMaxBody {
			writeError(w, http.StatusRequestEntityTooLarge, errors.New("payload too large"))
			return
		}

		// (3) Unscoped lookup. Anything that is not a webhook is a 404.
		t, err := s.Triggers.GetTriggerByID(id)
		if err != nil || t.Type != store.TriggerTypeWebhook {
			// Run the same HashToken + constant-time compare the found-but-wrong-secret
			// path (4) does, so an unknown id and a known id with a bad secret are
			// indistinguishable by response latency, not only by the uniform 404.
			presented := store.HashToken(r.Header.Get(webhookSecretHeader))
			_ = subtle.ConstantTimeCompare([]byte(presented), []byte(webhookDummyHash))
			refuseWebhook(w, limiter, id)
			return
		}

		// (4) Authenticate. Signed triggers require a valid HMAC + fresh,
		//     non-replayed timestamp; unsigned triggers keep the plain bearer-secret
		//     path unchanged. Every failure here is the SAME uniform 404 as an
		//     unknown id, preserving non-enumerability.
		//     The 503s below need the HMAC to have verified first, so they leak nothing.
		if t.SigningKey != "" {
			if !haveNonces {
				writeError(w, http.StatusServiceUnavailable, errNoWebhookNonceStore)
				return
			}
			ok, err := verifyWebhookSignature(r, body, t.ID, t.SigningKey, nonces, time.Now())
			if err != nil {
				log.Printf("webhook %s: spend nonce: %v", t.ID, err)
				writeError(w, http.StatusServiceUnavailable, errReplayCheckUnavailable)
				return
			}
			if !ok {
				refuseWebhook(w, limiter, id)
				return
			}
		} else {
			presented := store.HashToken(r.Header.Get(webhookSecretHeader))
			if subtle.ConstantTimeCompare([]byte(presented), []byte(t.SecretHash)) != 1 {
				refuseWebhook(w, limiter, id)
				return
			}
		}

		// Only past the credential, so a stranger still reads a disabled webhook as a wrong URL.
		if !t.Enabled {
			writeError(w, http.StatusConflict, errTriggerOff)
			return
		}

		// (5) Dispatch. dispatchRun re-validates the connector owner + enrolled, so a
		//     stale/disabled connector fails here, after the secret has proven the
		//     caller, so the failure need not be a uniform 404.
		// System/event path: no caller session, so nil team ids keep deploy-time WFT
		// resolution owner-exact. The authenticated body's
		// top-level fields ride through as run parameters.
		runID, err := s.dispatchRun(t.OwnerID, t.WorkflowID, t.ConnectorID, t.Namespace, t.ArgoInstanceID, t.ID, "webhook", "", nil, webhookPayloadParams(body), nil, false, nil)
		s.auditDispatch(r, t.OwnerID, t.WorkflowID, t.ID, "webhook", runID, err, nil)
		if err != nil {
			// Surface the fire failure on the trigger (e.g. its connector went offline)
			// so it is visible in the UI instead of only living in a swallowed 503.
			s.recordTriggerFire(t.ID, err)
			writeError(w, http.StatusServiceUnavailable, errors.New("could not dispatch run"))
			return
		}
		s.recordTriggerFire(t.ID, nil)
		writeJSON(w, http.StatusAccepted, map[string]string{"runId": runID})
	}
}

// webhookNotFound writes the uniform 404 shared by unknown, wrong-type and
// bad-secret requests, disabled or not. Keeping it identical is what makes trigger ids
// non-enumerable.
func webhookNotFound(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, errors.New("not found"))
}

// refuseWebhook is the receiver's only refusal, and the only place the per-trigger
// bucket is spent. It is not charged in front of the handler on an id out of
// the URL, which would make a budget a stranger could empty into an off switch for
// somebody else's endpoint, like a login lockout with a different key. There
// is no owner sign-in here to move the charge behind, so it moves behind the
// credential instead: the signature for a signed trigger, the bearer secret for an
// unsigned one. A delivery that passes never asks the bucket, so nothing a stranger
// sends can drain it out from under one, and what the bucket now bounds is how fast
// an invalid caller is told no. Every refusal comes through here and spends the
// same key at the same point, or the 429 would arrive sooner for an id that exists
// and say so.
func refuseWebhook(w http.ResponseWriter, limiter *webhookLimiter, id string) {
	if !limiter.byID.allow(id) {
		writeError(w, http.StatusTooManyRequests, errors.New("rate limited"))
		return
	}
	webhookNotFound(w)
}

// webhookPayloadParams turns a webhook's request body into the run's runtime
// parameters, so a workflow can read the delivered event (e.g. a body of
// {"region":"eu-west"} lets the workflow read {{workflow.parameters.region}}).
// Only a top-level JSON object is considered, and only its scalar fields
// (string / number / bool) become params; an Argo parameter value is a string, so
// a nested object or array has no parameter form and is skipped. A body that is
// empty, not JSON, or not an object yields nil, keeping a param-free dispatch
// byte-identical (mirrors snsNotificationParams). The body is already size-bounded
// by webhookMaxBody and is only mapped here, after the secret has authenticated the
// caller.
func webhookPayloadParams(body []byte) map[string]string {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	// UseNumber keeps a numeric field's exact token (no float rounding of large
	// ints) as a json.Number string; a non-object body fails to decode into a map
	// and returns nil.
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		return nil
	}
	params := map[string]string{}
	for k, v := range raw {
		switch t := v.(type) {
		case string:
			params[k] = t
		case json.Number:
			params[k] = t.String()
		case bool:
			params[k] = strconv.FormatBool(t)
		}
		// null, nested object, and array carry no scalar param value: skipped.
	}
	if len(params) == 0 {
		return nil
	}
	return params
}

// verifyWebhookSignature checks the HMAC-SHA256 over "timestamp.rawBody", the
// ±window freshness of the timestamp, and single-use of the signature against the
// shared nonce record. False with a nil error is a refusal the caller maps to the
// uniform 404; a non-nil error means the record was unreachable, nothing may be
// concluded, and the caller must not let the delivery through. The nonce is spent
// LAST, only after the MAC verifies, so a caller holding no key cannot write a
// row. It names the decoded MAC and not the header text, because "sha256=" is
// optional and hex decodes in either case, so one signature has several spellings
// and keying on the raw header made all but the first spelling a free replay.
func verifyWebhookSignature(r *http.Request, body []byte, triggerID, key string,
	nonces store.WebhookNonceStore, now time.Time) (bool, error) {

	tsStr := r.Header.Get(webhookTimestampHeader)
	sigHdr := r.Header.Get(webhookSignatureHeader)
	if tsStr == "" || sigHdr == "" {
		return false, nil
	}
	tsSec, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return false, nil
	}
	ts := time.Unix(tsSec, 0)
	if d := now.Sub(ts); d > webhookNonceWindow || d < -webhookNonceWindow {
		return false, nil // stale or too far in the future
	}
	// Decode the presented hex (strip the "sha256=" prefix) to raw bytes.
	presented, err := hex.DecodeString(strings.TrimPrefix(sigHdr, "sha256="))
	if err != nil {
		return false, nil
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(tsStr))
	mac.Write([]byte("."))
	mac.Write(body)
	expected := mac.Sum(nil)
	if subtle.ConstantTimeCompare(presented, expected) != 1 {
		return false, nil
	}
	// Held until this timestamp leaves the window, past which the check above refuses it anyway.
	nonce := triggerID + "\n" + hex.EncodeToString(presented)
	if err := nonces.ConsumeWebhookNonce(nonce, ts.Add(webhookNonceWindow)); err != nil {
		if errors.Is(err, store.ErrReplayedNonce) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// sourceIP extracts the real client IP for per-IP rate limiting and audit. It is
// the transport peer (RemoteAddr) unless that peer is a configured trusted proxy,
// in which case the client is the right-most X-Forwarded-For hop that is not
// itself a trusted proxy.
//
// This matters behind an ingress proxy: RemoteAddr is then always the proxy's IP,
// so a per-source-IP limiter would put every external client in one bucket and
// audit IPs would be the proxy's. Trust is explicit: X-Forwarded-For is consulted
// only when the direct peer's IP is inside one of the operator-configured
// TrustedProxies CIDRs (the TRUSTED_PROXIES env var). With none configured (the
// default) XFF is never trusted and RemoteAddr is used, so a directly-exposed api
// cannot be spoofed by a forged header. We take the right-most untrusted hop
// (walking the chain inward from the trust boundary, skipping our own proxy hops),
// and not the left-most: a client appends to XFF, it cannot replace it, so the
// left-most entry is client-forgeable while the address our proxy observed sits to
// the right of everything the client sent.
func (s *Server) sourceIP(r *http.Request) string {
	// A cron or trigger fire audits itself with no request behind it, so there is no peer to name.
	if r == nil {
		return ""
	}
	return clientIP(peerHost(r), r.Header.Get("X-Forwarded-For"), s.trustedProxy)
}

// peerHost is the transport peer's bare address. No header the caller sends changes it.
func peerHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// unverifiedForwardedFor returns the X-Forwarded-For sourceIP refused to read. A peer
// outside TRUSTED_PROXIES that forwards for somebody is what the unset variable looks
// like from inside a request, and the address about to be recorded is that peer's own.
// Empty when no chain arrived, or when the peer is trusted and sourceIP already used it.
func (s *Server) unverifiedForwardedFor(r *http.Request) string {
	if r == nil || s.trustedProxy(peerHost(r)) {
		return ""
	}
	return r.Header.Get("X-Forwarded-For")
}

// clientIP walks the forwarded chain right to left and returns the first hop
// nothing trusted vouches for. Shared so the ConnectRPC surface cannot answer
// this question differently from the HTTP one.
func clientIP(peerHost, xff string, trusted func(string) bool) string {
	if !trusted(peerHost) {
		return peerHost
	}
	if xff == "" {
		return peerHost
	}
	parts := strings.Split(xff, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		hop := strings.TrimSpace(parts[i])
		if net.ParseIP(hop) == nil {
			return peerHost // a malformed hop: fall back to the peer rather than trust junk
		}
		if !trusted(hop) {
			return hop
		}
	}
	return peerHost // every hop was a trusted proxy; the peer is the best we have
}

// rateLimitIP is sourceIP bucketed for throttling. Audit records the exact
// address; a limiter must not, because one IPv6 allocation is a /64 and
// a per-address bucket hands the attacker 2^64 free buckets to rotate through.
// IPv4 has no equivalent slack, so it keys on the address itself.
func (s *Server) rateLimitIP(r *http.Request) string {
	return rateLimitIPKey(s.sourceIP(r))
}

func rateLimitIPKey(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil || parsed.To4() != nil {
		return ip
	}
	return parsed.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// trustedProxyBlocks bound what a TRUSTED_PROXIES entry may name: loopback,
// RFC1918, RFC6598 carrier-grade NAT, link-local, and their IPv6 equivalents. A
// globally routable range is refused because it is never a proxy we alone
// control: Cloudflare's egress ranges are shared with every other Cloudflare
// user, so naming them trusts all of them, and a proxy on a public address
// is one the public can also reach.
var trustedProxyBlocks = mustBlocks(
	"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",
	"100.64.0.0/10", "169.254.0.0/16",
	"::1/128", "fc00::/7", "fe80::/10",
)

func mustBlocks(cidrs ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic("trustedProxyBlocks: " + c + ": " + err.Error())
		}
		out = append(out, n)
	}
	return out
}

// ParseTrustedProxies turns the TRUSTED_PROXIES entries into the CIDRs sourceIP
// honours, refusing every value that would move the trust boundary. The
// caller is expected to make a rejection fatal: a wrong value here throws no
// error at request time, it hands the caller a fresh rate-limit bucket per
// request and an audit IP of their choosing, and nothing downstream notices.
// An empty list is the safe default and is not an error.
func ParseTrustedProxies(entries []string) ([]*net.IPNet, error) {
	var out []*net.IPNet
	for _, e := range entries {
		ip, n, err := net.ParseCIDR(e)
		if err != nil {
			if bare := net.ParseIP(e); bare != nil {
				return nil, fmt.Errorf("entry %q is a bare address, not a CIDR: write %s/%d", e, e, hostBits(bare))
			}
			return nil, fmt.Errorf("entry %q is not a CIDR: %w", e, err)
		}
		if !ip.Equal(n.IP) {
			return nil, fmt.Errorf("entry %q has host bits set, so it does not mean what it looks like: write %s for the network or %s/%d for that one host", e, n.String(), ip.String(), hostBits(ip))
		}
		if !withinTrustedProxyBlocks(n) {
			return nil, fmt.Errorf("entry %q is globally routable, and a range reachable from the internet is not a proxy we control: trust the private or loopback address the proxy reaches us on instead", e)
		}
		out = append(out, n)
	}
	return out, nil
}

// hostBits is the prefix length that names a single host in ip's family.
func hostBits(ip net.IP) int {
	if ip.To4() != nil {
		return 32
	}
	return 128
}

// withinTrustedProxyBlocks reports whether every address n covers sits inside one
// of the blocks. Comparing prefix lengths as well as the network address is what
// stops 0.0.0.0/0 and ::/0, which contain a permitted block rather than sit in one.
func withinTrustedProxyBlocks(n *net.IPNet) bool {
	ones, bits := n.Mask.Size()
	for _, b := range trustedProxyBlocks {
		blockOnes, blockBits := b.Mask.Size()
		if blockBits != bits || ones < blockOnes {
			continue
		}
		if b.Contains(n.IP) {
			return true
		}
	}
	return false
}

// trustedProxy reports whether ip (a bare host, no port) falls inside one of the
// configured trusted-proxy CIDRs. Empty config (the default) never trusts, so
// X-Forwarded-For is ignored unless the operator opts in.
func (s *Server) trustedProxy(ip string) bool {
	return trustedProxyIn(s.TrustedProxies, ip)
}

func trustedProxyIn(nets []*net.IPNet, ip string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, n := range nets {
		if n.Contains(parsed) {
			return true
		}
	}
	return false
}
