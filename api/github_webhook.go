package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dagweave/dagweave/store"
)

// GitHub App webhook headers. GitHub signs the raw body only (no timestamp),
// carries the delivery id for dedup, and names the event type.
const (
	githubSignatureHeader = "X-Hub-Signature-256"
	githubDeliveryHeader  = "X-GitHub-Delivery"
	githubEventHeader     = "X-GitHub-Event"
)

// githubNonceWindow bounds how long a delivery id is remembered for replay
// dedup. GitHub retries a failed delivery within seconds, so 10 minutes covers
// the automatic-retry window with margin. A manual redelivery from the
// GitHub UI hours later falls outside this window and would re-fire.
const githubNonceWindow = 10 * time.Minute

// githubDeliveryNonce namespaces a delivery id inside the record it now shares
// with the signed-webhook guard. The other writer builds "<trigger id>\n<hex
// MAC>", and a trigger id is sixteen hex characters, so a first field spelled
// with a hyphen is one no signed webhook can produce and the two cannot collide.
const githubDeliveryNonce = "github-delivery\n"

// A run started by a GitHub delivery is marked with this source and carries the
// repo, commit and event it came from in these three parameters. They are consts
// because the check-run reporter reads back what this file writes, and a key
// renamed on one side and not the other would stop every report with nothing to
// see.
const (
	runSourceGitHub  = "github"
	paramGitHubRepo  = "githubRepo"
	paramGitHubSha   = "githubSha"
	paramGitHubEvent = "githubEvent"
	// paramGitHubBranch is on a branch push only, never a tag or a pull request.
	paramGitHubBranch = "githubBranch"
	// paramGitHubDefaultBranch is the repo's default branch, on a branch push only.
	paramGitHubDefaultBranch = "githubDefaultBranch"
)

// githubPushEvent is the subset of a GitHub push payload the receiver acts on.
// GitHub delivers both branch pushes ("refs/heads/<branch>") and tag creation
// ("refs/tags/<tag>") as a push event, distinguished by the ref prefix.
type githubPushEvent struct {
	Ref        string `json:"ref"`     // "refs/heads/<branch>" or "refs/tags/<tag>"
	After      string `json:"after"`   // SHA the ref now points to (the pushed head commit)
	Deleted    bool   `json:"deleted"` // branch/tag delete push: no new commit, skip
	Repository struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
	} `json:"repository"`
	// Commits is the file evidence a path filter reads; see github_paths.go.
	Commits      []githubPushCommit    `json:"commits"`
	Installation githubInstallationRef `json:"installation"`
}

// githubInstallationRef is the installation every delivery to a GitHub App
// carries. It is the only thing in a payload that says whose delivery this is:
// the repo full name is just a string, and the signature is the App's, shared by
// every team.
type githubInstallationRef struct {
	ID int64 `json:"id"`
}

