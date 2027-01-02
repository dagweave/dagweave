package api

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/mailer"
	"github.com/dagweave/dagweave/notify"
	"github.com/dagweave/dagweave/store"
)

// RunFailureNotifier fires an out-of-band alert the first time a run fails, and the
// retraction when a later report takes that verdict back. The connector status path
// calls both best-effort and at most once per edge (guarded by store.Run.JustFailed
// and store.Run.JustUnfailed); a nil notifier disables the whole feature.
type RunFailureNotifier interface {
	NotifyRunFailed(ctx context.Context, run store.Run)
	NotifyRunCorrected(ctx context.Context, run store.Run)
	NotifyRunAwaiting(ctx context.Context, run store.Run)
}

// ConnectorOfflineNotifier fires an out-of-band alert the first time a connector
// transitions online->offline, so a silently dead connector surfaces to its owner
// instead of only manifesting as failing runs. The connector reaper calls it
// best-effort and exactly once per outage (guarded by the store's online->offline
// edge, mirroring how RunFailureNotifier is guarded by store.Run.JustFailed); a nil
// notifier disables the feature.
type ConnectorOfflineNotifier interface {
	NotifyConnectorOffline(ctx context.Context, c store.Connector, at time.Time)
}

// notifierUserLookup is the sliver of the auth store the notifier needs: resolving
// the team owners' emails when no explicit recipient override is configured.
type notifierUserLookup interface {
	UserByID(ctx context.Context, id string) (auth.User, error)
}

// notifierWorkflowNamer resolves a human workflow name for the alert (best-effort).
type notifierWorkflowNamer interface {
	List(ownerID string) ([]store.Summary, error)
}

// runNotifier is the default RunFailureNotifier. It reads the owning team's
// notification settings and, when enabled, sends an email and/or posts to Slack.
// Every send is best-effort: an error is logged and swallowed, never propagated,
// so a notification failure can never block or fail a connector status update.
type runNotifier struct {
	teams     auth.TeamStore
	users     notifierUserLookup
	workflows notifierWorkflowNamer
	mail      mailer.Mailer
	slack     *notify.SlackNotifier
	baseURL   string
}

// NewRunNotifier builds the default run-failure notifier. Any of mail/slack/users/
// workflows may be nil; the notifier degrades gracefully (skips that channel or
// falls back to the run's workflow id / no recipient).
func NewRunNotifier(teams auth.TeamStore, users notifierUserLookup, workflows notifierWorkflowNamer, mail mailer.Mailer, slack *notify.SlackNotifier, baseURL string) *runNotifier {
	return &runNotifier{teams: teams, users: users, workflows: workflows, mail: mail, slack: slack, baseURL: baseURL}
}

// NotifyRunFailed sends the configured channels for a just-failed run. It is a
// no-op when the team has no settings, the master toggle is off, or no channel is
// configured, so the feature stays inert until an owner/admin turns it on.
func (n *runNotifier) NotifyRunFailed(ctx context.Context, run store.Run) {
	// A rejection is somebody's decision, not a failure to alert on.
	if run.Rejection() != nil {
		return
	}
	// The team's channels are for the team's runs, and a run on somebody's machine is theirs.
	if n.teams == nil || run.LocalOwnerUserID != "" {
		return
	}
	settings, err := n.teams.GetNotificationSettings(ctx, run.OwnerID)
	if err != nil || !settings.NotifyOnFailure {
		return
	}

	wfName := n.workflowName(run)
	link := n.runLink(run.ID)

	// Email (channel 1). Recipient is the explicit override, else the team's owners.
	if n.mail != nil {
		subject := fmt.Sprintf("dagweave run failed: %s", wfName)
		for _, to := range n.recipients(ctx, run.OwnerID, settings) {
			if err := n.mail.SendRunFailed(ctx, to, subject, runFailedEmailBody(wfName, run, link)); err != nil {
				log.Printf("[notify] run-failed email for run %s: %v", run.ID, err)
			}
		}
	}

	// Slack (channel 2). Only attempted when the team configured a webhook.
	if settings.SlackWebhookURL != "" && n.slack != nil {
		if err := n.slack.Send(ctx, settings.SlackWebhookURL, runFailedSlackText(wfName, run, link)); err != nil {
			log.Printf("[notify] run-failed slack for run %s: %v", run.ID, err)
		}
	}
}

