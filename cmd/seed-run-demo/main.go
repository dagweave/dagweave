// Fails one run of an existing workflow, over the connector protocol, so a frame
// that needs a failure has one to read. Nothing here touches the store, the rule
// cmd/seed-audit-demo works under: a run this tool cannot produce over the wire
// is a gap in the protocol and should read as one.
//
// It dispatches rather than adopts. A StatusUpdate with no command id is adopted,
// and store/run.go keeps adopted runs out of the ordinary list ("they have no
// workflow and nobody asked for them"). /api/v1/runs is what the MCP
// dagweave_list_runs tool reads, so an adopted run is one the assistant cannot
// see. So this opens the command stream, asks for a real run, and answers the
// command it gets back.
//
// Needs a server started with AUTH_ENABLED, an account that already exists, and a
// workflow already saved under it.
// Usage: go run ./cmd/seed-run-demo -base http://localhost:8080 -email a -password b -workflow release-pipeline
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
	connectorName = "prod-eu-west"
	namespace     = "ci"
	argoInstance  = "argo"
	failedNode    = "unit-tests"
	// What the step printed. The assistant is asked to find this, so it has to be
	// a real shape, not the word "error".
	failMessage = `Error (exit code 1): FAIL github.com/dagweave/checkout-api/internal/ledger 0.412s -- TestSettlementRounding: want 1042.55, got 1042.54`
)

func main() {
	base := flag.String("base", "http://localhost:8080", "server base URL")
	email := flag.String("email", "", "an account that already exists")
	password := flag.String("password", "", "its password")
	workflow := flag.String("workflow", "", "name of a workflow the account already has")
	flag.Parse()
	if *email == "" || *password == "" || *workflow == "" {
		log.Fatal("seed-run-demo: -email, -password and -workflow are required")
	}
	if err := seed(*base, *email, *password, *workflow); err != nil {
		log.Fatalf("seed-run-demo: %v", err)
	}
	fmt.Printf("failed one run of %q at node %s\n", *workflow, failedNode)
}

func seed(base, email, password, workflow string) error {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return err
	}
	c := &client{http: &http.Client{Jar: jar}, base: base}
	if err := c.post("/api/auth/login", map[string]string{"email": email, "password": password}, nil); err != nil {
		return fmt.Errorf("log in: %w", err)
	}

	var conn struct {
		ID              string `json:"id"`
		EnrollmentToken string `json:"enrollmentToken"`
	}
	if err := c.post("/api/connectors", map[string]string{"name": connectorName}, &conn); err != nil {
		return fmt.Errorf("create connector: %w", err)
	}

	a, err := enroll(base, conn.EnrollmentToken)
	if err != nil {
		return fmt.Errorf("enroll: %w", err)
	}
	// A dispatch is refused unless the connector is enrolled AND heart-beating,
	// and the heartbeat is also what declares the namespace the run targets.
	if err := a.heartbeat(base); err != nil {
		return fmt.Errorf("heartbeat: %w", err)
	}

	id, err := c.workflowID(workflow)
	if err != nil {
		return err
	}

	if err := c.post("/api/workflows/"+id+"/run",
		map[string]string{"connectorId": conn.ID, "namespace": namespace}, nil); err != nil {
		return fmt.Errorf("ask for a run: %w", err)
	}

	// Subscribed after the dispatch. The handler drains what was
	// buffered before a stream connected, and the connect client does not put the
	// request on the wire until the first Receive, so opening first only looks
	// earlier.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cl := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, base)
	assertion, err := a.assertion()
	if err != nil {
		return err
	}
	req := connect.NewRequest(&connectorv1.CommandStreamRequest{ConnectorId: a.id})
	req.Header().Set("Authorization", "Bearer "+assertion)
	commands, err := cl.Commands(ctx, req)
	if err != nil {
		return fmt.Errorf("open command stream: %w", err)
	}
	defer func() { _ = commands.Close() }()

	commandID, ref, err := awaitSubmit(commands)
	if err != nil {
		return err
	}
	return a.reportFailure(base, commandID, ref)
}

// awaitSubmit reads the stream until the workflow submission arrives. Anything
// else on it belongs to another caller and is not this tool's business.
func awaitSubmit(s *connect.ServerStreamForClient[connectorv1.Command]) (string, *connectorv1.WorkflowRef, error) {
	for s.Receive() {
		cmd := s.Msg()
		if cmd.GetSubmitWorkflow() == nil {
			continue
		}
		return cmd.GetCommandId(), &connectorv1.WorkflowRef{
			Namespace: namespace,
			// dagweave correlates on the command id, so this is only the object name
			// Argo would have generated for the manifest it was just handed.
			Name:           "release-pipeline-x7k2p",
			Uid:            "3f0d9a2e-7c41-4b8a-9d15-6e2f8c4a1b73",
			ArgoInstanceId: argoInstance,
		}, nil
	}
	if err := s.Err(); err != nil {
		return "", nil, fmt.Errorf("command stream: %w", err)
	}
	return "", nil, errors.New("command stream closed before a workflow was submitted")
}

