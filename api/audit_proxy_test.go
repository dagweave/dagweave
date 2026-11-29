// actor_ip is the "from where" an auditor asks for. Behind an ingress proxy that TRUSTED_PROXIES does not name it is the proxy's address on every row. The rows keep the peer address, since nothing the caller sends can change it, and also record that the peer was forwarding for somebody.
package api

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// nginxOnTheBox is the fixed address files/nginx/docker-compose.yaml gives the proxy, and what actor_ip holds when TRUSTED_PROXIES is unset.
const nginxOnTheBox = "172.20.0.100"

// auditProxyReq is a request that arrived from peer, carrying xff when non-empty.
func auditProxyReq(peer, xff string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/workflows", nil)
	r.RemoteAddr = peer + ":41000"
	if xff != "" {
		r.Header.Set("X-Forwarded-For", xff)
	}
	return r
}

// auditProxyDetails decodes the one recorded event's details, nil for a row that has none.
func auditProxyDetails(t *testing.T, e store.AuditEvent) map[string]any {
	t.Helper()
	if len(e.Details) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(e.Details, &m); err != nil {
		t.Fatalf("details %s are not a JSON object: %v", e.Details, err)
	}
	return m
}

func TestAuditRecordsWhetherTheAddressIsAHop(t *testing.T) {
	// Trusting the proxy's own address is the configuration under test.
	_, configured, err := net.ParseCIDR(nginxOnTheBox + "/32")
	if err != nil {
		t.Fatalf("parse the proxy CIDR: %v", err)
	}

	for _, tc := range []struct {
		name      string
		trusted   bool
		peer      string
		xff       string
		details   any
		wantIP    string
		wantChain string
		why       string
	}{
		{
			name: "a caller with nothing in front of it is recorded as itself",
			peer: "203.0.113.9", wantIP: "203.0.113.9",
			why: "TRUSTED_PROXIES is unset on every self-host too, and there the peer really is the caller",
		},
		{
			name: "an untrusted peer forwarding for somebody is recorded as a hop",
			peer: nginxOnTheBox, xff: "203.0.113.9",
			wantIP: nginxOnTheBox, wantChain: "203.0.113.9",
			why: "this is the box: AUDIT_ENABLED on, TRUSTED_PROXIES unset, and nginx's address in the column",
		},
		{
			name: "the chain is kept whole, not resolved",
			peer: nginxOnTheBox, xff: "203.0.113.9, 198.51.100.4",
			wantIP: nginxOnTheBox, wantChain: "203.0.113.9, 198.51.100.4",
			why: "picking a hop out of a chain nothing vouches for is the guess sourceIP already declined to make",
		},
		{
			name:    "a configured proxy resolves the caller and leaves no note",
			trusted: true, peer: nginxOnTheBox, xff: "203.0.113.9",
			wantIP: "203.0.113.9",
			why:    "with the variable set the address is the caller's, so a note saying otherwise would be the false alarm",
		},
		{
			name: "the handler's own details survive the note",
			peer: nginxOnTheBox, xff: "203.0.113.9",
			details: map[string]string{"reason": "bad_password"},
			wantIP:  nginxOnTheBox, wantChain: "203.0.113.9",
			why: "the reason a login was refused is the row's point, and a wrapper that drops it trades one gap for another",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := store.NewMemory()
			s := &Server{Store: m, Audit: m}
			if tc.trusted {
				s.TrustedProxies = []*net.IPNet{configured}
			}

			s.auditEvent(auditProxyReq(tc.peer, tc.xff), "team-A", "u1", "u1@test",
				auditActionLogin, store.AuditOutcomeFailure, "", "", tc.details)

			got, err := m.ListAudit(store.AuditFilter{OwnerID: "team-A"})
			if err != nil {
				t.Fatalf("ListAudit: %v", err)
			}
			if len(got) != 1 {
				t.Fatalf("events = %d, want 1", len(got))
			}
			if got[0].ActorIP != tc.wantIP {
				t.Fatalf("actor_ip = %q, want %q; %s", got[0].ActorIP, tc.wantIP, tc.why)
			}

			d := auditProxyDetails(t, got[0])
			chain, _ := d["unverifiedForwardedFor"].(string)
			if chain != tc.wantChain {
				t.Fatalf("unverifiedForwardedFor = %q, want %q; %s", chain, tc.wantChain, tc.why)
			}
			if tc.details != nil && d["details"] == nil {
				t.Fatalf("details = %v, want the handler's own reason kept under the note; %s", d, tc.why)
			}
		})
	}
}

// A chain is a request header, so its length is the caller's to choose, and a
// refused login writes a row whether or not anybody is logged in.
func TestAuditBoundsTheForwardedChainItRecords(t *testing.T) {
	m := store.NewMemory()
	s := &Server{Store: m, Audit: m}
	huge := strings.Repeat("203.0.113.9, ", 4000)

	s.auditEvent(auditProxyReq(nginxOnTheBox, huge), "team-A", "", "", auditActionLogin,
		store.AuditOutcomeFailure, "", "", nil)

	got, err := m.ListAudit(store.AuditFilter{OwnerID: "team-A"})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	chain, _ := auditProxyDetails(t, got[0])["unverifiedForwardedFor"].(string)
	if len(chain) > maxForwardedFor+len(" (truncated)") {
		t.Fatalf("recorded %d bytes of a %d-byte header; an unauthenticated caller sets the size of every row it makes us write",
			len(chain), len(huge))
	}
	if !strings.HasSuffix(chain, " (truncated)") {
		t.Fatalf("chain = %q, want it to say it was cut; a claim silently shortened is a different claim", chain)
	}
}
