// Fills a demo team's audit trail by driving the real HTTP API as four separate
// signed-in members, so every row is written by the handler that owns it. Nothing
// here touches the store: an event this tool cannot produce through a request is a
// gap in the instrumentation, and should read as one.
//
// Needs a server started with AUTH_ENABLED, TEAMS_ENABLED, RBAC_ENABLED and
// AUDIT_ENABLED.
// Usage: go run ./cmd/seed-audit-demo -base http://localhost:8080 [-pace 65s]
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"time"

	"connectrpc.com/connect"
	"github.com/golang-jwt/jwt/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
)

const (
	teamName = "Platform Engineering"
	password = "demo-password-1"
)

var (
	priya  = &member{email: "priya.raman@dagweave.com", role: "owner"}
	dana   = &member{email: "dana.whitfield@dagweave.com", role: "admin"}
	marcus = &member{email: "mhale@dagweave.com", role: "editor"}
	lena   = &member{email: "lena.ortiz@dagweave.com", role: "viewer"}
)

// Sourcing the IR from a blueprint keeps the stored workflow the product's own.
// This one passes ValidateRunnable, which a blueprint with an unwired artifact input does not.
const blueprintID = "etl-csv-validate-clean"

// The connector reports serving this namespace, so the demo dispatch resolves.
const (
	connectorName = "prod-eu-west"
	namespace     = "data-platform"
)

func main() {
	base := flag.String("base", "http://localhost:8080", "dagweave API base URL")
	pace := flag.Duration("pace", 0, "wait this long between the setup, the workflow work and the token work, so the trail spans several minutes instead of one instant")
	flag.Parse()

	if err := run(*base, *pace); err != nil {
		log.Fatal(err)
	}
}

func run(base string, pace time.Duration) error {
	cast := []*member{priya, dana, marcus, lena}
	for _, m := range cast {
		if err := m.signUp(base); err != nil {
			return fmt.Errorf("sign up %s: %w", m.email, err)
		}
	}

	teamID, err := priya.createTeam(base)
	if err != nil {
		return fmt.Errorf("create team: %w", err)
	}
	for _, m := range []*member{dana, marcus, lena} {
		if err := priya.addMember(base, teamID, m); err != nil {
			return fmt.Errorf("add %s: %w", m.email, err)
		}
	}
	// Events raised outside the demo team are scoped to a personal team and never appear.
	for _, m := range cast {
		if err := m.switchTeam(base, teamID); err != nil {
			return fmt.Errorf("switch %s: %w", m.email, err)
		}
	}
	if err := priya.resolveIDs(base, teamID, cast); err != nil {
		return fmt.Errorf("resolve member ids: %w", err)
	}

	// A dispatch is refused unless the connector is enrolled and heart-beating.
	connectorID, token, err := priya.createConnector(base)
	if err != nil {
		return fmt.Errorf("create connector: %w", err)
	}
	agent, err := enrollAgent(base, token)
	if err != nil {
		return fmt.Errorf("enroll connector: %w", err)
	}
	if err := agent.heartbeat(base); err != nil {
		return fmt.Errorf("connector heartbeat: %w", err)
	}

	ir, err := fetchBlueprint(base)
	if err != nil {
		return fmt.Errorf("fetch blueprint: %w", err)
	}

	time.Sleep(pace)
	workflowID, err := marcus.createWorkflow(base, ir)
	if err != nil {
		return fmt.Errorf("create workflow: %w", err)
	}
	if err := marcus.updateWorkflow(base, workflowID, rename(ir, "Nightly CSV ingest (v2)")); err != nil {
		return fmt.Errorf("update workflow: %w", err)
	}
	runID, err := dana.runWorkflow(base, workflowID, connectorID)
	if err != nil {
		return fmt.Errorf("run workflow: %w", err)
	}
	// The run has to actually carry the artifact before a capability for it can be
	// minted: mintArtifactToken refuses anything runProducedArtifact does not find.
	if err := agent.reportArtifact(base); err != nil {
		return fmt.Errorf("report artifact: %w", err)
	}
	if err := dana.mintArtifactToken(base, runID); err != nil {
		return fmt.Errorf("mint artifact token: %w", err)
	}
	if err := priya.grantViewer(base, workflowID, lena); err != nil {
		return fmt.Errorf("grant viewer: %w", err)
	}
	time.Sleep(pace)
	tokenID, err := dana.mintAPIToken(base)
	if err != nil {
		return fmt.Errorf("mint api token: %w", err)
	}
	if err := dana.revokeAPIToken(base, tokenID); err != nil {
		return fmt.Errorf("revoke api token: %w", err)
	}
	// The row the screenshot exists for: a viewer reaching for write, refused and recorded.
	if err := lena.expectRefused(base, workflowID, ir); err != nil {
		return fmt.Errorf("refused edit: %w", err)
	}

	log.Printf("seeded team %s (%s); workflow %s; connector %s", teamName, teamID, workflowID, connectorID)
	return nil
}

