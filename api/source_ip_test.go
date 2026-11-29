package api

import (
	"context"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// forwardedHeaderSpellings are the header names kept out of Go source, quoted because the words
// themselves belong in comments and it is the string literal that turns into a read.
var forwardedHeaderSpellings = []string{
	`"CF-Connecting-IP"`, `"Cf-Connecting-Ip"`,
	`"True-Client-IP"`, `"True-Client-Ip"`,
	`"X-Real-IP"`, `"X-Real-Ip"`,
	`"Forwarded"`,
}

// goFileFloor pins how many files the scan has to reach. A walk that stopped matching
// would read nothing and pass.
const goFileFloor = 180

// TestNoGoTierReadsASecondForwardedHeader: the CF-Connecting-IP read belongs to nginx, which holds
// the Cloudflare connection and can tell a request that came through Cloudflare from one that went
// around it. Go holds neither fact, so a second Header.Get here would give a caller its own address
// on anything that reached the origin directly. sourceIP reads one header, and review rarely
// spots a second.
func TestNoGoTierReadsASecondForwardedHeader(t *testing.T) {
	scanned := 0
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "gen", "node_modules":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		scanned++
		for _, spelling := range forwardedHeaderSpellings {
			if strings.Contains(string(b), spelling) {
				t.Errorf("%s names %s: only X-Forwarded-For is read in Go, and only from inside TRUSTED_PROXIES", path, spelling)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if scanned < goFileFloor {
		t.Fatalf("scanned %d Go files, want at least %d: the walk stopped finding them, so passing means nothing", scanned, goFileFloor)
	}
}

// mustCIDRs parses CIDR strings into IPNets for the trusted-proxy config. An
// empty list yields nil (no proxy trusted), matching the server default.
func mustCIDRs(t *testing.T, cidrs ...string) []*net.IPNet {
	t.Helper()
	var out []*net.IPNet
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			t.Fatalf("bad CIDR %q: %v", c, err)
		}
		out = append(out, n)
	}
	return out
}

func TestSourceIP(t *testing.T) {
	mk := func(remote, xff string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = remote
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		return r
	}
	cases := []struct {
		name, remote, xff, want string
		trusted                 []string
	}{
		// No trusted proxies configured (the default): X-Forwarded-For is never
		// honoured, even from a private peer, so a forged header cannot spoof
		// the client IP and every request keys on the transport peer.
		{"no config ignores XFF from private peer", "172.20.0.100:5555", "9.9.9.9", "172.20.0.100", nil},
		{"no config ignores XFF from public peer", "203.0.113.9:1234", "1.2.3.4", "203.0.113.9", nil},

		// An untrusted (here public) direct peer is ignored even when a CIDR is
		// configured, so a client that forges XFF against a directly-exposed api
		// cannot spoof its IP.
		{"untrusted public peer ignores XFF", "203.0.113.9:1234", "1.2.3.4", "203.0.113.9", []string{"172.16.0.0/12"}},

		// Behind a trusted proxy the real client is the right-most XFF hop the proxy
		// observed, not the left-most client-supplied one.
		{"trusted proxy uses right-most hop", "172.20.0.100:5555", "9.9.9.9, 8.8.8.8", "8.8.8.8", []string{"172.16.0.0/12"}},
		{"forged leading XFF ignored, right-most used", "172.20.0.100:5555", "evil, 8.8.8.8", "8.8.8.8", []string{"172.16.0.0/12"}},

		// A chain of trusted proxies is skipped from the right to the first untrusted
		// hop, the real client at the trust boundary.
		{"skips trusted hops to first untrusted", "172.20.0.100:5555", "8.8.8.8, 172.20.0.9, 172.20.0.10", "8.8.8.8", []string{"172.16.0.0/12"}},

		{"trusted proxy no XFF uses peer", "172.20.0.100:5555", "", "172.20.0.100", []string{"172.16.0.0/12"}},
		{"loopback trusted only when configured", "127.0.0.1:9", "8.8.8.8", "8.8.8.8", []string{"127.0.0.0/8"}},

		// A garbage right-most hop falls back to the peer rather than trusting junk.
		{"invalid right-most hop falls back to peer", "172.20.0.100:5555", "8.8.8.8, junk", "172.20.0.100", []string{"172.16.0.0/12"}},
	}
	for _, c := range cases {
		s := &Server{TrustedProxies: mustCIDRs(t, c.trusted...)}
		if got := s.sourceIP(mk(c.remote, c.xff)); got != c.want {
			t.Errorf("%s: sourceIP=%q, want %q", c.name, got, c.want)
		}
	}
}

// TestRateLimitIPBucketsIPv6ByPrefix: audit wants the exact address, a limiter must not have it. One
// IPv6 user holds a /64, so a bucket per address is 2^64 free buckets and no limit at all; IPv4 has
// no such slack and stays whole.
func TestRateLimitIPBucketsIPv6ByPrefix(t *testing.T) {
	s := &Server{}
	key := func(remote string) string {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = remote
		return s.rateLimitIP(r)
	}

	same := key("[2001:db8:1:2::1]:443")
	rotated := key("[2001:db8:1:2:dead:beef:1:9]:443")
	if same != rotated {
		t.Errorf("two addresses in one /64 landed in different buckets: %q vs %q", same, rotated)
	}

	if neighbour := key("[2001:db8:1:3::1]:443"); neighbour == same {
		t.Errorf("a neighbouring /64 shares the bucket %q, which throttles innocent networks", same)
	}

	if a, b := key("198.51.100.1:80"), key("198.51.100.2:80"); a == b {
		t.Errorf("two IPv4 addresses collapsed into one bucket %q", a)
	}
	if got := key("198.51.100.1:80"); got != "198.51.100.1" {
		t.Errorf("IPv4 key = %q, want the bare address", got)
	}
}

// forgedLogin is a wrong-password login from peer claiming to come from client.
// The email differs per call so the per-account bucket can never be the thing
// that produces a 429, leaving only the per-IP one.
func forgedLogin(s *Server, i int, peer, client string) int {
	r := credsReq("/api/auth/login", fmt.Sprintf("u%d@test", i), "wrong-password")
	r.RemoteAddr = peer
	if client != "" {
		r.Header.Set("X-Forwarded-For", client)
	}
	w := httptest.NewRecorder()
	s.login(w, r)
	return w.Code
}

// TestSpoofedForwardedForCannotMoveTheBucket: a caller that is not a trusted proxy can name any client
// address and must still be charged to the address it connected from. Otherwise every per-IP limit
// is one header away from unlimited.
func TestSpoofedForwardedForCannotMoveTheBucket(t *testing.T) {
	s, _ := authServer()
	// Trust is configured and the caller is outside it: the shape behind a proxy.
	s.TrustedProxies = mustCIDRs(t, "127.0.0.0/8")

	for i := 0; i < authBurst+5; i++ {
		code := forgedLogin(s, i, "203.0.113.9:1234", fmt.Sprintf("198.51.100.%d", i+1))
		if code == http.StatusTooManyRequests {
			return
		}
		if code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status %d, want 401 or 429", i, code)
		}
	}
	t.Fatalf("%d logins from one untrusted address were never throttled: a forged X-Forwarded-For bought a fresh bucket every request", authBurst+5)
}