// NotifyRunCorrected withdraws a failure alert this notifier already sent, over the
// same two channels and behind the same switch: a team that never asked to hear that
// a run failed was never told, and has nothing to be told back. The run may be
// running again rather than finished, so the message quotes the phase the row now
// holds instead of announcing a success.
func (n *runNotifier) NotifyRunCorrected(ctx context.Context, run store.Run) {
	// The team's channels are for the team's runs, and a run on somebody's machine is theirs.
	if n.teams == nil || run.LocalOwnerUserID != "" {
		return
	}
	settings, err := n.teams.GetNotificationSettings(ctx, run.OwnerID)
	if err != nil || !settings.NotifyOnFailure {
		return
	}

	wfName := n.workflowName(run)
	link := n.runLink(run.ID)

	if n.mail != nil {
		subject := fmt.Sprintf("dagweave run did not fail: %s", wfName)
		for _, to := range n.recipients(ctx, run.OwnerID, settings) {
			if err := n.mail.SendRunFailed(ctx, to, subject, runCorrectedEmailBody(wfName, run, link)); err != nil {
				log.Printf("[notify] run-corrected email for run %s: %v", run.ID, err)
			}
		}
	}

	if settings.SlackWebhookURL != "" && n.slack != nil {
		if err := n.slack.Send(ctx, settings.SlackWebhookURL, runCorrectedSlackText(wfName, run, link)); err != nil {
			log.Printf("[notify] run-corrected slack for run %s: %v", run.ID, err)
		}
	}
}

// NotifyRunAwaiting says a run has started waiting for an approval at run.JustAwaiting,
// over the same two channels and behind a switch of its own.
func (n *runNotifier) NotifyRunAwaiting(ctx context.Context, run store.Run) {
	// The team's channels are for the team's runs, and a run on somebody's machine is theirs.
	if n.teams == nil || run.LocalOwnerUserID != "" || run.Rejection() != nil {
		return
	}
	settings, err := n.teams.GetNotificationSettings(ctx, run.OwnerID)
	if err != nil {
		log.Printf("[notify] run-awaiting settings for run %s: %v", run.ID, err)
		return
	}
	if !settings.NotifyOnApproval {
		return
	}

	wfName := n.workflowName(run)
	link := n.runLink(run.ID)
	said := fmt.Sprintf("%s is waiting for approval at %s.", wfName, strings.Join(run.JustAwaiting, ", "))

	if n.mail != nil {
		subject := fmt.Sprintf("dagweave run needs approval: %s", wfName)
		for _, to := range n.recipients(ctx, run.OwnerID, settings) {
			if err := n.mail.SendRunFailed(ctx, to, subject, fmt.Sprintf("%s\n\nView the run: %s\n", said, link)); err != nil {
				log.Printf("[notify] run-awaiting email for run %s: %v", run.ID, err)
			}
		}
	}

	if settings.SlackWebhookURL != "" && n.slack != nil {
		text := fmt.Sprintf(":raised_hand: %s\n<%s|View run %s>", said, link, run.ID)
		if err := n.slack.Send(ctx, settings.SlackWebhookURL, text); err != nil {
			log.Printf("[notify] run-awaiting slack for run %s: %v", run.ID, err)
		}
	}
}