// --- members ---

// member is one signed-in actor. Each holds its own jar so the four sessions stay distinct.
type member struct {
	email string
	role  string
	id    string
	http  *http.Client
}

func (m *member) signUp(base string) error {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return err
	}
	m.http = &http.Client{Jar: jar, Timeout: 30 * time.Second}
	if err := m.post(base, "/api/auth/signup", map[string]string{"email": m.email, "password": password}, nil); err != nil {
		return err
	}
	// Signup issues no session, so the jar fills from an explicit login.
	return m.post(base, "/api/auth/login", map[string]string{"email": m.email, "password": password}, nil)
}

func (m *member) createTeam(base string) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	if err := m.post(base, "/api/teams", map[string]string{"name": teamName}, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

func (m *member) addMember(base, teamID string, other *member) error {
	return m.post(base, "/api/teams/"+teamID+"/members",
		map[string]string{"email": other.email, "role": other.role}, nil)
}

func (m *member) switchTeam(base, teamID string) error {
	return m.post(base, "/api/teams/switch", map[string]string{"teamId": teamID}, nil)
}

// resolveIDs fills in each member's user id from the roster, which the grant subject needs.
func (m *member) resolveIDs(base, teamID string, cast []*member) error {
	var roster []struct {
		UserID string `json:"userId"`
		Email  string `json:"email"`
	}
	if err := m.get(base, "/api/teams/"+teamID+"/members", &roster); err != nil {
		return err
	}
	byEmail := map[string]string{}
	for _, r := range roster {
		byEmail[r.Email] = r.UserID
	}
	for _, c := range cast {
		id, ok := byEmail[c.email]
		if !ok {
			return fmt.Errorf("%s missing from the roster", c.email)
		}
		c.id = id
	}
	return nil
}

func (m *member) createConnector(base string) (id, token string, err error) {
	var out struct {
		ID              string `json:"id"`
		EnrollmentToken string `json:"enrollmentToken"`
	}
	if err := m.post(base, "/api/connectors", map[string]string{"name": connectorName}, &out); err != nil {
		return "", "", err
	}
	return out.ID, out.EnrollmentToken, nil
}

func (m *member) createWorkflow(base string, ir json.RawMessage) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	if err := m.do(base, http.MethodPost, "/api/workflows", ir, &out, http.StatusOK); err != nil {
		return "", err
	}
	return out.ID, nil
}

func (m *member) updateWorkflow(base, id string, ir json.RawMessage) error {
	return m.do(base, http.MethodPut, "/api/workflows/"+id, ir, nil, http.StatusOK)
}

func (m *member) runWorkflow(base, workflowID, connectorID string) (string, error) {
	var out struct {
		RunID string `json:"runId"`
	}
	if err := m.post(base, "/api/workflows/"+workflowID+"/run",
		map[string]string{"connectorId": connectorID, "namespace": namespace}, &out); err != nil {
		return "", err
	}
	return out.RunID, nil
}