// TestTrustedProxyBucketsTheRealClient: behind a proxy we trust, the bucket has to follow the client
// the proxy named. Drain one client, then check the next client through the same proxy is still
// served, which only holds if the two have separate buckets.
func TestTrustedProxyBucketsTheRealClient(t *testing.T) {
	s, _ := authServer()
	s.TrustedProxies = mustCIDRs(t, "127.0.0.0/8")

	throttled := false
	for i := 0; i < authBurst+5; i++ {
		if forgedLogin(s, i, "127.0.0.1:5555", "198.51.100.1") == http.StatusTooManyRequests {
			throttled = true
			break
		}
	}
	if !throttled {
		t.Fatalf("one client behind a trusted proxy survived %d attempts unthrottled", authBurst+5)
	}

	if code := forgedLogin(s, 999, "127.0.0.1:5555", "198.51.100.2"); code == http.StatusTooManyRequests {
		t.Fatalf("a second client behind the same trusted proxy got a 429 it did not earn: the bucket is keyed on the proxy, so one noisy client throttles everybody")
	}
}

// TestTrustedProxyStillMasksIPv6ToThePrefix: the /64 masking applies to the transport peer. Behind a
// trusted proxy the address arrives in a header, and the 2^64 buckets the mask closes reopen unless
// the two compose.
func TestTrustedProxyStillMasksIPv6ToThePrefix(t *testing.T) {
	s, _ := authServer()
	s.TrustedProxies = mustCIDRs(t, "127.0.0.0/8")

	for i := 0; i < authBurst+5; i++ {
		code := forgedLogin(s, i, "127.0.0.1:5555", fmt.Sprintf("2001:db8::%x", i+1))
		if code == http.StatusTooManyRequests {
			return
		}
		if code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status %d, want 401 or 429", i, code)
		}
	}
	t.Fatalf("%d logins from one IPv6 /64 named in X-Forwarded-For were never throttled", authBurst+5)
}

// auditedLogin runs a successful login from peer claiming client and returns the
// address the audit trail kept.
func auditedLogin(t *testing.T, trusted []string, peer, client string) string {
	t.Helper()
	s, as, aud := auditAuthServer()
	s.TrustedProxies = mustCIDRs(t, trusted...)
	seedUser(t, as, "user@test", "correct-horse")
	u, _ := as.UserByEmail(context.Background(), "user@test")

	r := credsReq("/api/auth/login", "user@test", "correct-horse")
	r.RemoteAddr = peer
	r.Header.Set("X-Forwarded-For", client)
	w := httptest.NewRecorder()
	s.login(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("login status %d, want 200", w.Code)
	}
	return onlyEvent(t, aud, u.ID).ActorIP
}