// NotifyConnectorOffline alerts a connector's owner that it went offline, over the
// same channels as run-failure alerts but behind its own switch:
// NotifyOnFailure is "Alert when a run fails" in the UI and never mentions
// connectors, so an owner who declined per-run mail was never asked this question,
// and gating on it would make the reaper's alert unreachable.
// Recipient resolution mirrors NotifyRunFailed (explicit override, else the team's
// owners). Every send is best-effort; an error is logged and swallowed so a
// notification failure can never disrupt the reaper's sweep.
func (n *runNotifier) NotifyConnectorOffline(ctx context.Context, c store.Connector, at time.Time) {
	if n.teams == nil {
		return
	}
	// A failed settings read must not silence the alert; the fallback is the owner.
	settings, err := n.teams.GetNotificationSettings(ctx, c.OwnerID)
	if err != nil {
		log.Printf("[notify] connector-offline settings for connector %s: %v", c.ID, err)
	}
	// Read as the mute, so an unset column and a failed read above both still alert.
	if settings.MuteConnectorOffline {
		return
	}

	link := n.connectorsLink()

	if n.mail != nil {
		subject := fmt.Sprintf("dagweave %s offline: %s", offlineNoun(c), c.Name)
		for _, to := range n.recipients(ctx, c.OwnerID, settings) {
			if err := n.mail.SendRunFailed(ctx, to, subject, connectorOfflineEmailBody(c, at, link)); err != nil {
				log.Printf("[notify] connector-offline email for connector %s: %v", c.ID, err)
			}
		}
	}

	if settings.SlackWebhookURL != "" && n.slack != nil {
		if err := n.slack.Send(ctx, settings.SlackWebhookURL, connectorOfflineSlackText(c, at, link)); err != nil {
			log.Printf("[notify] connector-offline slack for connector %s: %v", c.ID, err)
		}
	}
}

// workflowName resolves a display name for the run's workflow, falling back to the
// workflow id when the store has no name or cannot be read (or no workflow store is wired).
func (n *runNotifier) workflowName(run store.Run) string {
	return workflowDisplayName(n.workflows, run)
}

// workflowDisplayName is that lookup as a free function, because the github check
// run names itself after the workflow too and two spellings of "what is this run
// called" would drift.
func workflowDisplayName(namer notifierWorkflowNamer, run store.Run) string {
	if namer != nil {
		list, err := namer.List(run.OwnerID)
		if err != nil {
			log.Printf("[notify] naming the workflow of run %s: %v", run.ID, err)
		}
		for _, sum := range list {
			if sum.ID == run.WorkflowID {
				if sum.Name != "" {
					return sum.Name
				}
				break
			}
		}
	}
	if run.WorkflowID != "" {
		return run.WorkflowID
	}
	return run.ID
}

// recipients is who an alert email goes to: the team's override address, else its owners.
func (n *runNotifier) recipients(ctx context.Context, teamID string, settings auth.NotificationSettings) []string {
	if settings.NotifyEmail != "" {
		return []string{settings.NotifyEmail}
	}
	return teamOwnerEmails(ctx, n.teams, n.users, teamID)
}

// teamOwnerEmails is the address of every owner-role member who has not muted the
// team's alerts. A team made with "Create a team" has an id no user shares, so
// reading its id as a user found nobody. A team with no owner rows at all falls back
// to that read, which is exact for a personal team (teams.id == users.id). Rows that
// could not be read are not that case: the owner in them may have muted.
func teamOwnerEmails(ctx context.Context, teams auth.TeamStore, users notifierUserLookup, teamID string) []string {
	out := []string{}
	if users == nil {
		return out
	}
	hasOwner := false
	if teams != nil {
		members, err := teams.ListMembers(ctx, teamID)
		if err != nil {
			log.Printf("[notify] listing owners of team %s: %v", teamID, err)
			return out
		}
		for _, m := range members {
			if m.Role != auth.RoleOwner {
				continue
			}
			hasOwner = true
			if m.MuteAlerts {
				continue
			}
			if u, err := users.UserByID(ctx, m.UserID); err == nil && u.Email != "" {
				out = append(out, u.Email)
			}
		}
	}
	if !hasOwner {
		if u, err := users.UserByID(ctx, teamID); err == nil && u.Email != "" {
			out = append(out, u.Email)
		}
	}
	return out
}

// runLink builds the in-app URL for a run from the app base URL. With no base URL
// configured it returns a relative path.
func (n *runNotifier) runLink(runID string) string {
	return runLink(n.baseURL, runID)
}

// runLink is that path as a free function, shared with the github check run so the
// route only has to be spelled once.
func runLink(baseURL, runID string) string {
	return strings.TrimRight(baseURL, "/") + "/runs/" + runID
}

// connectorsLink is the app's Clusters page, which web/src/route.ts serves at
// /settings/clusters; with no base URL configured it is that path alone.
func (n *runNotifier) connectorsLink() string {
	return strings.TrimRight(n.baseURL, "/") + "/settings/clusters"
}

