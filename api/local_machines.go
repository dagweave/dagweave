// A machine running Dagweave Local is one person's, not the team's. Only its
// owner sends it runs, and only by hand: nothing that picks a cluster on its own
// (triggers, schedules, webhooks, ranking, the default target) ever picks one.
// Its step logs stay on it, so the log endpoint asks the machine while it is
// listening and says where the logs are while it is not.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

var (
	errNotYourMachine      = errors.New("that machine belongs to someone else in your team, and only they can send runs to it")
	errMachineNeedsAPerson = errors.New("a machine running Dagweave Local only takes runs its owner starts. Pick one of your team's clusters instead")
)

// LogResultOffline is a local run's step whose machine is not listening. The
// logs exist; they are on a laptop that is shut, and Message names it.
const LogResultOffline LogResultKind = "offline"

const (
	// machineLogTimeout is shorter than an artifact's wait, because somebody is watching the panel.
	machineLogTimeout = 15 * time.Second
	// machineLogMaxBytes is what one fetch brings back. The machine sends the tail.
	machineLogMaxBytes = 1 << 20
)

// A machine serves one Argo instance and one namespace, and a run sent to it names both.
const (
	machineNamespace    = "argo"
	machineArgoInstance = "local"
)

func isMachine(c store.Connector) bool { return c.Kind == store.ConnectorKindLocal }

// refuseMachineDispatch is nil for a cluster. For a machine it lets through only
// its owner, starting a run by hand.
func refuseMachineDispatch(c store.Connector, actorID, triggerID string) error {
	if !isMachine(c) {
		return nil
	}
	if triggerID != "" || actorID == "" {
		return &badRequest{errMachineNeedsAPerson}
	}
	if actorID != c.OwnerUserID {
		return errNotYourMachine
	}
	return nil
}

// machineOf answers the machine a run went to, when it went to one. A run whose
// connector has since been deleted can't be reached anywhere, so it is no machine's.
func (s *Server) machineOf(run store.Run) (store.Connector, bool, error) {
	if s.Connectors == nil || run.ConnectorID == "" {
		return store.Connector{}, false, nil
	}
	c, err := s.Connectors.GetConnector(run.ConnectorID, run.OwnerID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Connector{}, false, nil
	}
	if err != nil {
		return store.Connector{}, false, err
	}
	return c, isMachine(c), nil
}

// machineNodeLogs asks the machine for one step's output. The key is the run's
// own name and the step's, which is how Dagweave Local lays its logs out on disk.
func (s *Server) machineNodeLogs(ctx context.Context, run store.Run, c store.Connector, nodeID string, opts LogFetchOptions) (LogResult, error) {
	offline := LogResult{Kind: LogResultOffline, NodeID: nodeID, Message: fmt.Sprintf(
		"This step's logs are on %s, which isn't listening right now. Run dagweave listen there and they show up here.", c.Name)}
	if s.Dispatcher == nil || !s.Dispatcher.CanReachConnector(c.ID) {
		return offline, nil
	}
	cmdID, err := newCommandID()
	if err != nil {
		return LogResult{}, err
	}
	ch, release := s.Dispatcher.AwaitFetchArtifact(c.ID, cmdID)
	defer release()
	if err := s.Dispatcher.Enqueue(c.ID, &connectorv1.Command{
		CommandId: cmdID,
		Payload: &connectorv1.Command_FetchArtifact{FetchArtifact: &connectorv1.FetchArtifact{
			Target:   &connectorv1.ResourceTarget{Namespace: run.ArgoNamespace, ArgoInstanceId: run.ArgoInstanceID},
			S3Key:    "logs/" + run.ArgoName + "/" + nodeName(run, nodeID),
			MaxBytes: machineLogMaxBytes,
		}},
	}); err != nil {
		return LogResult{}, err
	}

	timer := time.NewTimer(machineLogTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return LogResult{}, ctx.Err()
	case <-timer.C:
		offline.Message = fmt.Sprintf("%s didn't send this step's logs in time. It may be busy or losing its connection, so try again in a moment.", c.Name)
		return offline, nil
	case res := <-ch:
		if !res.GetOk() {
			return LogResult{Kind: LogResultNone, NodeID: nodeID, Message: sentence(res.GetError())}, nil
		}
		text := lastLines(string(res.GetContent()), opts.Tail)
		if text == "" {
			return LogResult{Kind: LogResultNone, NodeID: nodeID, Message: "This step hasn't printed anything."}, nil
		}
		return LogResult{Kind: LogResultContent, NodeID: nodeID, Content: text}, nil
	}
}

// nodeName is the name the run reported for nodeID, which is what the machine
// names the step's log directory after. A node reported without one keeps its id.
func nodeName(run store.Run, nodeID string) string {
	var nodes []runNode
	if json.Unmarshal(run.Nodes, &nodes) == nil {
		for _, n := range nodes {
			if n.ID == nodeID && n.Name != "" {
				return n.Name
			}
		}
	}
	return nodeID
}

func lastLines(text string, n int) string {
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if n > 0 && len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "")
}

// sentence puts a machine's lower-case refusal into the panel as a sentence.
func sentence(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if size == 0 {
		return "The machine could not read this step's logs."
	}
	s = string(unicode.ToUpper(r)) + s[size:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}