// workflowID finds a saved workflow by the name the account gave it.
func (c *client) workflowID(name string) (string, error) {
	var list []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := c.get("/api/workflows", &list); err != nil {
		return "", fmt.Errorf("list workflows: %w", err)
	}
	for _, w := range list {
		if w.Name == name {
			return w.ID, nil
		}
	}
	return "", fmt.Errorf("no workflow named %q on this account", name)
}

// --- the account side -------------------------------------------------------

type client struct {
	http *http.Client
	base string
}

func (c *client) get(path string, out any) error {
	req, err := http.NewRequest(http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Requested-With", "seed-run-demo")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
		return fmt.Errorf("GET %s: %s: %s", path, resp.Status, bytes.TrimSpace(msg))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *client) post(path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, c.base+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// The CSRF check wants the header present, not any particular value.
	req.Header.Set("X-Requested-With", "seed-run-demo")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
		return fmt.Errorf("POST %s: %s: %s", path, resp.Status, bytes.TrimSpace(msg))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// --- the connector side -----------------------------------------------------

type agent struct {
	id  string
	key ed25519.PrivateKey
}

func enroll(base, token string) (*agent, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	cl := connectorv1connect.NewEnrollmentServiceClient(http.DefaultClient, base)
	resp, err := cl.Enroll(context.Background(), connect.NewRequest(&connectorv1.EnrollRequest{
		EnrollmentToken:    token,
		ConnectorPublicKey: pub,
		ClusterId:          connectorName,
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

func (a *agent) heartbeat(base string) error {
	assertion, err := a.assertion()
	if err != nil {
		return err
	}
	cl := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, base)
	req := connect.NewRequest(&connectorv1.HeartbeatRequest{
		ConnectorVersion: "v0.2.0",
		ServedInstances: []*connectorv1.ServedInstance{
			{ArgoInstanceId: argoInstance, Namespace: namespace, Healthy: true},
		},
	})
	req.Header().Set("Authorization", "Bearer "+assertion)
	_, err = cl.Heartbeat(context.Background(), req)
	return err
}

// reportFailure sends the run as Argo would have: running first, then the same
// workflow terminal with one node failed. It sends two updates because a
// run that was never running has no duration to read.
func (a *agent) reportFailure(base, commandID string, ref *connectorv1.WorkflowRef) error {
	assertion, err := a.assertion()
	if err != nil {
		return err
	}
	cl := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, base)
	stream := cl.ReportStatus(context.Background())
	stream.RequestHeader().Set("Authorization", "Bearer "+assertion)

	started := time.Now().Add(-4 * time.Minute)
	finished := started.Add(1*time.Minute + 52*time.Second)

	if err := stream.Send(&connectorv1.StatusUpdate{
		CommandId:   commandID,
		WorkflowRef: ref,
		Phase:       connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
		StartedAt:   timestamppb.New(started),
		Progress:    "1/4",
		Nodes:       nodes(started, finished, false),
	}); err != nil {
		return fmt.Errorf("send running: %w", err)
	}
	if err := stream.Send(&connectorv1.StatusUpdate{
		CommandId:   commandID,
		WorkflowRef: ref,
		Phase:       connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED,
		Message:     failMessage,
		StartedAt:   timestamppb.New(started),
		FinishedAt:  timestamppb.New(finished),
		Progress:    "2/4",
		Nodes:       nodes(started, finished, true),
	}); err != nil {
		return fmt.Errorf("send failed: %w", err)
	}
	if _, err := stream.CloseAndReceive(); err != nil {
		return fmt.Errorf("close status stream: %w", err)
	}
	return nil
}

// nodes is checkout and unit-tests, mid-run then terminal. build-image and
// deploy-staging are absent: the gate below them failed, so Argo never
// created them and a frame that showed them pending would be inventing rows.
func nodes(started, finished time.Time, terminal bool) []*connectorv1.NodeStatus {
	checkoutDone := started.Add(9 * time.Second)
	out := []*connectorv1.NodeStatus{{
		Id: "release-pipeline-checkout", Name: "checkout",
		Phase:      connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED,
		StartedAt:  timestamppb.New(started),
		FinishedAt: timestamppb.New(checkoutDone),
	}}
	tests := &connectorv1.NodeStatus{
		Id: "release-pipeline-unit-tests", Name: failedNode,
		Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_RUNNING,
		StartedAt: timestamppb.New(checkoutDone),
	}
	if terminal {
		tests.Phase = connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED
		tests.Message = failMessage
		tests.FinishedAt = timestamppb.New(finished)
	}
	return append(out, tests)
}

func (a *agent) assertion() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	now := time.Now()
	t := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.RegisteredClaims{
		Subject:   a.id,
		Audience:  jwt.ClaimStrings{"dagweave-connector"},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(5 * time.Minute)),
		ID:        fmt.Sprintf("%x", b),
	})
	return t.SignedString(a.key)
}