// githubPullRequestEvent is the subset of a GitHub pull_request payload the
// receiver acts on. A PR fires on opened/synchronize/reopened and matches on the
// base branch (pull_request.base.ref, a bare branch name with no refs/heads/ prefix).
type githubPullRequestEvent struct {
	Action      string `json:"action"`
	PullRequest struct {
		Number int `json:"number"` // the PR number
		Base   struct {
			Ref string `json:"ref"`
		} `json:"base"`
		Head struct {
			Sha string `json:"sha"` // the PR head commit, which is what a CI workflow tests
		} `json:"head"`
	} `json:"pull_request"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	Installation githubInstallationRef `json:"installation"`
}

// githubWebhookHandler is the unauthenticated GitHub App webhook receiver,
// mounted in OuterHandler so it bypasses the browser CSRF + session gates. It
// authenticates each delivery with the shared App webhook secret (HMAC over the
// raw body), dedups by delivery id, and fires every enabled github trigger
// matching (repo, event, branch). Handled events: push (branch pushes and, via
// the refs/tags/ ref, tag creation) and pull_request (opened/synchronize/reopened).
//
// The dedup is a row in the same record the signed-webhook nonce uses, spent on
// its primary key after the HMAC verifies so no unsigned caller can write one. It
// is shared across instances, so a redelivery answered by another container does
// not fire the run again. An unreachable record is a 503 and not a dispatch: we
// cannot tell a first delivery from a redelivery, and GitHub retries a 503
// carrying the same delivery id, so failing closed here costs a delay and not a
// lost run.
//
// Response codes: 401 bad/missing signature, 413 oversized, 200 ping/replay,
// 204 unhandled event, 202 push/pull_request accepted, 503 the dedup record
// could not be reached. An accepted delivery always acks 202 regardless of how
// many triggers matched, so the response never leaks whether one did.
func (s *Server) githubWebhookHandler() http.HandlerFunc {
	// Resolved once at mount time.
	nonces, haveNonces := s.Triggers.(store.WebhookNonceStore)
	return func(w http.ResponseWriter, r *http.Request) {
		// (1) Bound + read the body once: it is needed for both the HMAC and the
		//     JSON parse.
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, errors.New("could not read body"))
			return
		}
		if len(body) > maxBody {
			writeError(w, http.StatusRequestEntityTooLarge, errors.New("payload too large"))
			return
		}

		// (2) Verify the signature over the raw body with the shared App secret.
		//     A single-secret receiver has no id-enumeration surface to protect, so
		//     a plain 401 (not the per-trigger uniform 404) is fine and conventional.
		if !verifyGitHubSignature(body, s.GitHubWebhookSecret, r.Header.Get(githubSignatureHeader)) {
			writeError(w, http.StatusUnauthorized, errors.New("bad signature"))
			return
		}

		// (3) Dedup by delivery id, spent after the signature so nobody unsigned writes a row.
		delivery := r.Header.Get(githubDeliveryHeader)
		if id := delivery; id != "" {
			if !haveNonces {
				writeError(w, http.StatusServiceUnavailable, errNoWebhookNonceStore)
				return
			}
			err := nonces.ConsumeWebhookNonce(githubDeliveryNonce+id, time.Now().Add(githubNonceWindow))
			if errors.Is(err, store.ErrReplayedNonce) {
				w.WriteHeader(http.StatusOK)
				return
			}
			if err != nil {
				log.Printf("github webhook: spend delivery %s: %v", id, err)
				writeError(w, http.StatusServiceUnavailable, errReplayCheckUnavailable)
				return
			}
		}

		// (4) Branch on the event type. ping (sent once on webhook configuration)
		//     is a green 200; anything we don't handle is a 204. push and
		//     pull_request parse their payload and dispatch, then ack 202.
		switch r.Header.Get(githubEventHeader) {
		case "ping":
			w.WriteHeader(http.StatusOK)
			return
		case "push":
			// A push carries either a branch (refs/heads/…) or a tag
			// (refs/tags/…); a delete carries no new commit, so skip it.
			var ev githubPushEvent
			if err := json.Unmarshal(body, &ev); err != nil {
				writeError(w, http.StatusBadRequest, errors.New("invalid push payload"))
				return
			}
			if !ev.Deleted {
				switch {
				case strings.HasPrefix(ev.Ref, "refs/heads/"):
					branch := strings.TrimPrefix(ev.Ref, "refs/heads/")
					s.dispatchGithubEvent(r, delivery, ev.Installation.ID, ev.Repository.FullName, branch, store.GitEventPush, pushFiles(ev.Commits), githubParams(map[string]string{
						paramGitHubRepo:          ev.Repository.FullName,
						paramGitHubEvent:         store.GitEventPush,
						"githubRef":              ev.Ref,
						paramGitHubBranch:        branch,
						paramGitHubSha:           ev.After,
						paramGitHubDefaultBranch: ev.Repository.DefaultBranch,
					}))
					// Off the delivery's goroutine: GitHub stops waiting after ten seconds.
					go s.syncLinksOnPush(ev.Installation.ID, ev.Repository.FullName, branch, ev.After, pushFiles(ev.Commits))
				case strings.HasPrefix(ev.Ref, "refs/tags/"):
					// tag matching ignores the branch; pass the tag name for logging only.
					tag := strings.TrimPrefix(ev.Ref, "refs/tags/")
					s.dispatchGithubEvent(r, delivery, ev.Installation.ID, ev.Repository.FullName, tag, store.GitEventTag, githubPushFiles{}, githubParams(map[string]string{
						paramGitHubRepo:  ev.Repository.FullName,
						paramGitHubEvent: store.GitEventTag,
						"githubRef":      ev.Ref,
						"githubTag":      tag,
						paramGitHubSha:   ev.After,
					}))
				}
			}
		case "pull_request":
			// Fire on opened/synchronize/reopened (a new or updated PR); ignore
			// closed and other actions. Match on the base branch.
			var ev githubPullRequestEvent
			if err := json.Unmarshal(body, &ev); err != nil {
				writeError(w, http.StatusBadRequest, errors.New("invalid pull_request payload"))
				return
			}
			switch ev.Action {
			case "opened", "synchronize", "reopened":
				prNum := ""
				if ev.PullRequest.Number > 0 {
					prNum = strconv.Itoa(ev.PullRequest.Number)
				}
				// No file list in a pull_request payload, which is why the API refuses a path filter on one.
				s.dispatchGithubEvent(r, delivery, ev.Installation.ID, ev.Repository.FullName, ev.PullRequest.Base.Ref, store.GitEventPullRequest, githubPushFiles{}, githubParams(map[string]string{
					paramGitHubRepo:  ev.Repository.FullName,
					paramGitHubEvent: store.GitEventPullRequest,
					"githubBaseRef":  ev.PullRequest.Base.Ref,
					"githubPrNumber": prNum,
					paramGitHubSha:   ev.PullRequest.Head.Sha,
				}))
			}
		default:
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// Always ack 202, regardless of match count (don't leak whether a trigger
		// matched, and don't make GitHub retry).
		w.WriteHeader(http.StatusAccepted)
	}
}

// dispatchGithubEvent fires the enabled github triggers of the team that claimed
// this delivery's installation, matching (repo, event, branch) and then the
// trigger's own path filter, and threads the event's params into each run.
// Per-trigger dispatch errors are logged and not surfaced: the HTTP caller (GitHub)
// is not waiting on the result and always gets a 202.
//
// The installation is the whole of the team check here. The signature says the
// delivery came from GitHub; it does not say whose push it is, and matching on
// the git_repo string alone would fire anybody's workflow on anybody's commit.
//
// files is what the payload proved about the paths this push touched, empty for
// the two deliveries that carry no file list at all. A trigger whose filter
// matches none of them starts no run and gets an audit event saying so, because a
// run that did not happen must never read as one that passed.
func (s *Server) dispatchGithubEvent(r *http.Request, delivery string, installationID int64, repo, branch, event string, files githubPushFiles, params map[string]string) {
	owner, ok := s.githubDeliveryOwner(installationID)
	if !ok {
		log.Printf("github webhook: %s on %s arrived for installation %d, which no team has claimed; nothing fired",
			event, repo, installationID)
		return
	}
	triggers, err := s.Triggers.GithubTriggersFor(repo, branch, event, owner)
	if err != nil {
		log.Printf("github webhook: lookup %s triggers for %s@%s: %v", event, repo, branch, err)
		return
	}
	// The delivery id is the only handle GitHub's own delivery log and ours share.
	envelope := githubParams(map[string]string{
		"repo": repo, "commit": params[paramGitHubSha], "event": event, "delivery": delivery,
	})
	for _, t := range triggers {
		if pathFilterSkips(t, files) {
			log.Printf("github webhook: %s on %s@%s touched %d files and trigger %s ignores all of them; no run started",
				event, repo, branch, len(files.Paths), t.ID)
			s.auditPathSkip(r, t, len(files.Paths), envelope)
			continue
		}
		// System/event path: no caller session, so nil team ids keep deploy-time WFT
		// resolution owner-exact. The event's fields (repo, ref, commit SHA, PR number)
		// ride through as run parameters.
		// The lock makes the check and the dispatch one step, so the push and the
		// pull request of a commit, which GitHub delivers together, cannot both pass it.
		s.twinMu.Lock()
		if s.hasLiveCommitTwin(t, params) {
			s.twinMu.Unlock()
			log.Printf("github webhook: %s on %s@%s already has a live run of trigger %s's workflow for this commit; no run started",
				event, repo, branch, t.ID)
			continue
		}
		runID, err := s.dispatchRun(t.OwnerID, t.WorkflowID, t.ConnectorID, t.Namespace,
			t.ArgoInstanceID, t.ID, runSourceGitHub, "", nil, params, nil, false, nil)
		s.twinMu.Unlock()
		if err != nil {
			log.Printf("github webhook: dispatch trigger %s: %v", t.ID, err)
		} else {
			s.reportRunStarted(runID, t.OwnerID)
			// Off the delivery's goroutine: a stop waits on the cluster's ack.
			go s.supersedeEarlierPushRuns(t, runID, params)
			s.dropStaleQueuedFires(t, runID, params)
		}
		s.auditDispatch(r, t.OwnerID, t.WorkflowID, t.ID, runSourceGitHub, runID, err, envelope)
		// Record the fire outcome (last_fired_at + last_error) so a github trigger that
		// stopped firing (e.g. its connector went offline) is visible in the UI and not
		// swallowed behind the always-2xx delivery ack.
		s.recordTriggerFire(t.ID, err)
	}
}

// reportRunStarted posts the run's in_progress check off the delivery's goroutine,
// because GitHub gives up on a webhook after ten seconds and the check can take
// up to checkReportTimeout.
func (s *Server) reportRunStarted(runID, owner string) {
	if s.RunChecks == nil || s.Runs == nil {
		return
	}
	run, err := s.Runs.GetRun(runID, owner)
	if err != nil {
		log.Printf("github webhook: read run %s for its check: %v", runID, err)
		return
	}
	go s.RunChecks.ReportRunStarted(context.Background(), run)
}

// githubParams drops empty values from an event's field map and returns nil when
// nothing is present, so a param-free github dispatch stays byte-identical (mirrors
// snsNotificationParams / webhookPayloadParams). Keys are prefixed "github" because
// they are event-envelope metadata, not a user-posted body.
func githubParams(kv map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range kv {
		if v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// verifyGitHubSignature checks X-Hub-Signature-256 = "sha256=" + hex(HMAC-SHA256(
// secret, rawBody)) in constant time. GitHub signs the body ONLY (no timestamp),
// which is why this is separate from verifyWebhookSignature. A missing secret or
// header, an undecodable hex, or a MAC mismatch all return false.
func verifyGitHubSignature(body []byte, secret, sigHeader string) bool {
	if secret == "" || sigHeader == "" {
		return false
	}
	presented, err := hex.DecodeString(strings.TrimPrefix(sigHeader, "sha256="))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := mac.Sum(nil)
	return subtle.ConstantTimeCompare(presented, expected) == 1
}