// mintArtifactToken asks for the capability that lets somebody read one object out
// of the user's own store. It is the row /artifacts#access is about: the read
// itself lands on an origin with no session, so the handing-over is what gets audited.
func (m *member) mintArtifactToken(base, runID string) error {
	return m.post(base, "/api/runs/"+runID+"/artifacts/token",
		map[string]string{"bucket": artifactBucket, "key": artifactKey}, nil)
}

func (m *member) grantViewer(base, workflowID string, to *member) error {
	return m.post(base, "/api/workflow/"+workflowID+"/grants",
		map[string]string{"userId": to.id, "relation": "viewer"}, nil)
}

func (m *member) mintAPIToken(base string) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	body := map[string]any{"name": "nightly-report-export", "scopes": []string{"runs:read", "workflows:read"}}
	if err := m.do(base, http.MethodPost, "/api/tokens", jsonOf(body), &out, http.StatusCreated); err != nil {
		return "", err
	}
	return out.ID, nil
}

func (m *member) revokeAPIToken(base, id string) error {
	return m.do(base, http.MethodDelete, "/api/tokens/"+id, nil, nil, http.StatusNoContent, http.StatusOK)
}

// expectRefused edits a workflow the caller may only read; a success means the role table drifted.
func (m *member) expectRefused(base, workflowID string, ir json.RawMessage) error {
	return m.do(base, http.MethodPut, "/api/workflows/"+workflowID, ir, nil, http.StatusForbidden)
}

// --- the stand-in connector ---

// agent holds the keypair enrollment bound, which is all Heartbeat's bearer needs.
type agent struct {
	id  string
	key ed25519.PrivateKey
}

// enrollAgent spends the token over the real EnrollmentService, binding a fresh key.
// The object the demo's run leaves behind. A capability is minted for exactly this
// bucket and key, because mintArtifactToken checks the pair against the run.
const (
	artifactBucket = "data-platform-eu-artifacts"
	artifactKey    = "runs/nightly-csv-ingest/2026-08-17/report.csv"
)

// reportArtifact answers the dispatch this demo just asked for, with a status
// update carrying one ArtifactRef. Without it the run has produced nothing and a
// capability for the object is a 404. The command stream is opened after the
// dispatch: the handler drains what was buffered before a stream
// connected, and the connect client does not put the request on the wire until the
// first Receive.
func (a *agent) reportArtifact(base string) error {
	assertion, err := a.assertion()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cl := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, base)

	// Without the flag the mint below is refused 503 and neither audit shot can be taken.
	req := connect.NewRequest(&connectorv1.CommandStreamRequest{
		ConnectorId:         a.id,
		ServesArtifactBytes: true,
	})
	req.Header().Set("Authorization", "Bearer "+assertion)
	commands, err := cl.Commands(ctx, req)
	if err != nil {
		return fmt.Errorf("open command stream: %w", err)
	}
	defer func() { _ = commands.Close() }()

	var commandID string
	for commands.Receive() {
		if commands.Msg().GetSubmitWorkflow() == nil {
			continue
		}
		commandID = commands.Msg().GetCommandId()
		break
	}
	if commandID == "" {
		if err := commands.Err(); err != nil {
			return fmt.Errorf("command stream: %w", err)
		}
		return errors.New("command stream closed before a workflow was submitted")
	}

	// A second assertion: the interceptor spends each one, so the command stream's
	// cannot open the status stream too ("assertion already used").
	reportAssertion, err := a.assertion()
	if err != nil {
		return err
	}
	stream := cl.ReportStatus(context.Background())
	stream.RequestHeader().Set("Authorization", "Bearer "+reportAssertion)
	started := time.Now().Add(-3 * time.Minute)
	if err := stream.Send(&connectorv1.StatusUpdate{
		CommandId: commandID,
		WorkflowRef: &connectorv1.WorkflowRef{
			Namespace: namespace, Name: "nightly-csv-ingest-4b1c7", ArgoInstanceId: "argo",
		},
		Phase:      connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED,
		StartedAt:  timestamppb.New(started),
		FinishedAt: timestamppb.New(started.Add(2*time.Minute + 44*time.Second)),
		Progress:   "4/4",
		Artifacts: []*connectorv1.ArtifactRef{{
			Name: "report", S3Bucket: artifactBucket, S3Key: artifactKey,
		}},
	}); err != nil {
		return fmt.Errorf("send status: %w", err)
	}
	if _, err := stream.CloseAndReceive(); err != nil {
		return fmt.Errorf("close status stream: %w", err)
	}
	return nil
}