// TestSpoofedForwardedForCannotMoveTheAuditIP: an audit row naming an address
// the actor chose is worse than one naming no address, because it reads as
// evidence. An untrusted caller's claim is not evidence of anything.
func TestSpoofedForwardedForCannotMoveTheAuditIP(t *testing.T) {
	got := auditedLogin(t, []string{"127.0.0.0/8"}, "203.0.113.9:1234", "198.51.100.7")
	if got != "203.0.113.9" {
		t.Fatalf("audit kept %q, the address the caller asked for, instead of 203.0.113.9, the one it connected from", got)
	}
}

// TestTrustedProxyAuditsTheRealClient: behind the proxy the audit row has to name the browser, not
// the hop in front of the API, or every row carries the same useless address.
func TestTrustedProxyAuditsTheRealClient(t *testing.T) {
	got := auditedLogin(t, []string{"127.0.0.0/8"}, "127.0.0.1:5555", "198.51.100.7")
	if got != "198.51.100.7" {
		t.Fatalf("audit kept %q, want 198.51.100.7: behind a trusted proxy every row names the proxy and none of them name the client", got)
	}
}

// TestParseTrustedProxiesRefusesWhatItCannotHonour: a wrong value should die here, where somebody
// is watching a boot log, and not at request time, where nothing complains.
func TestParseTrustedProxiesRefusesWhatItCannotHonour(t *testing.T) {
	refused := []struct{ name, entry, want string }{
		{"trust everything v4", "0.0.0.0/0", "globally routable"},
		{"trust everything v6", "::/0", "globally routable"},
		{"a Cloudflare egress range", "173.245.48.0/20", "globally routable"},
		// Two address blocks the API host resolves into.
		{"the block api.dagweave.com resolves into", "104.16.0.0/13", "globally routable"},
		{"the other one it resolves into", "172.64.0.0/13", "globally routable"},
		{"Cloudflare's v6 range", "2606:4700::/32", "globally routable"},
		{"a public host", "203.0.113.9/32", "globally routable"},
		{"a typo", "10.0.0.0/8x", "not a CIDR"},
		{"a bare address", "10.1.2.3", "bare address"},
		{"host bits left on", "10.1.2.3/24", "host bits set"},
	}
	for _, c := range refused {
		_, err := ParseTrustedProxies([]string{c.entry})
		if err == nil {
			t.Errorf("%s: %q was accepted; a value that turns the trust boundary off has to stop the process", c.name, c.entry)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q does not say %q, so the operator cannot tell what to fix", c.name, err, c.want)
		}
	}

	accepted := []string{"127.0.0.1/32", "10.0.0.0/8", "172.16.0.0/12", "192.168.1.0/24", "100.64.0.0/10", "::1/128", "fc00::/7"}
	got, err := ParseTrustedProxies(accepted)
	if err != nil {
		t.Fatalf("a private proxy range was refused: %v", err)
	}
	if len(got) != len(accepted) {
		t.Fatalf("parsed %d of %d entries", len(got), len(accepted))
	}

	if nets, err := ParseTrustedProxies(nil); err != nil || nets != nil {
		t.Fatalf("the unset default must be the safe one: got %v, %v", nets, err)
	}
}

// stage3Caddy, stage3Web and stage3Bridge are the compose topology: one bridge with Caddy pinned on
// it and the app's other containers beside it. web is here because Next repeats the caller's header
// and sits on that same bridge.
const (
	stage3Caddy  = "172.31.0.2"
	stage3Web    = "172.31.0.3"
	stage3Bridge = "172.31.0.0/24"
)

// TestStageThreeTrustsCaddyAndNotTheBridge: with a public address, TRUSTED_PROXIES matters. The
// advice is to trust the proxy's one /32 rather than the /24 it sits on, but the parser cannot
// enforce that, because a private range wide enough to hold every container is a legal value. The
// boundary is drawn by the value alone, so this test reads it back.
func TestStageThreeTrustsCaddyAndNotTheBridge(t *testing.T) {
	req := func(peer, xff string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = peer + ":5555"
		r.Header.Set("X-Forwarded-For", xff)
		return r
	}

	trusted, err := ParseTrustedProxies([]string{stage3Caddy + "/32"})
	if err != nil {
		t.Fatalf("the value the deployment is told to set was refused at boot: %v", err)
	}
	s := &Server{TrustedProxies: trusted}

	// Caddy appends the peer it holds, so the caller's entry stays to its left.
	if got := s.sourceIP(req(stage3Caddy, "1.2.3.4, 198.51.100.7")); got != "198.51.100.7" {
		t.Errorf("through Caddy: sourceIP=%q, want 198.51.100.7", got)
	}

	// The neighbour holds no client connection, so its header is a claim.
	if got := s.sourceIP(req(stage3Web, "198.51.100.7")); got != stage3Web {
		t.Errorf("from the web container: sourceIP=%q, want %q: the bridge is trusted rather than the proxy, so anything sharing it writes its own client IP", got, stage3Web)
	}

	// The wide value boots fine, which is why the two cases above are the guard.
	if _, err := ParseTrustedProxies([]string{stage3Bridge}); err != nil {
		t.Fatalf("the bridge-wide value was refused by the parser (%v), so the mistake this test guards can no longer be made and the test is decoration", err)
	}
}
