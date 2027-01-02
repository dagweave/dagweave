package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
	"golang.org/x/mod/semver"
)

// Default chart ref for the enrollment helm command when the env-derived Server
// field is unset.
const defaultConnectorChart = "oci://ghcr.io/dagweave/oss/connector"

// BundledConnectorName is the name the server seeds its chart's own connector under.
const BundledConnectorName = "in-cluster"

// connectorOfflineThreshold is how long a connector may go without a heartbeat
// before it is reported OFFLINE and not online. Derived at read time from
// LastSeenAt and never stored, and the reaper takes the same value so the pushed
// alert and the UI badge cannot disagree.
//
// The connector's defaultHeartbeatInterval is 30 seconds (internal/channel/channel.go),
// so ten beats may be missed before a connector is demoted. A shorter threshold
// makes the alert noisy: it is edge triggered, so at three beats every eviction,
// rollout and node reboot would be a separate email, a separate Slack post and a
// re-arm. A longer one does not weaken the alert for a real outage: the stored
// offline state is the idempotency marker, so a connector that stays down is
// alerted exactly once whatever this number is. The cost is a few more minutes
// before a genuine outage is reported.
const connectorOfflineThreshold = 300 * time.Second

// connectorUnresponsiveAfter is when people are told a cluster still counted as online has stopped answering: three
// missed beats. LastSeenAt is written on every beat, so a healthy connector's is never much over 30 seconds old.
// It is for screens only; dispatch and alerts keep connectorOfflineThreshold.
const connectorUnresponsiveAfter = 90 * time.Second

// connectorCreateResponse is returned once from POST /api/connectors. The
// plaintext enrollment token is shown here and never again; helmCommand embeds it
// in a ready-to-run install command.
type connectorCreateResponse struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Status          string `json:"status"`
	EnrollmentToken string `json:"enrollmentToken"`
	HelmCommand     string `json:"helmCommand"`
}

// connectorView is the safe list-view of a connector: it omits the enrollment
// token and its hash. The public key is not a secret, and a digest of it is the
// only thing here that can show an operator two clusters share nothing, so it goes
// out as KeyFingerprint.
type connectorView struct {
	ID               string                 `json:"id"`
	Name             string                 `json:"name"`
	Status           string                 `json:"status"`
	ConnectorVersion string                 `json:"connectorVersion"`
	ClusterID        string                 `json:"clusterId"`
	KeyFingerprint   string                 `json:"keyFingerprint"`
	ServedInstances  []store.ServedInstance `json:"servedInstances"`
	LastSeenAt       *time.Time             `json:"lastSeenAt"`
	CreatedAt        time.Time              `json:"createdAt"`
	// Set when the connector said it was stopping. Status stays offline, because dispatch reads nothing else.
	Disconnected bool `json:"disconnected"`
	// Online by connectorStatus, but silent past connectorUnresponsiveAfter.
	Unresponsive bool `json:"unresponsive"`
	// The upgrade that adds the ArgoConnection an older chart left out. No secret in it.
	UpgradeCommand string `json:"upgradeCommand"`
	// Bundled marks the row seeded for the server chart's own connector.
	Bundled bool `json:"bundled,omitempty"`
	// Why an online cluster serves no Argo, which decides what the row tells its admin.
	UnservedReason string `json:"unservedReason,omitempty"`
}

// keyFingerprint reduces a connector's ed25519 public key to something an operator
// can compare across two rows. A full sha256 is 64 hex characters and would wreck
// the row, so this is the leading 48 bits in groups of four: short enough to read
// at a glance, and still far more than two clusters need to differ by. Empty while
// a connector is pending, which has no key until it enrolls. Truncating here rather
// than in the UI keeps the rest of the digest off the wire.
func keyFingerprint(publicKey []byte) string {
	if len(publicKey) == 0 {
		return ""
	}
	sum := sha256.Sum256(publicKey)
	d := hex.EncodeToString(sum[:6])
	return d[:4] + " " + d[4:8] + " " + d[8:]
}

