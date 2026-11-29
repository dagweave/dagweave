package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/dagweave/dagweave/store"
)

// supersedeEarlierPushRuns ends the earlier runs of a trigger that a newer push to
// the same branch has made pointless, provided no step of them has started. A
// waiting run is cancelled the way POST /api/runs/{id}/cancel does it; one already
// on a cluster is stopped through the connector, then recorded as superseded.
//
// Only a push to a branch qualifies: a pull request's head commit belongs to that
// PR, and a tag, a cron firing or a hand-started run is never somebody's duplicate.
func (s *Server) supersedeEarlierPushRuns(t store.Trigger, newRunID string, params map[string]string) {
	if s.Runs == nil || params[paramGitHubEvent] != store.GitEventPush || params[paramGitHubBranch] == "" {
		return
	}
	newRun, err := s.Runs.GetRun(newRunID, t.OwnerID)
	if err != nil {
		log.Printf("supersede: read run %s: %v", newRunID, err)
		return
	}
	live, err := s.Runs.LiveTriggerRuns(t.OwnerID, t.ID)
	if err != nil {
		log.Printf("supersede: list live runs of trigger %s: %v", t.ID, err)
		return
	}
	for _, c := range live {
		// A delivery that raced this one is newer than it, and is not ours to end.
		if c.ID == newRunID || !c.CreatedAt.Before(newRun.CreatedAt) {
			continue
		}
		run, err := s.Runs.GetRun(c.ID, t.OwnerID)
		if err != nil {
			log.Printf("supersede: read run %s: %v", c.ID, err)
			continue
		}
		if !isPushToSameBranch(run, params) || !notStarted(run) {
			continue
		}
		if err := s.supersede(t, run, newRunID); err != nil {
			log.Printf("supersede: run %s not ended for %s: %v", run.ID, newRunID, err)
		}
	}
}

// isPushToSameBranch reports whether run came from a GitHub push to the repo and branch in params.
func isPushToSameBranch(run store.Run, params map[string]string) bool {
	if run.Source != runSourceGitHub || len(run.Params) == 0 {
		return false
	}
	var p map[string]string
	if json.Unmarshal(run.Params, &p) != nil {
		return false
	}
	return p[paramGitHubEvent] == store.GitEventPush &&
		p[paramGitHubRepo] == params[paramGitHubRepo] &&
		p[paramGitHubBranch] == params[paramGitHubBranch]
}

// notStarted reports whether no step of run has begun: it waits in dagweave's
// queue, or the cluster has it Pending with no node past Pending.
func notStarted(run store.Run) bool {
	switch strings.ToUpper(run.Phase) {
	case store.PhaseQueued:
		return true
	case "", "PENDING":
	default:
		return false
	}
	var nodes []runNode
	if len(run.Nodes) > 0 && json.Unmarshal(run.Nodes, &nodes) != nil {
		return false
	}
	for _, n := range nodes {
		if p := strings.ToUpper(n.Phase); p != "" && p != "PENDING" {
			return false
		}
	}
	return true
}

// supersedeStopTries is how many times a stop that got no answer is sent.
const supersedeStopTries = 3

func (s *Server) supersede(t store.Trigger, run store.Run, byRunID string) error {
	detail := map[string]string{"workflowId": run.WorkflowID, "triggerId": t.ID, "supersededBy": byRunID}
	if strings.EqualFold(run.Phase, store.PhaseQueued) {
		// Nothing exists on a cluster, so the row goes, as it does on cancel.
		if err := s.Runs.DeleteQueuedRun(run.ID, run.OwnerID); err != nil {
			return err
		}
		s.auditEvent(nil, t.OwnerID, "", "github", auditActionRunCancel, store.AuditOutcomeSuccess, "run", run.ID, detail)
		return nil
	}
	// An unanswered stop may well have landed (the connector is slow while the cluster is
	// short of disk), and the run would then sit as PENDING here while Argo has it stopped.
	// Stop is idempotent, so ask again until the cluster answers.
	status, err := s.sendStop(run)
	for try := 1; err != nil && status == http.StatusGatewayTimeout && try < supersedeStopTries; try++ {
		status, err = s.sendStop(run)
	}
	if err != nil {
		return fmt.Errorf("stop (status %d): %w", status, err)
	}
	updated, err := s.Runs.SupersedeRun(run.ID, run.OwnerID, byRunID, time.Now())
	if err != nil {
		return err
	}
	s.auditEvent(nil, t.OwnerID, "", "github", auditActionRunStop, store.AuditOutcomeSuccess, "run", run.ID, detail)
	if s.Events != nil {
		s.Events.PublishRun(s.Runs, updated)
	}
	if s.RunChecks != nil {
		s.RunChecks.ReportRunCheck(context.Background(), updated)
	}
	return nil
}
