package api

import (
	"encoding/json"
	"log"
	"strings"

	"github.com/dagweave/dagweave/store"
)

// dropStaleQueuedFires deletes the GitHub runs of trigger t that are still queued at
// dagweave for the same stream as newRunID and older than it: the same repo and branch
// for a push, the same pull request for a pull_request. A fire held for an offline
// connector is such a run, and a long outage must leave one per stream, not
// one per push. Only a QUEUED row goes; nothing on a cluster is touched. A tag is its
// own stream and is left alone.
func (s *Server) dropStaleQueuedFires(t store.Trigger, newRunID string, params map[string]string) {
	key := fireStream(params)
	if s.Runs == nil || key == "" {
		return
	}
	newRun, err := s.Runs.GetRun(newRunID, t.OwnerID)
	if err != nil {
		log.Printf("deferred fires: read run %s: %v", newRunID, err)
		return
	}
	live, err := s.Runs.LiveTriggerRuns(t.OwnerID, t.ID)
	if err != nil {
		log.Printf("deferred fires: list live runs of trigger %s: %v", t.ID, err)
		return
	}
	for _, c := range live {
		if c.ID == newRunID || !c.CreatedAt.Before(newRun.CreatedAt) {
			continue
		}
		run, err := s.Runs.GetRun(c.ID, t.OwnerID)
		if err != nil || !strings.EqualFold(run.Phase, store.PhaseQueued) || run.Source != runSourceGitHub || len(run.Params) == 0 {
			continue
		}
		var p map[string]string
		if json.Unmarshal(run.Params, &p) != nil || fireStream(p) != key {
			continue
		}
		if err := s.Runs.DeleteQueuedRun(run.ID, run.OwnerID); err != nil {
			log.Printf("deferred fires: drop run %s for %s: %v", run.ID, newRunID, err)
		}
	}
}

// fireStream names the line of commits a fire belongs to, or "" for one that has none.
func fireStream(p map[string]string) string {
	switch p[paramGitHubEvent] {
	case store.GitEventPush:
		if p[paramGitHubBranch] != "" {
			return strings.Join([]string{"push", p[paramGitHubRepo], p[paramGitHubBranch]}, "\x00")
		}
	case store.GitEventPullRequest:
		if p["githubPrNumber"] != "" {
			return strings.Join([]string{"pr", p[paramGitHubRepo], p["githubPrNumber"]}, "\x00")
		}
	}
	return ""
}