func enrollAgent(base, token string) (*agent, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	client := connectorv1connect.NewEnrollmentServiceClient(http.DefaultClient, base)
	resp, err := client.Enroll(context.Background(), connect.NewRequest(&connectorv1.EnrollRequest{
		EnrollmentToken:    token,
		ConnectorPublicKey: pub,
		ClusterId:          "demo-cluster",
		ConnectorVersion:   "v0.2.0",
	}))
	if err != nil {
		return nil, err
	}
	if !resp.Msg.GetAccepted() {
		return nil, errors.New("enrollment refused")
	}
	return &agent{id: resp.Msg.GetConnectorId(), key: priv}, nil
}

// heartbeat marks the connector online and declares the namespace the run targets.
func (a *agent) heartbeat(base string) error {
	assertion, err := a.assertion()
	if err != nil {
		return err
	}
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, base)
	req := connect.NewRequest(&connectorv1.HeartbeatRequest{
		ConnectorVersion: "v0.2.0",
		ServedInstances: []*connectorv1.ServedInstance{
			{ArgoInstanceId: "argo", Namespace: namespace, Healthy: true},
		},
	})
	req.Header().Set("Authorization", "Bearer "+assertion)
	_, err = client.Heartbeat(context.Background(), req)
	return err
}

// assertion mints the single-use EdDSA bearer the connector interceptor verifies.
func (a *agent) assertion() (string, error) {
	now := time.Now()
	jti, err := randomHex()
	if err != nil {
		return "", err
	}
	t := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.RegisteredClaims{
		Subject:   a.id,
		Audience:  jwt.ClaimStrings{"dagweave-connector"},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(5 * time.Minute)),
		ID:        jti,
	})
	return t.SignedString(a.key)
}

func randomHex() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", b), nil
}

// --- workflow content ---

// fetchBlueprint returns the named blueprint's IR, renamed for the demo team.
func fetchBlueprint(base string) (json.RawMessage, error) {
	resp, err := http.Get(base + "/api/blueprints")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var list []struct {
		ID string          `json:"id"`
		IR json.RawMessage `json:"ir"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, err
	}
	for _, b := range list {
		if b.ID == blueprintID {
			return rename(b.IR, "Nightly CSV ingest"), nil
		}
	}
	return nil, fmt.Errorf("blueprint %q not found", blueprintID)
}

// rename sets the IR's name, which is what the store records as the workflow title.
func rename(ir json.RawMessage, name string) json.RawMessage {
	var m map[string]any
	if err := json.Unmarshal(ir, &m); err != nil {
		return ir
	}
	m["name"] = name
	return jsonOf(m)
}

func jsonOf(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// --- http ---

func (m *member) get(base, path string, out any) error {
	return m.do(base, http.MethodGet, path, nil, out, http.StatusOK)
}

func (m *member) post(base, path string, body any, out any) error {
	return m.do(base, http.MethodPost, path, jsonOf(body), out, http.StatusOK)
}

// do sends one request as this member, treating an unexpected status as failure either way.
func (m *member) do(base, method, path string, body json.RawMessage, out any, want ...int) error {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, base+path, rdr)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// The same header the SPA sends; without it every mutation is refused as CSRF.
	req.Header.Set("X-Requested-With", "dagweave-seed")
	resp, err := m.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if !contains(want, resp.StatusCode) {
		return fmt.Errorf("%s %s: got %d %s, want %v", method, path, resp.StatusCode, bytes.TrimSpace(got), want)
	}
	if out != nil {
		return json.Unmarshal(got, out)
	}
	return nil
}

func contains(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