func toConnectorView(c store.Connector) connectorView {
	served := c.ServedInstances
	if served == nil {
		served = []store.ServedInstance{}
	}
	return connectorView{
		ID:               c.ID,
		Name:             c.Name,
		Status:           connectorStatus(c, time.Now()),
		ConnectorVersion: c.ConnectorVersion,
		ClusterID:        c.ClusterID,
		KeyFingerprint:   keyFingerprint(c.PublicKey),
		ServedInstances:  served,
		LastSeenAt:       c.LastSeenAt,
		CreatedAt:        c.CreatedAt,
		Disconnected:     c.Status == store.ConnectorStatusDisconnected,
		Unresponsive:     connectorUnresponsive(c, time.Now()),
	}
}

func connectorUnresponsive(c store.Connector, now time.Time) bool {
	return c.Enrolled && c.LastSeenAt != nil && connectorStatus(c, now) == store.ConnectorStatusOnline &&
		now.Sub(*c.LastSeenAt) > connectorUnresponsiveAfter
}

// connectorStatus derives the connector's reported liveness from its stored
// status and LastSeenAt, so a connector that stopped heart-beating reports
// OFFLINE instead of a stale "online":
//   - not enrolled / never seen -&gt; the stored status verbatim ("pending"), since a
//     connector that has never phoned home is pending, not offline;
//   - enrolled but LastSeenAt older than connectorOfflineThreshold, or stored as
//     anything other than "online" -&gt; "offline";
//   - otherwise -&gt; "online".
func connectorStatus(c store.Connector, now time.Time) string {
	if !c.Enrolled || c.LastSeenAt == nil {
		return c.Status
	}
	// A machine that said goodbye a minute ago is still gone, and dispatch reads only offline as gone.
	if c.Status != store.ConnectorStatusOnline || now.Sub(*c.LastSeenAt) > connectorOfflineThreshold {
		return store.ConnectorStatusOffline
	}
	return store.ConnectorStatusOnline
}

type connectorCreateRequest struct {
	Name string `json:"name"`
	// Replaces is the cluster this one stands in for (a new token under the same
	// name). Its row is not a duplicate. It has to be a cluster of the caller's team.
	Replaces string `json:"replaces,omitempty"`
}

func (s *Server) createConnector(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionConnectorCreate, authz.Object{Type: "connector"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	var req connectorCreateRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, errors.New("name is required"))
		return
	}
	// A handler check and not a unique index: rows already written may repeat a name,
	// and two admins racing is accepted. A person's own machines share hostnames, so
	// only the team's clusters count.
	existing, err := s.Connectors.ListConnectors(s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	replacesFound := req.Replaces == ""
	for _, c := range existing {
		if c.Kind == store.ConnectorKindLocal {
			continue
		}
		if c.ID == req.Replaces {
			replacesFound = true
			continue
		}
		if strings.EqualFold(strings.TrimSpace(c.Name), req.Name) {
			writeError(w, http.StatusConflict, errors.New("A cluster named "+req.Name+" already exists in this team."))
			return
		}
	}
	if !replacesFound {
		writeError(w, http.StatusNotFound, errors.New("cluster not found"))
		return
	}
	id, token, err := s.Connectors.CreateConnector(s.ownerID(r), req.Name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, s.ownerID(r), auditActionConnectorCreate, store.AuditOutcomeSuccess, "connector", id,
		map[string]string{"name": req.Name})
	writeJSON(w, http.StatusOK, connectorCreateResponse{
		ID:              id,
		Name:            req.Name,
		Status:          store.ConnectorStatusPending,
		EnrollmentToken: token,
		HelmCommand:     s.helmCommand(r, req.Name, token),
	})
}

