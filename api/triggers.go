package api

import (
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/store"
)

// newWebhookSecret returns a URL-safe, unpadded, 256-bit random secret, matching
// the connector enrollment-token scheme. Only its HashToken is stored; the
// plaintext is returned to the caller exactly once.
func newWebhookSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// newSigningKey returns a raw 256-bit HMAC key for a signed webhook trigger. It
// is stored in plaintext (HMAC verification needs the raw key) and returned to
// the caller exactly once, like the bearer secret.
func newSigningKey() (string, error) { return newWebhookSecret() }

// errSignedTriggerHasNoSecret refuses a bearer-secret rotation on a trigger that
// will be signed once the edit lands. webhookHandler reads the HMAC and never the
// secret hash, so the value this would hand back opens nothing, and somebody
// eventually pastes it into a sender and loses an afternoon to it.
var errNothingToRotate = errors.New("Only a webhook trigger has a secret or signing key to rotate.")

var errSignedTriggerHasNoSecret = errors.New(
	"This webhook is signed, so it has no secret to rotate. Rotate its signing key instead.")

// errPathsNeedAPushTrigger refuses a path filter on anything but a push github
// trigger. A pull_request delivery and a tag creation carry no file list, so a
// filter stored on one would never skip anything and the caller would be told
// their setting had taken effect.
var errPathsNeedAPushTrigger = errors.New(
	"Path filters only work on a GitHub trigger whose gitEvent is push. Change it to push, or remove paths and pathsIgnore.")

var (
	errPolicyNeedsASchedule = errors.New("concurrencyPolicy only applies to cron triggers")
	errBadConcurrencyPolicy = errors.New("concurrencyPolicy must be Allow, Forbid or Replace")
)