// offlineNoun is what the person reading the alert calls the thing that went away.
func offlineNoun(c store.Connector) string {
	if isMachine(c) {
		return "machine"
	}
	return "cluster"
}

// connectorOfflineEmailBody composes the plain-text offline-alert email: the
// cluster's name, when it went offline, the operational impact, and a link to the
// Clusters page.
func connectorOfflineEmailBody(c store.Connector, at time.Time, link string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Your %s %q%s went offline at %s and can no longer run workflows.\n\n",
		offlineNoun(c), c.Name, machineSuffix(c), at.Format(time.RFC1123))
	fmt.Fprint(&b, "Runs sent to it will fail until it reconnects.\n")
	fmt.Fprintf(&b, "\nSee your clusters and their logs: %s\n", link)
	return b.String()
}

// connectorOfflineSlackText composes the concise Slack offline alert.
func connectorOfflineSlackText(c store.Connector, at time.Time, link string) string {
	return fmt.Sprintf(
		":electric_plug: dagweave %s *%s*%s went offline at %s and can no longer run workflows. "+
			"Runs will fail until it reconnects.\n<%s|Open Clusters>",
		offlineNoun(c), c.Name, machineSuffix(c), at.Format(time.RFC1123), link)
}

// The name is a human's label, so it can say anything. ClusterID is the machine's own.
func machineSuffix(c store.Connector) string {
	if c.ClusterID == "" {
		return ""
	}
	return " on " + c.ClusterID
}

// runFailedEmailBody composes the plain-text email body: the failing node + message
// (reusing the run's denormalised root cause) and a link back to the run.
func runFailedEmailBody(wfName string, run store.Run, link string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Your dagweave run for %q failed.\n\n", wfName)
	if run.RootCauseNode != "" {
		fmt.Fprintf(&b, "Failed step: %s\n", run.RootCauseNode)
	}
	if msg := failureDetail(run); msg != "" {
		fmt.Fprintf(&b, "Error: %s\n", msg)
	}
	fmt.Fprintf(&b, "\nView the run: %s\n", link)
	return b.String()
}

// runCorrectedEmailBody says what the earlier email got wrong and nothing else. It
// does not repeat the failure it is withdrawing: that mail is still in the same
// inbox, and the only new fact is that it was not true.
func runCorrectedEmailBody(wfName string, run store.Run, link string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Your dagweave run for %q did not fail.\n\n", wfName)
	fmt.Fprintf(&b, "We emailed you that it had. A later report from the connector replaced that verdict, and the run is now %s.\n",
		strings.ToUpper(run.Phase))
	fmt.Fprintf(&b, "\nView the run: %s\n", link)
	return b.String()
}

// runCorrectedSlackText is the same retraction, short.
func runCorrectedSlackText(wfName string, run store.Run, link string) string {
	return fmt.Sprintf(
		":leftwards_arrow_with_hook: dagweave run did not fail after all: *%s*"+
			"\nAn earlier alert said it failed. A later report replaced that verdict, and the run is now %s."+
			"\n<%s|View run %s>",
		wfName, strings.ToUpper(run.Phase), link, run.ID)
}

// runFailedSlackText composes the concise Slack message.
func runFailedSlackText(wfName string, run store.Run, link string) string {
	var b strings.Builder
	fmt.Fprintf(&b, ":rotating_light: dagweave run failed: *%s*", wfName)
	if run.RootCauseNode != "" {
		fmt.Fprintf(&b, "\nFailed step: `%s`", run.RootCauseNode)
	}
	if msg := failureDetail(run); msg != "" {
		fmt.Fprintf(&b, "\n%s", msg)
	}
	fmt.Fprintf(&b, "\n<%s|View run %s>", link, run.ID)
	return b.String()
}

// failureDetail prefers the denormalised root-cause message, falling back to the
// run-level message.
func failureDetail(run store.Run) string {
	if stop := run.Stop(); stop != nil {
		return stop.Words()
	}
	if run.RootCauseMessage != "" {
		return run.RootCauseMessage
	}
	return run.Message
}