func (s *Server) listConnectors(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionConnectorRead, authz.Object{Type: "connector"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	cs, err := s.Connectors.ListConnectors(s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]connectorView, 0, len(cs))
	for _, c := range cs {
		// A machine belongs to one person, so the team's cluster list leaves it out. /api/machines lists it.
		if c.Kind == store.ConnectorKindLocal {
			continue
		}
		v := toConnectorView(c)
		v.Bundled = bundled(c)
		// The server chart installs its own connector, so that row has no release to upgrade.
		if !v.Bundled {
			v.UpgradeCommand = s.helmUpgradeCommand(c.Name)
		}
		if v.Status == store.ConnectorStatusOnline && len(v.ServedInstances) == 0 {
			v.UnservedReason = s.unservedReason(c)
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) deleteConnector(w http.ResponseWriter, r *http.Request) {
	c, obj, err := store.OwnedConnector(s.Connectors, r.PathValue("id"), s.ownerID(r))
	if err != nil {
		s.refuseUnread(r, authz.ActionConnectorDelete, "connector", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	// Removing a machine is its owner's or an admin's call, which DELETE /api/machines/{id} decides.
	if c.Kind == store.ConnectorKindLocal {
		s.refuseUnread(r, authz.ActionConnectorDelete, "connector", r.PathValue("id"), store.ErrNotFound)
		writeSentinelErr(w, store.ErrNotFound)
		return
	}
	if err := s.authorize(r, authz.ActionConnectorDelete, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	name := c.Name
	if err := s.Connectors.DeleteConnector(r.PathValue("id"), s.ownerID(r)); err != nil {
		writeSentinelErr(w, err)
		return
	}
	// Revocation only counts if the stream it is holding right now ends with it, on whichever replica holds it.
	if s.Dispatcher != nil {
		s.Dispatcher.Revoke(r.PathValue("id"))
	}
	s.recordAudit(r, s.ownerID(r), auditActionConnectorDelete, store.AuditOutcomeSuccess, "connector", r.PathValue("id"), map[string]string{"name": name})
	w.WriteHeader(http.StatusNoContent)
}

// publicEndpoint is the base URL an operator pastes into helm, GitHub or SNS. It
// prefers the configured value and otherwise reflects the request back, so a
// deployment that never sets PUBLIC_DAGWEAVE_ENDPOINT still hands out a URL that
// reaches this server.
func (s *Server) publicEndpoint(r *http.Request) string {
	if s.DagweaveEndpoint != "" {
		return strings.TrimRight(s.DagweaveEndpoint, "/")
	}
	scheme := "https"
	if fwd := r.Header.Get("X-Forwarded-Proto"); fwd != "" {
		scheme = fwd
	} else if r.TLS == nil {
		scheme = "http"
	}
	return scheme + "://" + r.Host
}

// helmCommand builds the ready-to-run install command the UI shows an operator.
// The chart ref comes from a Server field (env-derived in main), falling back to
// the public chart. The token is passed with --set-string so a numeric-looking
// token is not coerced.
func (s *Server) helmCommand(r *http.Request, name, token string) string {
	endpoint := s.publicEndpoint(r)
	cmd := fmt.Sprintf(
		"helm install %s %s --namespace connector-system --create-namespace "+
			"--set connectorConfig.dagweaveEndpoint=%s --set-string enrollment.token=%s",
		name, s.connectorChart(), endpoint, token)
	// The connector chart ships no logs here by default. The upgrade command leaves
	// these out so it cannot overwrite a user's own log store.
	if s.LogIngest != nil {
		cmd += " " + hostedLogsFlags
	}
	return cmd
}

const hostedLogsFlags = "--set logForwarder.enabled=true --set logs.sink.type=loki --set logs.sink.loki.dagweaveHosted=true"

// bundled is whether the row is the one seeded for the server chart's own
// connector. Only a seeded enrolment has no expiry; the name alone could be a user's.
func bundled(c store.Connector) bool {
	return c.Name == BundledConnectorName && c.EnrollmentExpiresAt == nil
}

// argoConnectionChart is the first connector chart that makes an ArgoConnection.
const argoConnectionChart = "v0.9"

func (s *Server) unservedReason(c store.Connector) string {
	if bundled(c) {
		if s.BundledConnector {
			return "bundled"
		}
		return "bundled-off"
	}
	v := "v" + strings.TrimPrefix(c.ConnectorVersion, "v")
	// An untagged build reads v0.0.0-..., which says nothing about its chart.
	if semver.IsValid(v) && !strings.HasPrefix(v, "v0.0.0-") &&
		semver.Compare(semver.MajorMinor(v), argoConnectionChart) < 0 {
		return "old-chart"
	}
	return "no-argo"
}

// helmUpgradeCommand moves a connector installed by helmCommand onto the current
// chart. It uses --reset-then-reuse-values because --reuse-values keeps the old
// chart's defaults, which have no argoConnection block, so nothing would change.
func (s *Server) helmUpgradeCommand(name string) string {
	return fmt.Sprintf("helm upgrade %s %s --namespace connector-system --reset-then-reuse-values",
		name, s.connectorChart())
}

func (s *Server) connectorChart() string {
	if s.ConnectorChart == "" {
		return defaultConnectorChart
	}
	return s.ConnectorChart
}