// triggerView is the safe view of a trigger: it omits the webhook
// secret hash, mirroring connectorView. It is the shape every GET returns.
type triggerView struct {
	ID         string `json:"id"`
	WorkflowID string `json:"workflowId"`
	// WorkflowName lets a team-wide list group and label rows without a second read.
	WorkflowName   string `json:"workflowName,omitempty"`
	ConnectorID    string `json:"connectorId"`
	Namespace      string `json:"namespace"`
	ArgoInstanceID string `json:"argoInstanceId"`
	Type           string `json:"type"`
	Enabled        bool   `json:"enabled"`
	Signed         bool   `json:"signed"`
	CronSpec       string `json:"cronSpec,omitempty"`
	// Cron only: Allow, Forbid or Replace.
	ConcurrencyPolicy string     `json:"concurrencyPolicy,omitempty"`
	NextFireAt        *time.Time `json:"nextFireAt,omitempty"`
	LastFiredAt       *time.Time `json:"lastFiredAt,omitempty"`
	// LastError is the most recent fire attempt's outcome ('' == clean). Surfaced so
	// the triggers UI can show why a trigger silently stopped firing.
	LastError string `json:"lastError,omitempty"`
	// The last signed SNS message an sns or s3 trigger got: confirmed, started, ignored or
	// refused, and why. Absent until one is recorded.
	LastEventAt      *time.Time `json:"lastEventAt,omitempty"`
	LastEventOutcome string     `json:"lastEventOutcome,omitempty"`
	LastEventDetail  string     `json:"lastEventDetail,omitempty"`
	// GitRepo/GitBranch/GitEvent are surfaced for github triggers (non-secret, so
	// the list UI can show what a trigger fires on).
	GitRepo   string `json:"gitRepo,omitempty"`
	GitBranch string `json:"gitBranch,omitempty"`
	GitEvent  string `json:"gitEvent,omitempty"`
	// Paths/PathsIgnore are a push github trigger's path filter, surfaced so the UI
	// can show what a trigger ignores and so a client can read back what it posted.
	Paths       []string `json:"paths,omitempty"`
	PathsIgnore []string `json:"pathsIgnore,omitempty"`
	// Config is the generic per-source config bag, surfaced for source types that
	// carry it (e.g. an SNS trigger's topicArn). Non-secret, so the list UI can show
	// what a trigger is bound to; omitted when empty.
	Config map[string]string `json:"config,omitempty"`
	// WebhookURL is where a webhook trigger is fired, and SNSURL the receiver an
	// sns or s3 trigger's subscription points at. Neither is a secret.
	WebhookURL string `json:"webhookUrl,omitempty"`
	SNSURL     string `json:"snsUrl,omitempty"`
	// LastRunID is the newest run this trigger started, so "Last run" can open it.
	LastRunID string    `json:"lastRunId,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// triggerView is toTriggerView plus what the request is needed for: the public URLs.
func (s *Server) triggerView(r *http.Request, t store.Trigger) triggerView {
	v := toTriggerView(t)
	switch t.Type {
	case store.TriggerTypeWebhook:
		v.WebhookURL = s.webhookURL(r, t.ID)
	case store.TriggerTypeSNS, store.TriggerTypeS3:
		v.SNSURL = s.snsURL(r, t.ID)
	}
	return v
}

func toTriggerView(t store.Trigger) triggerView {
	policy := ""
	if t.Type == store.TriggerTypeCron {
		policy = cmp.Or(t.ConcurrencyPolicy, store.ConcurrencyAllow)
	}
	return triggerView{
		ConcurrencyPolicy: policy,
		ID:                t.ID,
		WorkflowID:        t.WorkflowID,
		ConnectorID:       t.ConnectorID,
		Namespace:         t.Namespace,
		ArgoInstanceID:    t.ArgoInstanceID,
		Type:              t.Type,
		Enabled:           t.Enabled,
		Signed:            t.SigningKey != "",
		CronSpec:          t.CronSpec,
		NextFireAt:        t.NextFireAt,
		LastFiredAt:       t.LastFiredAt,
		LastError:         t.LastError,
		LastEventAt:       t.LastEventAt,
		LastEventOutcome:  t.LastEventOutcome,
		LastEventDetail:   t.LastEventDetail,
		GitRepo:           t.GitRepo,
		GitBranch:         t.GitBranch,
		GitEvent:          t.GitEvent,
		Paths:             t.GitPaths.Include,
		PathsIgnore:       t.GitPaths.Exclude,
		Config:            t.Config,
		CreatedAt:         t.CreatedAt,
		UpdatedAt:         t.UpdatedAt,
	}
}

// triggerCreateResponse embeds the view and adds the one-time webhook secret +
// URL, present only for a webhook trigger and shown exactly once (like the
// connector enrollment token). secretHash never appears; the plaintext secret is
// never stored.
type triggerCreateResponse struct {
	triggerView
	Secret     string `json:"secret,omitempty"`
	SigningKey string `json:"signingKey,omitempty"`
}

type triggerCreateRequest struct {
	WorkflowID     string `json:"workflowId"`
	ConnectorID    string `json:"connectorId"`
	Namespace      string `json:"namespace"`
	ArgoInstanceID string `json:"argoInstanceId"`
	Type           string `json:"type"`
	Enabled        bool   `json:"enabled"`
	Signed         bool   `json:"signed"`
	CronSpec       string `json:"cronSpec"`
	// Cron only; empty means Allow.
	ConcurrencyPolicy string `json:"concurrencyPolicy"`
	GitRepo           string `json:"gitRepo"`
	GitBranch         string `json:"gitBranch"`
	GitEvent          string `json:"gitEvent"`
	// Paths/PathsIgnore narrow a PUSH github trigger by the files a push touched: a
	// file counts when Paths is empty or matches it and PathsIgnore does not, and
	// the push fires the trigger when at least one file counts. Anywhere else they
	// are a 400 rather than a stored setting nothing would ever consult.
	Paths       []string `json:"paths"`
	PathsIgnore []string `json:"pathsIgnore"`
	// SNSTopicARN binds an sns or s3 trigger to one topic and is required for both:
	// only messages whose TopicArn matches may fire it. See errSNSUnboundTrigger.
	SNSTopicARN string `json:"snsTopicArn"`
	// S3Bucket is the bucket an s3 trigger fires on, and is required for one: it is
	// what keeps a topic carrying several buckets' events from firing this trigger
	// on all of them. S3Prefix/S3Suffix narrow it further by object key, both
	// optional and both matched on the decoded key.
	S3Bucket string `json:"s3Bucket"`
	S3Prefix string `json:"s3Prefix"`
	S3Suffix string `json:"s3Suffix"`
}

func (s *Server) listTriggers(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionTriggerRead, authz.Object{Type: "trigger"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	ts, err := s.Triggers.ListTriggers(s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.writeTriggerViews(w, r, ts)
}

func (s *Server) listWorkflowTriggers(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionTriggerRead, authz.Object{Type: "trigger"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	// No triggers is a fact about the workflow; the caller has to earn it first.
	if _, err := s.Store.Get(r.PathValue("id"), s.ownerID(r)); err != nil {
		writeSentinelErr(w, err)
		return
	}
	ts, err := s.Triggers.ListTriggersByWorkflow(r.PathValue("id"), s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.writeTriggerViews(w, r, ts)
}

func (s *Server) writeTriggerViews(w http.ResponseWriter, r *http.Request, ts []store.Trigger) {
	owner := s.ownerID(r)
	ids := make([]string, 0, len(ts))
	for _, t := range ts {
		ids = append(ids, t.ID)
	}
	lastRuns := map[string]string{}
	if s.Runs != nil && len(ids) > 0 {
		var err error
		if lastRuns, err = s.Runs.LatestTriggerRuns(owner, ids); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	names, err := s.workflowNames(owner)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("triggers: the workflow names", err))
		return
	}
	out := make([]triggerView, 0, len(ts))
	for _, t := range ts {
		v := s.triggerView(r, t)
		v.WorkflowName = names[t.WorkflowID]
		v.LastRunID = lastRuns[t.ID]
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createTrigger(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionTriggerCreate, authz.Object{Type: "trigger"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	owner := s.ownerID(r)

	// Strict: a field this endpoint does not implement is refused, not dropped.
	var req triggerCreateRequest
	if _, err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	req.WorkflowID = strings.TrimSpace(req.WorkflowID)
	req.ConnectorID = strings.TrimSpace(req.ConnectorID)
	req.Namespace = strings.TrimSpace(req.Namespace)
	req.ArgoInstanceID = strings.TrimSpace(req.ArgoInstanceID)
	req.Type = strings.TrimSpace(req.Type)
	req.CronSpec = strings.TrimSpace(req.CronSpec)
	req.ConcurrencyPolicy = strings.TrimSpace(req.ConcurrencyPolicy)
	req.GitRepo = strings.TrimSpace(req.GitRepo)
	req.GitBranch = strings.TrimSpace(req.GitBranch)
	req.GitEvent = strings.TrimSpace(req.GitEvent)
	req.SNSTopicARN = strings.TrimSpace(req.SNSTopicARN)
	req.S3Bucket = strings.TrimSpace(req.S3Bucket)
	req.S3Prefix = strings.TrimSpace(req.S3Prefix)
	req.S3Suffix = strings.TrimSpace(req.S3Suffix)

	if !validTriggerType(req.Type) {
		writeError(w, http.StatusBadRequest, errors.New("type must be one of manual, cron, webhook, github, sns, s3"))
		return
	}
	paths, err := newPathFilter(req.Paths, req.PathsIgnore)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if !paths.Empty() && req.Type != store.TriggerTypeGithub {
		writeError(w, http.StatusBadRequest, errPathsNeedAPushTrigger)
		return
	}
	if req.ConcurrencyPolicy != "" && req.Type != store.TriggerTypeCron {
		writeError(w, http.StatusBadRequest, errPolicyNeedsASchedule)
		return
	}
	if req.WorkflowID == "" {
		writeError(w, http.StatusBadRequest, errors.New("workflowId is required"))
		return
	}
	if req.ConnectorID == "" {
		writeError(w, http.StatusBadRequest, errors.New("connectorId is required"))
		return
	}
	if req.Namespace == "" {
		writeError(w, http.StatusBadRequest, errors.New("namespace is required"))
		return
	}

	// The workflow and connector must both be the owner's, and the connector must
	// be enrolled, since a trigger that can never dispatch is not worth creating.
	if _, err := s.Store.Get(req.WorkflowID, owner); err != nil {
		s.refuseUnread(r, authz.ActionTriggerCreate, "workflow", req.WorkflowID, err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.requireEnrolledConnector(req.ConnectorID, owner); err != nil {
		// Not-found -> 404, not-enrolled -> 400 (same mapping as a dispatch).
		writeDispatchErr(w, err)
		return
	}
	if err := s.requireServedNamespace(req.ConnectorID, owner, req.ArgoInstanceID, req.Namespace); err != nil {
		writeDispatchErr(w, err)
		return
	}

	t := store.Trigger{
		OwnerID:        owner,
		WorkflowID:     req.WorkflowID,
		ConnectorID:    req.ConnectorID,
		Namespace:      req.Namespace,
		ArgoInstanceID: req.ArgoInstanceID,
		Type:           req.Type,
		Enabled:        req.Enabled,
	}
	if err := s.stampTriggerDispatchScope(r, &t); err != nil {
		writeDispatchErr(w, err)
		return
	}

	var secret, signingKey string
	switch req.Type {
	case store.TriggerTypeCron:
		if req.CronSpec == "" {
			writeError(w, http.StatusBadRequest, errors.New("cronSpec is required for a cron trigger"))
			return
		}
		next, err := nextCronFire(req.CronSpec, time.Now())
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		t.CronSpec = req.CronSpec
		t.ConcurrencyPolicy = cmp.Or(req.ConcurrencyPolicy, store.ConcurrencyAllow)
		if !store.ValidConcurrencyPolicy(t.ConcurrencyPolicy) {
			writeError(w, http.StatusBadRequest, errBadConcurrencyPolicy)
			return
		}
		if t.Enabled {
			t.NextFireAt = &next
		}
	case store.TriggerTypeWebhook:
		// One credential per trigger: a signed one authenticates by HMAC, so a bearer secret for it would be dead on arrival.
		if req.Signed {
			sk, err := newSigningKey()
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			signingKey = sk
			t.SigningKey = sk
			break
		}
		sec, err := newWebhookSecret()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		secret = sec
		t.SecretHash = store.HashToken(sec)
	case store.TriggerTypeGithub:
		// gitEvent discriminates the delivery this trigger fires on; default push
		// (the historical push-to-gitBranch behavior) when absent.
		if req.GitEvent == "" {
			req.GitEvent = store.GitEventPush
		}
		if !validGitEvent(req.GitEvent) {
			writeError(w, http.StatusBadRequest, errors.New("gitEvent must be one of push, pull_request, tag"))
			return
		}
		if req.GitRepo == "" {
			writeError(w, http.StatusBadRequest, errors.New("gitRepo is required for a github trigger"))
			return
		}
		if _, _, err := splitOwnerRepo(req.GitRepo); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		// Branch requirement is per event: a push binds to a branch or a branch glob; a
		// pull_request may name a base branch or leave it empty for any; a tag has
		// no branch, so gitBranch is ignored (cleared).
		switch req.GitEvent {
		case store.GitEventPush:
			if req.GitBranch == "" {
				writeError(w, http.StatusBadRequest, errors.New("gitBranch is required for a push github trigger"))
				return
			}
			if err := store.ValidBranchGlob(req.GitBranch); err != nil {
				writeError(w, http.StatusBadRequest, fmt.Errorf("gitBranch %q is not a valid branch glob: %w", req.GitBranch, err))
				return
			}
		case store.GitEventTag:
			req.GitBranch = ""
		}
		// Only a push delivery names the files it touched.
		if !paths.Empty() && req.GitEvent != store.GitEventPush {
			writeError(w, http.StatusBadRequest, errPathsNeedAPushTrigger)
			return
		}
		// Security (the key mitigation): a github trigger fires on a push to any
		// repo naming its full_name, across all owners at the receiver. Require the
		// repo to be in the caller's App-installation scope, the same set the repo
		// dropdown (GET /api/git/repos) is built from, so an owner cannot create a
		// trigger against a repo they have no access to.
		inScope, err := s.callerRepoInScope(r, req.GitRepo)
		if err != nil {
			// 503 and not 500: an unread account is transient and retrying is the advice.
			status := http.StatusInternalServerError
			if errors.Is(err, errRepoScopeIncomplete) {
				status = http.StatusServiceUnavailable
			}
			writeError(w, status, err)
			return
		}
		if !inScope {
			// repo:write because that is what callerRepoInScope filters the set by.
			s.auditRepoRefusal(r, authz.ActionRepoWrite, req.GitRepo)
			writeError(w, http.StatusForbidden, errors.New("gitRepo is not in your installed repositories"))
			return
		}
		t.GitRepo = req.GitRepo
		t.GitBranch = req.GitBranch
		t.GitEvent = req.GitEvent
		t.GitPaths = paths
	case store.TriggerTypeSNS:
		// The ARN is the team binding and not a filter; see errSNSUnboundTrigger.
		if err := validTopicARN(req.SNSTopicARN); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		t.Config = map[string]string{"topicArn": req.SNSTopicARN}
	case store.TriggerTypeS3:
		// Required: a topic carrying several buckets would otherwise fire on all of them.
		if err := validBucket(req.S3Bucket); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		// The bucket name is read out of the signed message, so it narrows but never authenticates.
		if err := validTopicARN(req.SNSTopicARN); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		t.Config = map[string]string{"bucket": req.S3Bucket, "topicArn": req.SNSTopicARN}
		if req.S3Prefix != "" {
			t.Config["prefix"] = req.S3Prefix
		}
		if req.S3Suffix != "" {
			t.Config["suffix"] = req.S3Suffix
		}
	}

	// The store only stamps its own copy, so the times are set here, to the microsecond because that is all Postgres keeps.
	now := time.Now().Truncate(time.Microsecond)
	t.CreatedAt, t.UpdatedAt = now, now
	id, err := s.Triggers.CreateTrigger(t)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	t.ID = id

	s.recordAudit(r, owner, auditActionTriggerCreate, store.AuditOutcomeSuccess, "trigger", id,
		map[string]string{"type": t.Type, "workflowId": t.WorkflowID, "connectorId": t.ConnectorID})
	// An sns trigger needs only its receiver URL, which the view carries: SNS proves itself by signature.
	resp := triggerCreateResponse{triggerView: s.triggerView(r, t), Secret: secret, SigningKey: signingKey}
	writeJSON(w, http.StatusOK, resp)
}

type triggerUpdateRequest struct {
	Namespace      string `json:"namespace"`
	ArgoInstanceID string `json:"argoInstanceId"`
	Enabled        bool   `json:"enabled"`
	CronSpec       string `json:"cronSpec"`
	// Pointers because absent has to mean KEEP here, unlike every field above it.
	// The rest of this request is a full replacement, and a client that has never
	// heard of a path filter would otherwise delete one on an unrelated edit.
	// Present replaces, and an empty list clears.
	Paths       *[]string `json:"paths"`
	PathsIgnore *[]string `json:"pathsIgnore"`
	// A pointer for the same reason: absent keeps the policy.
	ConcurrencyPolicy *string `json:"concurrencyPolicy"`
	// Absent keeps; an empty prefix or suffix clears that filter.
	SNSTopicARN *string `json:"snsTopicArn"`
	S3Bucket    *string `json:"s3Bucket"`
	S3Prefix    *string `json:"s3Prefix"`
	S3Suffix    *string `json:"s3Suffix"`
	// The body's spelling of ?rotateSecret=1 and ?rotateSigningKey=1, for a client
	// such as an MCP tool that only sends a body.
	RotateSecret     bool `json:"rotateSecret"`
	RotateSigningKey bool `json:"rotateSigningKey"`
}

// updateTrigger edits the mutable fields of a trigger (enabled, namespace,
// instance, cron spec). ?rotateSecret=1 mints a new webhook secret and
// ?rotateSigningKey=1 mints a new HMAC signing key, each returned once in the
// response. The two are mutually exclusive by outcome rather than by request:
// rotateSecret is a 400 on a trigger that is signed or that this edit signs,
// because the receiver would never read the value it returned.
// A cron trigger's NextFireAt is recomputed whenever the spec
// changes or it transitions from disabled to enabled, so the scheduler resumes
// cleanly without a missed-window backfill.
func (s *Server) updateTrigger(w http.ResponseWriter, r *http.Request) {
	owner := s.ownerID(r)

	existing, obj, err := store.OwnedTrigger(s.Triggers, r.PathValue("id"), owner)
	if err != nil {
		s.refuseUnread(r, authz.ActionTriggerWrite, "trigger", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionTriggerWrite, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}

	// Strict, for the reason createTrigger is.
	var req triggerUpdateRequest
	if _, err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	req.Namespace = strings.TrimSpace(req.Namespace)
	req.ArgoInstanceID = strings.TrimSpace(req.ArgoInstanceID)
	req.CronSpec = strings.TrimSpace(req.CronSpec)
	if req.Namespace == "" {
		writeError(w, http.StatusBadRequest, errors.New("namespace is required"))
		return
	}

	// Only a move is checked, so a trigger saved before can still be switched off or edited.
	if req.Namespace != existing.Namespace || req.ArgoInstanceID != existing.ArgoInstanceID {
		if err := s.requireServedNamespace(existing.ConnectorID, owner, req.ArgoInstanceID, req.Namespace); err != nil {
			writeDispatchErr(w, err)
			return
		}
	}

	updated := existing
	updated.Namespace = req.Namespace
	updated.ArgoInstanceID = req.ArgoInstanceID
	updated.Enabled = req.Enabled
	config, err := updatedSourceConfig(existing, req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	updated.Config = config
	// Turning a trigger off starts nothing, so it needs no dispatch grant: an editor, who cannot delete
	// it, has to be able to stop it.
	turnsOff := existing.Enabled && !req.Enabled && req.Namespace == existing.Namespace &&
		req.ArgoInstanceID == existing.ArgoInstanceID && maps.Equal(config, existing.Config) &&
		r.URL.RawQuery == "" && !req.RotateSecret && !req.RotateSigningKey
	// Re-stamped because an edit can move the trigger somewhere the old scope never covered.
	if !turnsOff {
		if err := s.stampTriggerDispatchScope(r, &updated); err != nil {
			writeDispatchErr(w, err)
			return
		}
	}

	if req.Paths != nil || req.PathsIgnore != nil {
		include, exclude := existing.GitPaths.Include, existing.GitPaths.Exclude
		if req.Paths != nil {
			include = *req.Paths
		}
		if req.PathsIgnore != nil {
			exclude = *req.PathsIgnore
		}
		filter, err := newPathFilter(include, exclude)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if !filter.Empty() && !isPushGithubTrigger(existing) {
			writeError(w, http.StatusBadRequest, errPathsNeedAPushTrigger)
			return
		}
		updated.GitPaths = filter
	}

	if req.ConcurrencyPolicy != nil {
		policy := strings.TrimSpace(*req.ConcurrencyPolicy)
		if existing.Type != store.TriggerTypeCron {
			writeError(w, http.StatusBadRequest, errPolicyNeedsASchedule)
			return
		}
		if !store.ValidConcurrencyPolicy(policy) {
			writeError(w, http.StatusBadRequest, errBadConcurrencyPolicy)
			return
		}
		updated.ConcurrencyPolicy = policy
	}

	if existing.Type == store.TriggerTypeCron {
		if req.CronSpec == "" {
			writeError(w, http.StatusBadRequest, errors.New("cronSpec is required for a cron trigger"))
			return
		}
		next, err := nextCronFire(req.CronSpec, time.Now())
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		specChanged := req.CronSpec != existing.CronSpec
		updated.CronSpec = req.CronSpec
		switch {
		case !updated.Enabled:
			updated.NextFireAt = nil
		case specChanged || !existing.Enabled || existing.NextFireAt == nil:
			updated.NextFireAt = &next
		}
	}

	webhook := existing.Type == store.TriggerTypeWebhook
	wantSecret := r.URL.Query().Get("rotateSecret") == "1" || req.RotateSecret
	wantSigningKey := r.URL.Query().Get("rotateSigningKey") == "1" || req.RotateSigningKey
	if (wantSecret || wantSigningKey) && !webhook {
		writeError(w, http.StatusBadRequest, errNothingToRotate)
		return
	}

	// Refused for a trigger already signed and for one this same edit signs.
	if wantSecret && (existing.SigningKey != "" || wantSigningKey) {
		writeError(w, http.StatusBadRequest, errSignedTriggerHasNoSecret)
		return
	}

	var secret string
	if wantSecret {
		sec, err := newWebhookSecret()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		secret = sec
		updated.SecretHash = store.HashToken(sec)
	}

	// ?rotateSigningKey=1 mints a fresh HMAC signing key for a webhook trigger,
	// returned once. It doubles as the "enable signing" path for an unsigned
	// trigger. After this the trigger requires signed requests, so the caller
	// must start signing and its bearer secret stops being read, so the same edit
	// clears the hash rather than leaving a credential the receiver has
	// stopped consulting.
	// Signing does not come back off.
	var signingKey string
	if wantSigningKey {
		sk, err := newSigningKey()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		signingKey = sk
		updated.SigningKey = sk
		updated.SecretHash = ""
	}

	if err := s.Triggers.UpdateTrigger(updated); err != nil {
		writeSentinelErr(w, err)
		return
	}
	// Reflect the store-set updated_at back to the caller.
	fresh, err := s.Triggers.GetTrigger(updated.ID, owner)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}

	// A rotation is the security-interesting half of an edit, so it is named in the details.
	s.recordAudit(r, owner, auditActionTriggerUpdate, store.AuditOutcomeSuccess, "trigger", fresh.ID,
		map[string]any{"enabled": fresh.Enabled, "rotatedSecret": secret != "", "rotatedSigningKey": signingKey != ""})
	resp := triggerCreateResponse{triggerView: s.triggerView(r, fresh), Secret: secret, SigningKey: signingKey}
	// A replayed rotation says it happened without handing the new credential out twice.
	holdReplyInstead(r, triggerCreateResponse{triggerView: resp.triggerView})
	writeJSON(w, http.StatusOK, resp)
}

// updatedSourceConfig applies an edit to an sns or s3 trigger's source. A value is checked only
// when it changes, so a trigger saved before the check can still be switched off.
func updatedSourceConfig(t store.Trigger, req triggerUpdateRequest) (map[string]string, error) {
	s3 := t.Type == store.TriggerTypeS3
	if !s3 && (req.S3Bucket != nil || req.S3Prefix != nil || req.S3Suffix != nil) {
		return nil, errS3FieldsNeedS3
	}
	if !s3 && t.Type != store.TriggerTypeSNS && req.SNSTopicARN != nil {
		return nil, errTopicNeedsSNS
	}
	config := maps.Clone(t.Config)
	for _, f := range []struct {
		key   string
		value *string
		check func(string) error
	}{
		{"bucket", req.S3Bucket, validBucket},
		{"topicArn", req.SNSTopicARN, validTopicARN},
		{"prefix", req.S3Prefix, nil},
		{"suffix", req.S3Suffix, nil},
	} {
		if f.value == nil {
			continue
		}
		v := *f.value
		// A prefix or suffix is matched as written, spaces and all.
		if f.check != nil {
			v = strings.TrimSpace(v)
		}
		if v == config[f.key] {
			continue
		}
		if f.check != nil {
			if err := f.check(v); err != nil {
				return nil, err
			}
		}
		if config == nil {
			config = map[string]string{}
		}
		if v == "" {
			delete(config, f.key)
		} else {
			config[f.key] = v
		}
	}
	return config, nil
}

func (s *Server) deleteTrigger(w http.ResponseWriter, r *http.Request) {
	_, obj, err := store.OwnedTrigger(s.Triggers, r.PathValue("id"), s.ownerID(r))
	if err != nil {
		s.refuseUnread(r, authz.ActionTriggerDelete, "trigger", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionTriggerDelete, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if err := s.Triggers.DeleteTrigger(r.PathValue("id"), s.ownerID(r)); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, s.ownerID(r), auditActionTriggerDelete, store.AuditOutcomeSuccess, "trigger", r.PathValue("id"), nil)
	w.WriteHeader(http.StatusNoContent)
}

// fireTriggerRequest is the optional POST /api/triggers/{id}/fire body: runtime
// params to merge into the run's spec.arguments.parameters, so a manual fire can
// parameterize the workflow without editing it. Absent/empty
// keeps the historic param-free fire behavior.
type fireTriggerRequest struct {
	Params map[string]string `json:"params,omitempty"`
}

// fireTrigger is the manual entry point: POST /api/triggers/{id}/fire. It loads
// the owner's trigger and dispatches a run tagged with the trigger id.
func (s *Server) fireTrigger(w http.ResponseWriter, r *http.Request) {
	owner := s.ownerID(r)
	t, obj, err := store.OwnedTrigger(s.Triggers, r.PathValue("id"), owner)
	if err != nil {
		s.refuseUnread(r, authz.ActionTriggerRun, "trigger", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionTriggerRun, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	// A manual fire optionally carries a JSON body with runtime params to merge into
	// the run. The body is optional: an empty request keeps
	// today's param-free behavior; a malformed non-empty body is a 400.
	var params map[string]string
	if body, err := readBody(r); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	} else if len(body) > 0 {
		var req fireTriggerRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
			return
		}
		params = req.Params
	}
	// A manual fire is user-initiated regardless of the trigger's type: source
	// "manual", actor the firing user.
	// Caller-bearing path: thread the caller's team ids so a referenced team-visible
	// WFT resolves at deploy time.
	teamIDs, err := s.callerTeamIDs(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	runID, err := s.dispatchRunFrom(runOrigin{principal: principalOf(r)}, owner, t.WorkflowID, t.ConnectorID, t.Namespace, t.ArgoInstanceID, t.ID, "manual", s.actorID(r), teamIDs, params, nil, false, nil)
	if err != nil {
		s.recordAudit(r, owner, auditActionTriggerFire, store.AuditOutcomeFailure, "trigger", t.ID,
			map[string]string{"workflowId": t.WorkflowID, "error": err.Error()})
		writeDispatchErr(w, err)
		return
	}
	s.recordAudit(r, owner, auditActionTriggerFire, store.AuditOutcomeSuccess, "trigger", t.ID,
		map[string]string{"workflowId": t.WorkflowID, "runId": runID})
	writeJSON(w, http.StatusOK, map[string]string{"runId": runID})
}

// recordTriggerFire persists a fire attempt's outcome (last_fired_at + last_error)
// for a trigger, best-effort. The event-driven fire paths (webhook + github
// receiver) call it after dispatch so a trigger that silently stopped firing,
// e.g. because its connector went offline, shows a user-visible reason in the triggers
// UI. A nil err clears any prior error. Never blocks or fails the caller; a record
// error is logged, not propagated. (The cron scheduler records its own fires.)
func (s *Server) recordTriggerFire(id string, fireErr error) {
	if s.Triggers == nil {
		return
	}
	msg := ""
	if fireErr != nil {
		msg = fireErr.Error()
	}
	if err := s.Triggers.RecordTriggerFire(id, time.Now(), msg); err != nil {
		log.Printf("trigger %s: record fire: %v", id, err)
	}
}

// requireEnrolledConnector confirms the connector is the owner's and enrolled,
// so a created trigger can actually dispatch.
func (s *Server) requireEnrolledConnector(connectorID, owner string) error {
	c, err := s.dispatchConnector(connectorID, owner)
	if err != nil {
		return err
	}
	if !c.Enrolled {
		return errConnectorNotEnrolled
	}
	if isMachine(c) {
		return &badRequest{errMachineNeedsAPerson}
	}
	return nil
}

// requireServedNamespace refuses a namespace an online cluster says it does not serve. A cluster that is
// offline, has reported nothing, or serves every namespace (reported as "") is not refused.
func (s *Server) requireServedNamespace(connectorID, owner, argoInstanceID, namespace string) error {
	c, err := s.Connectors.GetConnector(connectorID, owner)
	if err != nil {
		return err
	}
	if connectorStatus(c, time.Now()) != store.ConnectorStatusOnline {
		return nil
	}
	served := []string{}
	for _, si := range c.ServedInstances {
		if argoInstanceID != "" && si.ArgoInstanceID != argoInstanceID {
			continue
		}
		if si.Namespace == "" || si.Namespace == namespace {
			return nil
		}
		served = append(served, si.Namespace)
	}
	if len(served) == 0 {
		return nil
	}
	slices.Sort(served)
	served = slices.Compact(served)
	msg := fmt.Sprintf("%s does not serve the namespace %s. It serves %s.", c.Name, namespace, strings.Join(served, ", "))
	return &badRequest{errors.New(msg)}
}

func validTriggerType(t string) bool {
	switch t {
	case store.TriggerTypeManual, store.TriggerTypeCron, store.TriggerTypeWebhook,
		store.TriggerTypeGithub, store.TriggerTypeSNS, store.TriggerTypeS3:
		return true
	default:
		return false
	}
}

// isPushGithubTrigger reports whether t is the one kind of trigger a path filter
// can be honoured on. An empty GitEvent is a github trigger written before the
// column and has always meant push.
func isPushGithubTrigger(t store.Trigger) bool {
	return t.Type == store.TriggerTypeGithub &&
		(t.GitEvent == "" || t.GitEvent == store.GitEventPush)
}

func validGitEvent(e string) bool {
	switch e {
	case store.GitEventPush, store.GitEventPullRequest, store.GitEventTag:
		return true
	default:
		return false
	}
}

// errRepoScopeIncomplete is what the gate answers instead of "no" when it could
// not read every account the caller has connected. The list it searched is the
// one the dropdown shows, and that list is now allowed to be short, so a miss in
// it does not mean the repo is out of scope; it can equally mean the account
// holding it is the one that did not answer. Saying "not in your installed
// repositories" there is a refusal naming the wrong guard.
var errRepoScopeIncomplete = errors.New("Couldn't check every GitHub account this team has connected")

// callerRepoInScope reports whether fullName ("owner/name") is among the repos
// the caller may bind a github trigger to: the repos reachable through the
// caller's own claimed App installations, the same set the repo dropdown
// (GET /api/git/repos) is populated from, RBAC-filtered when RBAC is on. It
// returns false (not an error) when the GitHub App is unconfigured, so a github
// trigger cannot be created without the App.
//
// It fails closed on a partial list, and the asymmetry matters. A
// hit is complete evidence whatever else failed: an account that answered named
// this repo, and no absent account can unname it. A miss is not, so a miss with
// an account still unread is errRepoScopeIncomplete and not a refusal. That
// keeps the gate from ever binding a trigger to a repo nobody showed us, which
// is its job: the receiver fires on full_name across every owner.
func (s *Server) callerRepoInScope(r *http.Request, fullName string) (bool, error) {
	repos, unreachable, err := s.callerRepos(r)
	if err != nil {
		return false, err
	}
	// Before the RBAC filter: a repo shown but not writable is an authz refusal.
	shown := namesRepo(repos, fullName)
	if s.Authz != nil {
		repos, err = s.writableRepos(r, repos)
		if err != nil {
			return false, err
		}
	}
	if namesRepo(repos, fullName) {
		return true, nil
	}
	if !shown && len(unreachable) > 0 {
		return false, fmt.Errorf("%w, so we can't tell whether %s is yours. GitHub didn't answer for %s. Try again in a minute.",
			errRepoScopeIncomplete, fullName, unreachableAccountNames(unreachable))
	}
	return false, nil
}

// namesRepo reports whether fullName is among repos.
func namesRepo(repos []ghapp.Repo, fullName string) bool {
	for _, rp := range repos {
		if rp.FullName() == fullName {
			return true
		}
	}
	return false
}

// unreachableAccountNames renders the accounts that did not answer for a sentence
// somebody reads. Naming them is the point: "some account failed" is the empty
// list with extra words.
func unreachableAccountNames(unreachable []unreachableAccount) string {
	names := make([]string, 0, len(unreachable))
	for _, u := range unreachable {
		names = append(names, u.Account)
	}
	return strings.Join(names, ", ")
}

// nextCronFire parses a standard 5-field cron spec and returns the next fire time
// at or after now. An unparseable spec is a caller error.
func nextCronFire(spec string, now time.Time) (time.Time, error) {
	sched, err := cron.ParseStandard(spec)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid cron spec: %w", err)
	}
	next := sched.Next(now)
	// A syntactically valid but unsatisfiable spec (e.g. "0 0 30 2 *") makes
	// Next return the zero time. That zero is always "due", which would pin the
	// trigger to fire every scheduler tick forever, so reject it here.
	if next.IsZero() {
		return time.Time{}, fmt.Errorf("cron spec %q has no upcoming fire time", spec)
	}
	return next, nil
}

// webhookURL builds the public receiver URL for a webhook trigger from the
// request host, unless an endpoint is configured.
func (s *Server) webhookURL(r *http.Request, id string) string {
	return s.publicEndpoint(r) + "/api/triggers/" + id + "/webhook"
}

// snsURL builds the public SNS receiver URL for an sns trigger, the endpoint to
// paste into an SNS HTTPS subscription. Mirrors webhookURL.
func (s *Server) snsURL(r *http.Request, id string) string {
	return s.publicEndpoint(r) + "/api/triggers/" + id + "/sns"
}
