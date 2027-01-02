"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { api, ApiError, type LogUsage } from "./api";
import { argoInstance, DISPATCH_ROLE_LABEL } from "./auditSentence";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";
import { LogStorageCard } from "./LogStorageCard";
import { OrganisationPane } from "./OrganisationPane";
import { GroupAccess, RemoveMemberDialog } from "./RemoveMemberDialog";
import { takersFrom } from "./ShareTaker";
import { whoseTeam } from "./TeamMenu";
import { usePane } from "./useDialog";
import { routePath } from "./route";
import { useLeaveGuard } from "./settingsGuard";
import { MachineSignInLimit, RedirectAddresses, SsoStepHead, SsoTestResult, changeSignOn, requireSignOn, useSsoTest } from "./ssoSteps";
import { WaitingPermissions } from "./WaitingPermissions";
import type {
  NotificationSummary,
  Connector,
  ConnectorMenu,
  DispatchRole,
  DispatchScope,
  DispatchScopingMode,
  EphemeralNamespaceMode,
  Grant,
  Group,
  GroupEntry,
  InviteMail,
  SASpec,
  SSOConnection,
  SSORole,
  Team,
  TeamInvite,
  TeamMember,
  TeamRole,
  WaitingPermission,
} from "./types";

type Props = {
  // Opens the server setup steps on Sign-in.
  instanceAdmin: boolean;
  // Told which panes this team offers, so the Settings list can show them.
  onSections?: (sections: TeamSection[], teamsRead: boolean) => void;
  // Called after a successful team switch so the app can refresh its scoping.
  onSwitched: () => void;
  // The pane in the URL (/settings/<pane>). An unavailable or unknown pane falls back to people the same way a stale one does.
  pane?: string;
};

const ROLES: TeamRole[] = ["owner", "admin", "editor", "viewer"];

// What each role can do, read off roleCaps in authz/model.go.
const ROLE_NOTE: Record<TeamRole, string> = {
  owner: "Everything an admin can do, plus making other owners.",
  admin: "Adds and removes people, changes team settings, deletes workflows and approves requests.",
  editor: "Builds, saves and runs workflows. Can't delete them or manage people.",
  viewer: "Reads every workflow, run and log in this team, including artifacts. Can't change or run anything.",
};

const VIEWER_GRANT_NOTE = "Viewer: can only start workflows shared with them as Can run.";

const ROLE_RANK: Record<TeamRole, number> = { viewer: 0, editor: 1, admin: 2, owner: 3 };

// Names only the ways in use, so "on" is never said of an alert nobody can receive.
function memberAlertStatus(s: NotificationSummary): string {
  if (!s.notifyOnFailure && !s.notifyOnApproval && !s.notifyOnConnectorOffline) {
    return "This team's alerts are off. Ask an admin to turn them on.";
  }
  const alerts = andList([s.notifyOnFailure && "failed runs", s.notifyOnApproval && "runs waiting for approval", s.notifyOnConnectorOffline && "clusters going offline"]);
  if (!s.email && !s.slack) {
    return `Alerts are on for ${alerts}, but no one can receive them: this team has no email or Slack set up. Ask an admin.`;
  }
  return `On for ${alerts}, by ${andList([s.email && "email", s.slack && "Slack"])}.`;
}

function roleName(r: TeamRole): string {
  return r.charAt(0).toUpperCase() + r.slice(1);
}

export type TeamSection = { id: string; label: string; count?: number };

// Which pane of the selected team the Settings list is pointing at.
export const TEAM_SECTIONS = [
  "team",
  "people",
  "groups",
  "signin",
  "notifications",
  "scoping",
  "namespaces",
  "identity",
  "organisation",
  "storage",
] as const;
type Section = (typeof TEAM_SECTIONS)[number];

// Roster initials: "ada.lovelace@x.com" -> "AL", "root@x.com" -> "R".
function monogram(email: string): string {
  const local = email.split("@")[0] ?? "";
  const parts = local.split(/[._-]+/).filter(Boolean);
  const letters = parts
    .slice(0, 2)
    .map((p) => p[0])
    .join("");
  return (letters || email.slice(0, 1) || "?").toUpperCase();
}

function expiryLabel(iso: string): string {
  const t = new Date(iso).getTime();
  return Number.isNaN(t) ? "" : `Expires ${new Date(t).toLocaleDateString()}`;
}

// Why a seam's pane is showing no controls. A team that cannot have the feature
// and a deployment that never wired it must not produce the same empty rail.
type SeamState =
  | { kind: "loading" }
  | { kind: "ready" }
  | { kind: "off" }
  | { kind: "failed"; message: string };

// Read off the status the route itself answered, which is the browser being told
// and not inferring.
function seamFrom(e: unknown): SeamState {
  if (e instanceof ApiError && e.status === 404) return { kind: "off" };
  return { kind: "failed", message: e instanceof Error ? e.message : String(e) };
}

// What a pane says instead of controls it cannot offer. A failure reads as a
// failure and not as an absence, because reloading fixes one and not the other.
function SeamNotice({
  state,
  off,
}: {
  state: SeamState;
  off: string;
}) {
  switch (state.kind) {
    case "loading":
      return <p className="modal-hint">Loading…</p>;
    case "off":
      return <p className="modal-hint">{off}</p>;
    case "failed":
      return <LoadFailure message={state.message} />;
    default:
      return null;
  }
}

// The one sentence for a load that never answered, so no pane invents its own.
const LOAD_FAILED = "Could not load this section. Reload to try again.";

function LoadFailure({ message }: { message: string }) {
  return (
    <p className="modal-error">
      {LOAD_FAILED} ({message})
    </p>
  );
}

// The sentence for each seam, in the register the app settled on six times over
// before it was collected: name the capability and name who can act.
const SCOPING_OFF =
  "Dispatch scoping isn't set up here. Ask whoever installed Dagweave to turn it on.";
const NAMESPACES_OFF =
  "Managed namespaces aren't set up here. Ask whoever installed Dagweave to turn them on.";
const IDENTITY_OFF =
  "Run identity isn't set up here. Ask whoever installed Dagweave to turn it on.";

// The provider a saved connection names, blank when there is no connection.
function savedProvider(conn: SSOConnection | null): string {
  return conn?.domain ? conn.provider ?? "google" : "";
}

// Team management: a two-pane panel matching the workflows browser. The rail
// holds the caller's teams and the sections of the selected one; the main pane
// holds a section at a time. People is the main section, where the roster and the
// not-yet-accepted invites read as one list. Add/role/remove controls only render
// for an owner or admin; otherwise the roster is read-only.
export function TeamSettingsModal({ instanceAdmin, onSections, onSwitched, pane }: Props) {
  const dialog = usePane();
  const [teams, setTeams] = useState<Team[]>([]);
  // The team list has answered, or failed to.
  const [teamsRead, setTeamsRead] = useState(false);
  const [activeTeamId, setActiveTeamId] = useState("");
  // Which team's members are shown. Defaults to the active team once loaded.
  const [selectedId, setSelectedId] = useState("");
  const [members, setMembers] = useState<TeamMember[]>([]);
  const section = (pane ?? "people") as Section;
  const [openAt] = useState(pane);
  const [sso, setSso] = useState<SSOConnection | null>(null);
  const [ssoDomain, setSsoDomain] = useState("");
  // The address the Admin SDK is read as. Blank on submit keeps the stored one.
  const [ssoSubject, setSsoSubject] = useState("");
  // One Google group mapped onto a new dagweave group, which is the only way a mapping is written.
  const [mapIdpGroup, setMapIdpGroup] = useState("");
  const [mapGroupName, setMapGroupName] = useState("");
  const [mapRole, setMapRole] = useState<SSORole>("editor");
  const [ssoError, setSsoError] = useState<string | null>(null);
  // The provider the next save names. Seeded from the connection, or the server's only provider.
  const [ssoProvider, setSsoProvider] = useState("");
  const ssoRef = useRef(sso);
  ssoRef.current = sso;
  // Settles with the latest write of the sign-on settings; each write replaces it.
  const ssoWriting = useRef<Promise<unknown>>(Promise.resolve());
  const ssoErrorRef = useRef(ssoError);
  ssoErrorRef.current = ssoError;
  const ssoProviders = sso?.providers ?? [];
  // What the select shows before anybody touches it.
  const ssoUnedited = savedProvider(sso) || ssoProviders[0]?.id || "google";
  const ssoProviderId = ssoProvider || ssoUnedited;
  // SAML and a GitHub org run the same four steps as OIDC: their groups also arrive with the sign-in.
  const ssoGitHub = ssoProviderId === "github";
  const ssoOIDC = ssoProviderId === "oidc" || ssoProviderId === "saml" || ssoGitHub;
  const ssoProviderView = ssoProviders.find((p) => p.id === ssoProviderId);
  const ssoName = ssoOIDC ? ssoProviderView?.name ?? "your identity provider" : "Google";
  const ssoIssuer = ssoProviderView?.issuer;
  const [confirming, setConfirming] = useState<Confirmation | null>(null);

  const [error, setError] = useState<string | null>(null);
  const [membersError, setMembersError] = useState<string | null>(null);

  // New-team form.
  const [newName, setNewName] = useState("");
  const [creating, setCreating] = useState(false);
  // Null is both "not loaded yet" and "nothing metered": neither draws a card.
  const [usage, setUsage] = useState<LogUsage | null>(null);
  // Set when the meter could not be read at all, which its 404 is not.
  const [usageError, setUsageError] = useState<string | null>(null);
  // One email + role feeds both an invite link and a straight add.
  const [personEmail, setPersonEmail] = useState("");
  const [personRole, setPersonRole] = useState<TeamRole>("editor");
  // Set when an invite found an account and added it straight away.
  const [added, setAdded] = useState<{ email: string; role: TeamRole } | null>(null);
  const [roleChanged, setRoleChanged] = useState<{ m: TeamMember; from: TeamRole; to: TeamRole } | null>(null);
  const [meId, setMeId] = useState("");
  const [meEmail, setMeEmail] = useState("");
  const [busy, setBusy] = useState(false);

  // Notifications (owner/admin only). Loaded per selected team; the connector alert is held as its mute.
  const [notifyOnFailure, setNotifyOnFailure] = useState(false);
  const [notifyOnApproval, setNotifyOnApproval] = useState(false);
  const [muteConnectorOffline, setMuteConnectorOffline] = useState(false);
  const [emailSetUp, setEmailSetUp] = useState(true);
  const [notifyEmail, setNotifyEmail] = useState("");
  const [slackWebhookUrl, setSlackWebhookUrl] = useState("");
  const [ownerEmails, setOwnerEmails] = useState<string[]>([]);
  // What a member who cannot read the settings sees of them.
  const [notifSummary, setNotifSummary] = useState<NotificationSummary | null>(null);
  const [notifSaving, setNotifSaving] = useState(false);
  const [notifError, setNotifError] = useState<string | null>(null);
  const [notifSaved, setNotifSaved] = useState(false);
  // The four fields as last loaded or saved, to tell an unsaved edit from a pane that was only opened.
  const [notifBase, setNotifBase] = useState<string | null>(null);
  // The caller's own mute, which every role has. Null until the selected team's has been read.
  const [alertsMuted, setAlertsMuted] = useState<boolean | null>(null);
  const [muteSaving, setMuteSaving] = useState(false);
  // What a late answer checks, so one team's mute never lands on another's.
  const selectedRef = useRef(selectedId);
  selectedRef.current = selectedId;

  const [removing, setRemoving] = useState<TeamMember | null>(null);
  // The address just removed, until something else happens on the pane.
  const [removed, setRemoved] = useState("");
  const removedLine = useRef<HTMLParagraphElement>(null);
  // Null until read: a grant's holder may have left then, and revoking it could stop a schedule.
  const [waiting, setWaiting] = useState<WaitingPermission[] | null>(null);
  const [waitingError, setWaitingError] = useState("");

  // Groups. Built here, with or without an identity provider behind them.
  const [groups, setGroups] = useState<Group[]>([]);
  // The team whose groups were read, "" when the read failed. Only its own list can show that a group is gone.
  const [groupsFor, setGroupsFor] = useState("");
  const [openGroupId, setOpenGroupId] = useState("");
  const [groupMembers, setGroupMembers] = useState<GroupEntry[]>([]);
  const [newGroupName, setNewGroupName] = useState("");
  // The group whose name is being edited in its header, and the name so far.
  const [renamingGroupId, setRenamingGroupId] = useState("");
  const [groupRename, setGroupRename] = useState("");
  const [groupBusy, setGroupBusy] = useState(false);
  const [groupError, setGroupError] = useState<string | null>(null);
  const [addToGroupId, setAddToGroupId] = useState("");

  // Dispatch scoping, and the ephemeral namespaces that share its seam and its load.
  const [scoping, setScoping] = useState<SeamState>({ kind: "loading" });
  const [scopingMode, setScopingMode] = useState<DispatchScopingMode>("off");
  const [scopes, setScopes] = useState<DispatchScope[]>([]);
  const [connectors, setConnectors] = useState<Connector[]>([]);
  // False until the list says otherwise; null when it could not be read, which lists the sections.
  const [hasCluster, setHasCluster] = useState<boolean | null>(false);
  const [scopeConnectorId, setScopeConnectorId] = useState("");
  const [scopeInstanceId, setScopeInstanceId] = useState("");
  const [scopeNamespace, setScopeNamespace] = useState("");
  const [scopeSubject, setScopeSubject] = useState("");
  const [scopeBusy, setScopeBusy] = useState(false);
  const [scopeError, setScopeError] = useState<string | null>(null);

  // A dagweave-owned namespace is a scope with a lifecycle, so it shares the scope list.
  const [nsConnectorId, setNsConnectorId] = useState("");
  const [nsInstanceId, setNsInstanceId] = useState("");
  const [nsName, setNsName] = useState("");
  const [nsMode, setNsMode] = useState<EphemeralNamespaceMode>("group");
  const [nsGroupId, setNsGroupId] = useState("");

  // Run identity. The menu stays empty until an operator writes permission
  // templates into Helm, which is a different absence from the seam being off.
  const [identity, setIdentity] = useState<SeamState>({ kind: "loading" });
  const [menus, setMenus] = useState<ConnectorMenu[]>([]);
  const [specs, setSpecs] = useState<SASpec[]>([]);
  const [autoApprove, setAutoApprove] = useState(false);
  const [specName, setSpecName] = useState("");
  const [specTemplateId, setSpecTemplateId] = useState("");
  const [specParams, setSpecParams] = useState<Record<string, string>>({});
  const [specScopeId, setSpecScopeId] = useState("");
  const [specSubject, setSpecSubject] = useState("");
  // The draft the Build form is editing, or "" when it builds a new one.
  const [editingSpecId, setEditingSpecId] = useState("");
  const [specBusy, setSpecBusy] = useState(false);
  const [specError, setSpecError] = useState<string | null>(null);

  // Pending invites, listed beside the members they will become.
  const [invites, setInvites] = useState<TeamInvite[]>([]);
  const [inviting, setInviting] = useState(false);
  const [inviteError, setInviteError] = useState<string | null>(null);
  // The invite just sent and what happened to its email, which decides what the screen says.
  const [sentInvite, setSentInvite] = useState<{
    id: string;
    email: string;
    link: string;
    mail: InviteMail;
  } | null>(null);
  // Only the server's reply carries a link, so only invites sent from this screen can be copied.
  const [inviteLinks, setInviteLinks] = useState<Record<string, string>>({});
  const [copiedId, setCopiedId] = useState("");

  const [renaming, setRenaming] = useState(false);
  const [teamName, setTeamName] = useState("");
  const [renameError, setRenameError] = useState<string | null>(null);

  const loadTeams = useCallback(async () => {
    setError(null);
    try {
      const res = await api.listTeams();
      setTeams(res.teams);
      setActiveTeamId(res.activeTeamId);
      setSelectedId((prev) => prev || res.activeTeamId || res.teams[0]?.id || "");
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setTeamsRead(true);
    }
  }, []);

  const loadMembers = useCallback(async (teamId: string) => {
    if (!teamId) return;
    setMembersError(null);
    try {
      setMembers(await api.listMembers(teamId));
    } catch (e) {
      setMembers([]);
      setMembersError(e instanceof Error ? e.message : String(e));
    }
  }, []);

  const loadWaiting = useCallback(async (teamId: string) => {
    let list: WaitingPermission[] | null = null;
    let failed = "";
    try {
      list = await api.listWaitingPermissions(teamId);
    } catch (e) {
      // A 404 is a deployment without teams or run permissions.
      if (e instanceof ApiError && e.status === 404) list = [];
      else failed = e instanceof Error ? e.message : String(e);
    }
    if (selectedRef.current !== teamId) return;
    setWaiting(list);
    setWaitingError(failed);
  }, []);

  const loadInvites = useCallback(async (teamId: string) => {
    if (!teamId) return;
    setInviteError(null);
    try {
      setInvites(await api.listInvites(teamId));
    } catch (e) {
      setInvites([]);
      setInviteError(e instanceof Error ? e.message : String(e));
    }
  }, []);

  const loadGroups = useCallback(async (teamId: string) => {
    if (!teamId) return;
    setGroupError(null);
    try {
      const list = await api.listGroups(teamId);
      if (selectedRef.current !== teamId) return;
      setGroups(list);
      setGroupsFor(teamId);
    } catch (e) {
      if (selectedRef.current !== teamId) return;
      setGroups([]);
      setGroupsFor("");
      setGroupError(e instanceof Error ? e.message : String(e));
    }
  }, []);

  // A 404 is the seam switched off.
  const loadScoping = useCallback(async (teamId: string) => {
    if (!teamId) return;
    setScopeError(null);
    setScoping({ kind: "loading" });
    try {
      const [{ mode }, list, conns] = await Promise.all([
        api.getDispatchScoping(),
        api.listDispatchScopes(),
        api.listConnectors(),
      ]);
      setScopingMode(mode);
      setScopes(list);
      setConnectors(conns);
      setScoping({ kind: "ready" });
    } catch (e) {
      setScoping(seamFrom(e));
      setScopes([]);
    }
  }, []);

  const loadNotifications = useCallback(async (teamId: string) => {
    if (!teamId) return;
    setNotifError(null);
    setNotifSaved(false);
    try {
      const s = await api.getNotificationSettings(teamId);
      setNotifyOnFailure(s.notifyOnFailure);
      setNotifyOnApproval(s.notifyOnApproval);
      setMuteConnectorOffline(s.muteConnectorOffline);
      setNotifyEmail(s.notifyEmail);
      setSlackWebhookUrl(s.slackWebhookUrl);
      setNotifBase(notifKey(s.notifyOnFailure, s.notifyOnApproval, s.muteConnectorOffline, s.notifyEmail, s.slackWebhookUrl));
      setOwnerEmails(s.ownerEmails ?? []);
      setEmailSetUp(s.emailSetUp ?? true);
    } catch (e) {
      setNotifError(e instanceof Error ? e.message : String(e));
    }
  }, []);

  useEffect(() => {
    void loadTeams();
  }, [loadTeams]);

  useEffect(() => {
    api
      .me()
      .then((res) => {
        setMeId(res.status === "authed" ? res.user.id : "");
        setMeEmail(res.status === "authed" ? res.user.email : "");
      })
      .catch(() => setMeId(""));
  }, []);

  // Server-scoped to the working team, so it reloads when that changes.
  useEffect(() => {
    let live = true;
    void (async () => {
      try {
        const u = await api.logUsage();
        if (live) {
          setUsage(u);
          setUsageError(null);
        }
      } catch (e) {
        if (live) {
          setUsage(null);
          setUsageError(e instanceof Error ? e.message : String(e));
        }
      }
    })();
    return () => {
      live = false;
    };
  }, [activeTeamId]);

  const activeTeam = teams.find((t) => t.id === activeTeamId);
  // Same three answers as loadScoping, over the sa-specs seam instead.
  const loadIdentity = useCallback(async (teamId: string) => {
    if (!teamId) return;
    setSpecError(null);
    setIdentity({ kind: "loading" });
    try {
      const [list, menu, approval] = await Promise.all([
        api.listSASpecs(),
        api.listRunIdentityTemplates(),
        api.getSAApproval(),
      ]);
      setSpecs(list);
      setMenus(menu);
      setAutoApprove(approval.autoApprove);
      setIdentity({ kind: "ready" });
    } catch (e) {
      setIdentity(seamFrom(e));
      setSpecs([]);
      setMenus([]);
    }
  }, []);

  useEffect(() => {
    void loadMembers(selectedId);
    void loadGroups(selectedId);
    setOpenGroupId("");
    setGroupMembers([]);
  }, [selectedId, loadMembers, loadGroups]);

  const selectedTeam = teams.find((t) => t.id === selectedId);
  const canManage = selectedTeam?.can?.manage === true;
  // Dispatch scoping, Namespaces and Run identity read the active team: those
  // seams take no team id, so the server scopes them to the session's pin however
  // this rail is clicked. Offering and loading them on the same condition keeps the
  // pane and the data on one team.
  const canManageActive = canManage && selectedId === activeTeamId;
  // addMember, createInvite and updateMemberRole all refuse owner from an admin.
  const canGrantOwner = selectedTeam?.role === "owner";
  // The list the server itself counts when it guards a team's last owner.
  const ownerCount = members.filter((m) => m.role === "owner").length;
  // With none of these the sync returns early, so an empty list is not configured.
  const mappedGroups = groups.filter((g) => g.source === "idp" && g.idpGroupId);
  // The organisation whose required connection stands in for the team's own, whose steps are then not offered.
  const ssoManagedBy = sso?.managedBy;
  // Those that count for the connection in force.
  const usedGroups = mappedGroups.filter((g) => !g.unused);
  // What the mapping step calls the provider. A managed team is not told which the organisation uses.
  const mapProvider = ssoManagedBy ? "identity provider" : ssoOIDC ? ssoName : "Google";
  const canMap = !!ssoManagedBy || !!sso?.domain;
  // personRole survives a team switch; owner must not follow the caller to a team they only administer.
  const grantRole: TeamRole =
    personRole === "owner" && !canGrantOwner ? "editor" : personRole;

  // Pending invites are owner/admin-only; load them once the selected team is
  // known to be manageable, and clear the one-shot link when switching teams.
  useEffect(() => {
    setSentInvite(null);
    setCopiedId("");
    setAdded(null);
    setRemoved("");
    setRoleChanged(null);
    setRenaming(false);
    setRenameError(null);
    if (selectedId && canManage) {
      void loadInvites(selectedId);
      void loadNotifications(selectedId);
    } else {
      setInvites([]);
    }
    setNotifSummary(null);
    if (selectedId && !canManage) {
      api
        .getNotificationSummary(selectedId)
        .then((s) => {
          if (selectedRef.current === selectedId) setNotifSummary(s);
        })
        .catch((e) => {
          if (selectedRef.current === selectedId) setNotifError(e instanceof Error ? e.message : String(e));
        });
    }
  }, [selectedId, canManage, loadInvites, loadNotifications]);

  useEffect(() => {
    setWaiting(null);
    setWaitingError("");
    if (selectedId && canManage) void loadWaiting(selectedId);
  }, [selectedId, canManage, loadWaiting]);

  // The Remove button that opened the dialog went with its row.
  useEffect(() => {
    if (removed) removedLine.current?.focus();
  }, [removed]);

  useEffect(() => {
    setAlertsMuted(null);
    setNotifError(null);
    if (!selectedId) return;
    api
      .getAlertMute(selectedId)
      .then((r) => {
        if (selectedRef.current === selectedId) setAlertsMuted(r.muted);
      })
      .catch((e) => {
        if (selectedRef.current === selectedId) setNotifError(e instanceof Error ? e.message : String(e));
      });
  }, [selectedId]);

  useEffect(() => {
    if (!canManageActive) return;
    void loadScoping(activeTeamId);
    void loadIdentity(activeTeamId);
    api
      .listConnectors()
      .then((cs) => setHasCluster(cs.some((c) => c.kind !== "local")))
      .catch(() => setHasCluster(null));
  }, [canManageActive, activeTeamId, loadScoping, loadIdentity]);

  useEffect(() => {
    if (connectors.length === 1) setScopeConnectorId(connectors[0].id);
  }, [connectors, scopeConnectorId]);

  async function saveAlertMute(muted: boolean) {
    if (muteSaving) return;
    const teamId = selectedId;
    const failed = (e: unknown) => setNotifError(e instanceof Error ? e.message : String(e));
    setAlertsMuted(muted);
    setMuteSaving(true);
    setNotifError(null);
    try {
      await api.setAlertMute(teamId, muted);
    } catch (e) {
      if (selectedRef.current === teamId) {
        setAlertsMuted(!muted);
        failed(e);
      }
      return;
    } finally {
      setMuteSaving(false);
    }
    if (!canManage) return;
    // Only the list of who is emailed: the form may hold edits that are not saved.
    try {
      const s = await api.getNotificationSettings(teamId);
      if (selectedRef.current === teamId) setOwnerEmails(s.ownerEmails ?? []);
    } catch (e) {
      if (selectedRef.current === teamId) failed(e);
    }
  }

  async function saveNotifications() {
    if (!selectedId) return;
    setNotifSaving(true);
    setNotifError(null);
    setNotifSaved(false);
    try {
      await api.updateNotificationSettings(selectedId, {
        notifyOnFailure,
        notifyOnApproval,
        muteConnectorOffline,
        notifyEmail: notifyEmail.trim(),
        slackWebhookUrl: slackWebhookUrl.trim(),
      });
      setNotifSaved(true);
      setNotifBase(notifKey(notifyOnFailure, notifyOnApproval, muteConnectorOffline, notifyEmail, slackWebhookUrl));
    } catch (e) {
      setNotifError(e instanceof Error ? e.message : String(e));
    } finally {
      setNotifSaving(false);
    }
  }

  async function createTeam() {
    const name = newName.trim();
    if (!name) return;
    setCreating(true);
    setError(null);
    try {
      const made = await api.createTeam(name);
      setNewName("");
      await loadTeams();
      // Stay on the old team and the only sign it worked is a new line in the rail.
      setSelectedId(made.id);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setCreating(false);
    }
  }

  function ssoWrite<T>(write: Promise<T>): Promise<T> {
    ssoWriting.current = Promise.allSettled([ssoWriting.current, write]);
    return write;
  }

  // Blank subject keeps the stored one, which is what lets the domain step save on its own.
  async function saveSso(domain: string, subject: string) {
    if (!selectedTeam) return;
    try {
      const got = await ssoWrite(api.saveTeamSSO(selectedTeam.id, domain, subject, ssoProviderId));
      setSso(got);
      setSsoProvider(savedProvider(got));
      setSsoDomain(got.domain);
      setSsoSubject(got.adminSubject);
      setSsoError(null);
    } catch (err) {
      setSsoError(err instanceof Error ? err.message : String(err));
    }
  }

  function removeSso() {
    if (!selectedTeam || !sso?.domain) return;
    const teamId = selectedTeam.id;
    setConfirming({
      title: `Remove ${ssoName} sign-in for ${sso.domain}?`,
      body: `Passwords and GitHub work again, and another team can claim the domain. Mapped groups stay, but ${ssoName} stops filling them.`,
      action: "Remove",
      run: async () => {
        try {
          await ssoWrite(api.removeTeamSSO(teamId));
          setSso({ domain: "", adminSubject: "", verified: false, enforced: false, machineSignInDays: 7, providers: sso.providers });
          setSsoProvider("");
          setSsoDomain("");
          setSsoSubject("");
          setSsoError(null);
        } catch (err) {
          setSsoError(err instanceof Error ? err.message : String(err));
        }
      },
    });
  }

  async function switchTeam(teamId: string) {
    setBusy(true);
    setError(null);
    try {
      await api.switchTeam(teamId);
      onSwitched();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setBusy(false);
    }
  }

  async function saveRole(m: TeamMember, role: TeamRole, from: TeamRole) {
    if (!selectedId) return;
    setMembersError(null);
    setRoleChanged(null);
    try {
      await api.updateMemberRole(selectedId, m.userId, role);
      await loadMembers(selectedId);
      setRoleChanged({ m, from, to: role });
    } catch (e) {
      setMembersError(e instanceof Error ? e.message : String(e));
    }
  }

  // Making an owner, or stepping yourself down, is one the person who did it may not be able to undo.
  function changeRole(m: TeamMember, role: TeamRole) {
    if (role === m.role || !selectedId) return;
    const self = m.userId === meId;
    if (role === "owner") {
      setConfirming({
        title: `Make ${m.email} an owner?`,
        body: "Owners can make other owners and remove anyone from the team, including you.",
        action: "Make owner",
        run: () => saveRole(m, role, m.role),
      });
      return;
    }
    if (self && ROLE_RANK[role] < ROLE_RANK[m.role]) {
      setConfirming({
        title: `Change your own role to ${roleName(role)}?`,
        body:
          ROLE_RANK[role] >= ROLE_RANK.admin
            ? "You will no longer be able to make owners, and only an owner can give that back."
            : "You will lose access to this team's people and settings straight away, and only an owner or admin can give it back.",
        action: `Become ${roleName(role)}`,
        run: () => saveRole(m, role, m.role),
      });
      return;
    }
    void saveRole(m, role, m.role);
  }

  // A removal and a hand-over both change who may run where.
  function permissionsChanged() {
    void loadWaiting(selectedId);
    if (canManageActive) void loadScoping(selectedId);
  }

  function memberRemoved(m: TeamMember) {
    setRemoving(null);
    setAdded(null);
    setRoleChanged(null);
    setRemoved(m.email);
    setMembers((ms) => ms.filter((x) => x.userId !== m.userId));
    void loadMembers(selectedId);
    void loadGroups(selectedId);
    setOpenGroupId("");
    permissionsChanged();
  }

  async function openGroup(g: Group) {
    if (openGroupId === g.id) {
      setOpenGroupId("");
      setGroupMembers([]);
      return;
    }
    setGroupError(null);
    setAddToGroupId("");
    try {
      setGroupMembers(await api.listGroupMembers(selectedId, g.id));
      setOpenGroupId(g.id);
    } catch (e) {
      setGroupError(e instanceof Error ? e.message : String(e));
    }
  }

  async function runGroupAction(action: () => Promise<unknown>) {
    setGroupBusy(true);
    setGroupError(null);
    try {
      await action();
      await loadGroups(selectedId);
      if (openGroupId) {
        setGroupMembers(await api.listGroupMembers(selectedId, openGroupId));
      }
    } catch (e) {
      setGroupError(e instanceof Error ? e.message : String(e));
    } finally {
      setGroupBusy(false);
    }
  }

  async function renameGroup(g: Group) {
    const name = groupRename.trim();
    if (!name || name === g.name) {
      setRenamingGroupId("");
      return;
    }
    await runGroupAction(async () => {
      await api.renameGroup(selectedId, g.id, name);
      setRenamingGroupId("");
    });
  }

  async function createGroup() {
    const name = newGroupName.trim();
    if (!name || !selectedId) return;
    await runGroupAction(async () => {
      await api.createGroup(selectedId, name);
      setNewGroupName("");
    });
  }

  function deleteGroup(g: Group) {
    setConfirming({
      title: `Delete ${g.name}?`,
      details: <GroupAccess teamId={selectedId} groupId={g.id} />,
      body:
        g.source === "idp"
          ? `Grants made through this group stop applying, and ${g.idpGroupId} no longer adds people to it. Its members leave the team unless another mapping keeps them in.`
          : "Grants made through this group stop applying.",
      action: "Delete",
      run: () =>
        runGroupAction(async () => {
          await api.deleteGroup(selectedId, g.id);
          if (openGroupId === g.id) {
            setOpenGroupId("");
            setGroupMembers([]);
          }
        }),
    });
  }

  async function runScopeAction(action: () => Promise<unknown>) {
    setScopeBusy(true);
    setScopeError(null);
    try {
      await action();
      const list = await api.listDispatchScopes();
      // A permission may name a group made since the groups were read.
      await loadGroups(activeTeamId);
      setScopes(list);
    } catch (e) {
      setScopeError(e instanceof Error ? e.message : String(e));
    } finally {
      setScopeBusy(false);
    }
  }

  async function grantScope() {
    if (!scopeConnectorId || !scopeSubject) return;
    // A blank namespace means the whole connector, which the connector object cannot narrow to one instance.
    if (!scopeNamespace.trim() && scopeInstanceId.trim()) return;
    const [kind, id] = scopeSubject.split(":", 2);
    await runScopeAction(async () => {
      await api.grantDispatchScope({
        connectorId: scopeConnectorId,
        argoInstanceId: scopeInstanceId.trim(),
        namespace: scopeNamespace.trim(),
        ...(kind === "group"
          ? { groupId: id }
          : kind === "role"
            ? { role: id as DispatchRole }
            : { userId: id }),
      });
      // Both, since the namespace picker holds them as one choice.
      setScopeInstanceId("");
      setScopeNamespace("");
      setScopeSubject("");
    });
  }

  // The same refusal the server makes, so the option is never offered where it 409s.
  function clusterScopedArgo(connectorId: string, instanceId: string): boolean {
    const c = connectors.find((x) => x.id === connectorId);
    return (c?.servedInstances ?? []).some(
      (si) =>
        (!instanceId || si.argoInstanceId === instanceId) &&
        si.argoInstallScope === "cluster",
    );
  }

  function isViewer(userId: string | undefined): boolean {
    return members.find((m) => m.userId === userId)?.role === "viewer";
  }

  async function createNamespace(mode: EphemeralNamespaceMode) {
    if (!nsConnectorId || !nsName.trim()) return;
    await runScopeAction(async () => {
      await api.createEphemeralScope({
        connectorId: nsConnectorId,
        argoInstanceId: nsInstanceId.trim(),
        namespace: nsName.trim(),
        mode,
        // Per-run returns before it grants, so the group only means something here.
        ...(mode === "group" && nsGroupId ? { groupId: nsGroupId } : {}),
      });
      setNsName("");
      setNsGroupId("");
    });
  }

  // What a cluster says it serves, so a namespace is picked rather than typed.
  function servedBy(connectorId: string) {
    return connectors.find((c) => c.id === connectorId)?.servedInstances ?? [];
  }

  function removeScope(sc: DispatchScope) {
    setConfirming({
      title: `Remove ${connectorLabel(sc.connectorId)} / ${sc.namespace || "the whole cluster"} from the list?`,
      body:
        wholeClusterGrants(sc).length === 0
          ? "Nobody holds a grant on it, so nothing that runs today changes."
          : scopingMode === "enforce"
            ? "People allowed on the whole cluster can still run there. Triggers there stop."
            : "This namespace has no permission of its own, so nothing that runs today changes.",
      action: "Remove",
      run: () => runScopeAction(() => api.deleteDispatchScope(sc.id)),
    });
  }

  function deleteNamespace(sc: DispatchScope) {
    setConfirming({
      title: `Delete ${sc.namespace}?`,
      body: "Everything inside it is deleted too. Dispatch grants for it stay as they are.",
      action: "Delete",
      run: () => runScopeAction(() => api.deleteEphemeralScope(sc.id)),
    });
  }

  async function applyScopingMode(mode: DispatchScopingMode) {
    await runScopeAction(async () => {
      const res = await api.setDispatchScoping(mode);
      setScopingMode(res.mode);
    });
  }

  function setScopingMode_(mode: DispatchScopingMode) {
    if (mode !== "enforce") {
      void applyScopingMode(mode);
      return;
    }
    setConfirming({
      title: "Turn on dispatch scoping?",
      body: "Runs and triggers aimed at a namespace nobody has been granted will be refused.",
      action: "Turn on",
      run: () => applyScopingMode("enforce"),
    });
  }

  async function runSpecAction(action: () => Promise<unknown>) {
    setSpecBusy(true);
    setSpecError(null);
    try {
      await action();
      setSpecs(await api.listSASpecs());
    } catch (e) {
      setSpecError(e instanceof Error ? e.message : String(e));
    } finally {
      setSpecBusy(false);
    }
  }

  async function createSpec() {
    if (!specName.trim() || !specTemplateId || !specScopeId || !specSubject) return;
    const [kind, id] = specSubject.split(":", 2);
    const body = {
      name: specName.trim(),
      templateId: specTemplateId,
      params: specParams,
      scopeIds: [specScopeId],
      ...(kind === "group"
        ? { groupId: id }
        : kind === "team"
          ? { team: true }
          : { userId: id }),
    };
    await runSpecAction(async () => {
      if (editingSpecId) {
        await api.updateSASpec(editingSpecId, body);
        clearSpecForm();
        return;
      }
      await api.createSASpec(body);
      setSpecName("");
      setSpecParams({});
      setSpecSubject("");
    });
  }

  function clearSpecForm() {
    setEditingSpecId("");
    setSpecName("");
    setSpecTemplateId("");
    setSpecParams({});
    setSpecScopeId("");
    setSpecSubject("");
  }

  // Loads a draft into the Build form, which then saves over it instead of making another.
  function editSpec(sp: SASpec) {
    setEditingSpecId(sp.id);
    setSpecName(sp.name);
    setSpecTemplateId(sp.templateId);
    setSpecParams({ ...(sp.params ?? {}) });
    setSpecScopeId(sp.scopeIds[0] ?? "");
    setSpecSubject(sp.subjectType ? `${sp.subjectType}:${sp.subjectType === "team" ? "" : (sp.subjectId ?? "")}` : "");
  }

  // A new version is a copy of a frozen spec, so it opens for editing straight away.
  async function forkSpec(sp: SASpec) {
    const made: { spec?: SASpec } = {};
    await runSpecAction(async () => {
      made.spec = await api.decideSASpec(sp.id, "fork");
    });
    if (made.spec) editSpec(made.spec);
  }

  async function applyAutoApprove(on: boolean) {
    await runSpecAction(async () => {
      const res = await api.setSAApproval(on);
      setAutoApprove(res.autoApprove);
    });
  }

  function setAutoApprove_(on: boolean) {
    if (!on) {
      void applyAutoApprove(false);
      return;
    }
    setConfirming({
      title: "Let people approve their own run identity?",
      body: "It's still logged, but nobody else reviews it.",
      action: "Turn on",
      run: () => applyAutoApprove(true),
    });
  }

  // Reject and revoke both want a reason on the record before they fire.
  function decideWithReason(sp: SASpec, decision: "reject" | "revoke") {
    setConfirming({
      title: `${decision === "reject" ? "Reject" : "Revoke"} ${sp.name}?`,
      action: decision === "reject" ? "Reject" : "Revoke",
      reason: "Why?",
      run: (reason) => runSpecAction(() => api.decideSASpec(sp.id, decision, reason)),
    });
  }

  // Every template this team's connectors offer, flattened; the id is unique per cluster.
  const allTemplates = menus.flatMap((m) => m.templates);
  const chosenTemplate = allTemplates.find((t) => t.id === specTemplateId);

  function scopeLabel(id: string): string {
    const sc = scopes.find((x) => x.id === id);
    if (!sc) return id;
    return `${connectorLabel(sc.connectorId)} / ${sc.namespace || "the whole cluster"}`;
  }

  // The card's heading, and what tells its revoke buttons from another card's.
  // The Argo instance is named only where the cluster serves, or another permission there names, a different one.
  function scopePlace(sc: DispatchScope): string {
    const named = scopes.filter((x) => x.connectorId === sc.connectorId && x.namespace);
    const others = [...servedBy(sc.connectorId), ...named].some((x) => x.argoInstanceId !== sc.argoInstanceId);
    return `${connectorLabel(sc.connectorId)} / ${sc.namespace || "the whole cluster"}${others ? argoInstance(sc.argoInstanceId) : ""}`;
  }

  // The team's grants on the whole of this scope's cluster, which reach every namespace in it.
  function wholeClusterGrants(sc: DispatchScope): Grant[] {
    return scopes
      .filter((x) => x.id !== sc.id && x.connectorId === sc.connectorId && !x.namespace && !x.argoInstanceId)
      .flatMap((x) => x.grants);
  }

  // The wider grant that already lets everybody this one names run here, in words. Who a
  // group holds is not worked out, so a person covered only by a group gets no answer.
  function coveredBy(sc: DispatchScope, g: Grant): string {
    const role = g.role ?? members.find((m) => m.userId === g.userId)?.role;
    const byRole = (w: Grant) => !!w.role && !!role && ROLE_RANK[role] >= ROLE_RANK[w.role];
    const wide = wholeClusterGrants(sc).find(
      (w) => byRole(w) || (!!g.userId && w.userId === g.userId) || (!!g.groupId && w.groupId === g.groupId),
    );
    if (wide) return `${granteeLabel(wide)} on the whole cluster`;
    const here = sc.grants.find((w) => byRole(w) && w.role !== g.role);
    return here ? granteeLabel(here) : "";
  }

  function revokeGrant(sc: DispatchScope, g: Grant) {
    const wider = coveredBy(sc, g);
    setConfirming({
      title: `Revoke ${granteeLabel(g)} from ${scopePlace(sc)}?`,
      body:
        scopingMode !== "enforce"
          ? "Nothing changes yet: this team does not refuse runs without a permission. It will once you tick \"Refuse dispatches nobody has been granted\"."
          : wider
            ? `They can still start runs there, because ${wider} covers them.`
            : "They can no longer start runs there, unless another permission or a group covers them. Triggers there keep running only while somebody is still allowed. Runs already started carry on.",
      action: "Revoke",
      run: () =>
        runScopeAction(async () => {
          await api.revokeDispatchScope(sc.id, g);
          // The last grant takes its row with it. The server keeps a row something else still uses,
          // and triggers covered by a grant on the whole cluster are checked against this row.
          if (sc.grants.length === 1 && !sc.ephemeral && wholeClusterGrants(sc).length === 0) {
            await api.deleteDispatchScope(sc.id).catch(() => {});
          }
        }),
    });
  }

  function memberLabel(userId: string): string {
    return members.find((m) => m.userId === userId)?.email ?? userId;
  }

  // A group's name, "Deleted group" once the active team's list shows it gone, nothing while that list is unread.
  function groupName(id: string | undefined): string | undefined {
    return groups.find((g) => g.id === id)?.name ?? (groupsFor === activeTeamId ? "Deleted group" : undefined);
  }

  function specSubjectLabel(sp: SASpec): string {
    if (sp.subjectType === "team") return "everyone on the team";
    if (sp.subjectType === "group") {
      return groupName(sp.subjectId) ?? (sp.subjectId ?? "");
    }
    return members.find((m) => m.userId === sp.subjectId)?.email ?? (sp.subjectId ?? "");
  }

  // A group says it is one, so a group named like a role cannot pass for the role.
  function granteeLabel(g: Grant): string {
    if (g.role) return DISPATCH_ROLE_LABEL[g.role];
    if (g.groupId) {
      // "Deleted group" already says what it is.
      const gone = groupsFor === activeTeamId && !groups.some((x) => x.id === g.groupId);
      return gone ? "Deleted group" : `${groupName(g.groupId) ?? g.groupId} (group)`;
    }
    const email = members.find((m) => m.userId === g.userId)?.email;
    if (email) return email;
    // With no roster to check against, nobody can be said to have left.
    if (members.length === 0) return g.userId ?? "";
    const left = waiting?.find((w) => w.userId === g.userId)?.email;
    return left ? `${left} (left the team)` : "Someone who left the team";
  }

  // The grant of someone who left stays while a trigger runs with it, so revoking it
  // here would stop that. Until the waiting list is read, that is not known.
  function heldForTrigger(sc: DispatchScope, g: Grant): boolean {
    if (!g.userId || members.length === 0 || members.some((m) => m.userId === g.userId)) return false;
    return !waiting || waiting.some((w) => w.scopeId === sc.id && w.userId === g.userId && w.triggers.length > 0);
  }

  const joinHint = meEmail && (
    <p className="modal-hint team-join">
      To join a team that already exists, ask one of its owners or admins to invite {meEmail}.
    </p>
  );

  const waitingNotice = canManage && (
    <WaitingPermissions
      key={selectedId}
      teamId={selectedId}
      waiting={waiting ?? []}
      loadError={waitingError}
      takers={takersFrom(members, groups)}
      onChanged={permissionsChanged}
    />
  );

  function connectorLabel(id: string): string {
    return connectors.find((c) => c.id === id)?.name ?? id;
  }

  // Someone with an account is added now. Anyone else gets an invite.
  async function invite() {
    const email = personEmail.trim();
    if (!email || !selectedId) return;
    setInviting(true);
    setInviteError(null);
    setMembersError(null);
    setAdded(null);
    setRemoved("");
    setSentInvite(null);
    setCopiedId("");
    try {
      try {
        await api.addMember(selectedId, email, grantRole);
        setPersonEmail("");
        setAdded({ email, role: grantRole });
        await loadMembers(selectedId);
        return;
      } catch (e) {
        if (!(e instanceof ApiError && e.status === 404)) throw e;
      }
      const res = await api.createInvite(selectedId, email, grantRole);
      setPersonEmail("");
      setSentInvite(res);
      setInviteLinks((links) => ({ ...links, [res.id]: res.link }));
      await loadInvites(selectedId);
    } catch (e) {
      setInviteError(e instanceof Error ? e.message : String(e));
    } finally {
      setInviting(false);
    }
  }

  async function copyLink(inviteId: string) {
    try {
      await navigator.clipboard.writeText(inviteLinks[inviteId] ?? "");
      setCopiedId(inviteId);
    } catch {
      // Clipboard blocked (insecure context / permissions); the unsent case keeps
      // the link on screen for a manual copy.
    }
  }

  async function renameTeam() {
    const name = teamName.trim();
    if (!name || !selectedId) return;
    setRenameError(null);
    try {
      await api.renameTeam(selectedId, name);
      setRenaming(false);
      await loadTeams();
    } catch (e) {
      setRenameError(e instanceof Error ? e.message : String(e));
    }
  }

  async function resendInvite(inv: TeamInvite) {
    if (!selectedId) return;
    setInviteError(null);
    setCopiedId("");
    try {
      const res = await api.resendInvite(selectedId, inv.id);
      setSentInvite(res);
      setInviteLinks((links) => ({ ...links, [res.id]: res.link }));
      await loadInvites(selectedId);
    } catch (e) {
      setInviteError(e instanceof Error ? e.message : String(e));
    }
  }

  function revokeInvite(inv: TeamInvite) {
    if (!selectedId) return;
    setConfirming({
      title: `Revoke the invite for ${inv.email}?`,
      body: "Their link stops working. You can invite them again.",
      action: "Revoke",
      run: async () => {
        setInviteError(null);
        try {
          await api.revokeInvite(selectedId, inv.id);
          if (sentInvite?.id === inv.id) setSentInvite(null);
          await loadInvites(selectedId);
        } catch (e) {
          setInviteError(e instanceof Error ? e.message : String(e));
        }
      },
    });
  }

  const roleOptions = (rs: TeamRole[]) =>
    rs.map((r) => (
      <option key={r} value={r} title={ROLE_NOTE[r]}>
        {roleName(r)}
      </option>
    ));

  // Demoting the last owner is a 409, so their row has nowhere else to go.
  const isLastOwner = (m: TeamMember) => m.role === "owner" && ownerCount === 1;

  // A row keeps the role it already holds, or an admin would read an owner's select blank.
  const rolesFor = (m: TeamMember): TeamRole[] =>
    isLastOwner(m)
      ? ["owner"]
      : ROLES.filter((r) => r !== "owner" || canGrantOwner || r === m.role);

  const ownedNamespaces = scopes.filter((sc) => sc.ephemeral);
  const perRunAvailable = clusterScopedArgo(nsConnectorId, nsInstanceId.trim());
  // Switching connector must not leave a mode selected that the new one refuses.
  const nsModeShown = perRunAvailable ? nsMode : "group";

  // The rail's second group: only the sections this team and server actually have.
  const loadSSO = useCallback(async () => {
    if (!selectedTeam) return;
    const teamId = selectedTeam.id;
    const errorBefore = ssoErrorRef.current;
    // An answer that a write overtook may hold the connection from before it, so it is read again.
    const read = async (): Promise<SSOConnection> => {
      const writing = ssoWriting.current;
      await writing;
      try {
        const got = await api.getTeamSSO(teamId);
        if (writing === ssoWriting.current) return got;
      } catch (e) {
        if (writing === ssoWriting.current) throw e;
      }
      return read();
    };
    try {
      const got = await read();
      if (selectedRef.current !== teamId) return;
      // A load that lands after the user typed (a slow answer, or the window regaining focus) keeps what they typed.
      const was = ssoRef.current;
      setSso(got);
      setSsoProvider((picked) => (picked === savedProvider(was) ? savedProvider(got) : picked));
      setSsoDomain((typed) => (typed === (was?.domain ?? "") ? got.domain : typed));
      setSsoSubject((typed) => (typed === (was?.adminSubject ?? "") ? got.adminSubject : typed));
      // A write that failed meanwhile keeps its message.
      setSsoError((shown) => (shown === errorBefore ? null : shown));
    } catch (e) {
      if (selectedRef.current !== teamId) return;
      setSsoError(e instanceof Error ? e.message : String(e));
    }
    // Which mappings count depends on the connection in force, which the organisation can change.
    await loadGroups(teamId);
  }, [selectedTeam, loadGroups]);

  const ssoTest = useSsoTest(selectedTeam?.id ?? "", loadSSO);

  useEffect(() => {
    if (section === "signin") void loadSSO();
  }, [section, loadSSO]);

  // The popup closes itself, so the pane refetches when it gets focus back.
  useEffect(() => {
    if (section !== "signin") return;
    const onFocus = () => void loadSSO();
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [section, loadSSO]);

  const navSections: { id: Section; label: string; count?: number }[] = [
    { id: "team", label: "Team" },
    { id: "people", label: "People", count: members.length },
    { id: "groups", label: "Groups", count: groups.length },
  ];
  // Offered whether or not the deployment has a Google client, because a pane that
  // vanishes tells an owner looking for SSO nothing at all. The pane itself says
  // which of the two it is.
  if (canManage) navSections.push({ id: "signin", label: "Sign-in" });
  // Everybody's, because the mute in it is the member's own.
  if (selectedTeam) navSections.push({ id: "notifications", label: "Notifications" });
  // Listed whatever the seam answered: a section that vanishes cannot say why.
  // Selecting another team is the one case where it goes, since there is no answer
  // for that team to show. All three are about a cluster, so a team without one sees
  // none of them, unless something opened Team settings on one, which still lands
  // where it was sent.
  const clusterSection = (id: Section) => hasCluster !== false || openAt === id;
  if (canManageActive) {
    if (clusterSection("scoping"))
      navSections.push({
        id: "scoping",
        label: "Dispatch scoping",
        count: scoping.kind === "ready" ? scopes.length : undefined,
      });
    if (clusterSection("namespaces"))
      navSections.push({
        id: "namespaces",
        label: "Namespaces",
        count: scoping.kind === "ready" ? ownedNamespaces.length : undefined,
      });
    if (clusterSection("identity"))
      navSections.push({
        id: "identity",
        label: "Run identity",
        count: identity.kind === "ready" ? specs.length : undefined,
      });
  }
  // The organisation routes act for the active team, so the pane is offered on that team alone.
  if (activeTeam && selectedId === activeTeamId) navSections.push({ id: "organisation", label: "Organisation" });
  // Metered or unanswered: only an answer of no leaves it out.
  if (activeTeam && (usage || usageError)) navSections.push({ id: "storage", label: "Log storage" });
  // A section can disappear under you when the selected team changes.
  const shown = navSections.some((s) => s.id === section) ? section : "people";
  const allowHint = !scopeConnectorId
    ? "Choose a cluster first."
    : !scopeSubject
      ? "Choose who first."
      : !scopeNamespace.trim() && scopeInstanceId.trim()
        ? "Type a namespace, or clear the Argo instance."
        : "";
  const viewerChosen = scopeSubject.startsWith("user:") && isViewer(scopeSubject.slice("user:".length));
  const notifReachable =
    !!slackWebhookUrl.trim() || (emailSetUp && (!!notifyEmail.trim() || ownerEmails.length > 0));
  const notifAnyOn = notifyOnFailure || notifyOnApproval || !muteConnectorOffline;
  const notifDirty =
    notifBase !== null && notifKey(notifyOnFailure, notifyOnApproval, muteConnectorOffline, notifyEmail, slackWebhookUrl) !== notifBase;
  // Anything typed into a form here and not yet submitted is lost when the pane changes.
  const typedUnsaved = [personEmail, newName, newGroupName, mapIdpGroup, mapGroupName, scopeSubject, nsName, specName, specSubject].some(
    (v) => v.trim() !== "",
  ) || (!ssoManagedBy && (ssoDomain.trim() !== (sso?.domain ?? "") || ssoSubject.trim() !== (sso?.adminSubject ?? "") || ssoProviderId !== ssoUnedited));
  const renameUnsaved = renaming && !!selectedTeam && teamName.trim() !== selectedTeam.name;
  useLeaveGuard(
    notifDirty
      ? "The notification settings you changed are not saved."
      : typedUnsaved || renameUnsaved
        ? "A form on this pane has changes that are not saved."
        : null,
  );
  // Leaving a pane (the guard has asked, or there was nothing to ask) drops what was typed there, so the guard does not follow you.
  useEffect(() => {
    for (const clear of [setPersonEmail, setNewName, setNewGroupName, setMapIdpGroup, setMapGroupName, setScopeSubject, setNsName, setSpecName, setSpecSubject]) clear("");
    setSsoProvider(savedProvider(sso));
    setSsoDomain(sso?.domain ?? "");
    setSsoSubject(sso?.adminSubject ?? "");
    // Only a change of pane clears.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [shown]);
  const sectionsKey = JSON.stringify(navSections);
  useEffect(() => {
    onSections?.(navSections, teamsRead);
    // navSections is rebuilt each render; its contents are the key.
  }, [sectionsKey, teamsRead]);

  return (
    <div className="settings-pane">
      <div
        className="team-panel"
        ref={dialog.panel}
        tabIndex={-1}
        role="region"
        aria-label="Team settings"
      >

        {error && <p className="modal-error">{error}</p>}

        {teams.length === 0 && !error ? (
          <div className="team-empty">
            <p className="team-empty-title">You don't belong to any teams yet</p>
            <p className="team-empty-hint">
              Create one to share workflows with the people you work with.
            </p>
            <form
              className="team-new"
              onSubmit={(e) => {
                e.preventDefault();
                void createTeam();
              }}
            >
              <input
                value={newName}
                placeholder="New team name"
                onChange={(e) => setNewName(e.target.value)}
              />
              <button
                className="primary"
                type="submit"
                disabled={creating || !newName.trim()}
              >
                {creating ? "Creating…" : "Create"}
              </button>
            </form>
            {joinHint}
          </div>
        ) : (
          <div className="team-body">
            {shown === "team" && (<aside className="team-rail">
              <nav className="team-rail-group">
                <div className="team-rail-title">Teams</div>
                {teams.map((t) => (
                  <button
                    key={t.id}
                    className={
                      t.id === selectedId ? "team-nav-item active" : "team-nav-item"
                    }
                    aria-current={t.id === selectedId ? "true" : undefined}
                    onClick={() => setSelectedId(t.id)}
                  >
                    <span className="team-nav-who">
                      <span className="team-nav-label">{t.name}</span>
                      <small className="team-nav-sub">{whoseTeam(t)}</small>
                    </span>
                    {t.id === activeTeamId && (
                      <span className="team-nav-dot" title="Active team" />
                    )}
                  </button>
                ))}
                <form
                  className="team-new"
                  onSubmit={(e) => {
                    e.preventDefault();
                    void createTeam();
                  }}
                >
                  <input
                    value={newName}
                    placeholder="New team name"
                    onChange={(e) => setNewName(e.target.value)}
                  />
                  <button type="submit" disabled={creating || !newName.trim()}>
                    {creating ? "Creating…" : "Create a team"}
                  </button>
                </form>
                {joinHint}
              </nav>

            </aside>)}

            <main className="team-main">
              {selectedTeam && (
                <div className="team-identity">
                  {renaming ? (
                    <form
                      className="team-form team-rename"
                      onSubmit={(e) => {
                        e.preventDefault();
                        void renameTeam();
                      }}
                    >
                      <input
                        className="team-form-grow"
                        aria-label="Team name"
                        value={teamName}
                        maxLength={100}
                        autoFocus
                        onChange={(e) => setTeamName(e.target.value)}
                      />
                      <button className="primary" type="submit" disabled={!teamName.trim()}>
                        Save
                      </button>
                      <button type="button" onClick={() => setRenaming(false)}>
                        Cancel
                      </button>
                    </form>
                  ) : (
                    <div className="team-identity-text">
                      <h3 className="team-identity-name">{selectedTeam.name}</h3>
                      <span className="team-identity-meta">
                        <span className="phase-badge">{selectedTeam.role}</span>
                        {selectedTeam.id === activeTeamId && (
                          <span className="team-active">Active</span>
                        )}
                      </span>
                    </div>
                  )}
                  {!renaming && (
                    <span className="team-identity-actions">
                      {canManage && (
                        <button
                          onClick={() => {
                            setTeamName(selectedTeam.name);
                            setRenameError(null);
                            setRenaming(true);
                          }}
                        >
                          Rename
                        </button>
                      )}
                      {selectedTeam.id !== activeTeamId && (
                        <button
                          onClick={() => void switchTeam(selectedTeam.id)}
                          disabled={busy}
                        >
                          Switch to this team
                        </button>
                      )}
                    </span>
                  )}
                </div>
              )}
              {renameError && <p className="modal-error">{renameError}</p>}

              {shown === "organisation" && activeTeam && (
                <OrganisationPane team={activeTeam} instanceAdmin={instanceAdmin} onChanged={() => void loadTeams()} />
              )}

              {shown === "storage" && activeTeam && (
                <div className="team-pane">
                  <div className="team-pane-head">
                    <h4 className="team-pane-title">Log storage</h4>
                  </div>
                  {usage && (
                    <LogStorageCard usage={usage} />
                  )}
                  {usageError && <LoadFailure message={usageError} />}
                </div>
              )}

              {selectedTeam && shown === "people" && (
                <div className="team-pane">
                  <div className="team-pane-head">
                    <h4 className="team-pane-title">People</h4>
                    <span className="team-pane-count">
                      {members.length} {members.length === 1 ? "member" : "members"}
                      {invites.length > 0 && ` · ${invites.length} invited`}
                    </span>
                  </div>
                  {waitingNotice}
                  <p className="modal-lead">
                    Who is on this team, and what each person can do. To give one person
                    access to a single workflow, cluster or template, use its Share
                    action (<a href={routePath({ page: "workflows" })}>Workflows</a>,{" "}
                    <a href={routePath({ page: "settings", pane: "clusters" })}>Clusters</a>).
                  </p>
                  <dl className="team-role-notes">
                    {ROLES.map((r) => (
                      <div key={r}>
                        <dt>{roleName(r)}</dt>
                        <dd>{ROLE_NOTE[r]}</dd>
                      </div>
                    ))}
                  </dl>

                  {canManage && (
                    <form
                      className="team-form"
                      onSubmit={(e) => {
                        e.preventDefault();
                        void invite();
                      }}
                    >
                      <input
                        className="team-form-grow"
                        type="email"
                        value={personEmail}
                        placeholder="Email address"
                        aria-label="Email address"
                        onChange={(e) => setPersonEmail(e.target.value)}
                      />
                      <select
                        className="team-role-select"
                        aria-label="Role"
                        value={grantRole}
                        onChange={(e) => setPersonRole(e.target.value as TeamRole)}
                      >
                        {roleOptions(
                          canGrantOwner ? ROLES : ROLES.filter((r) => r !== "owner"),
                        )}
                      </select>
                      <button
                        className="primary"
                        type="submit"
                        disabled={inviting || !personEmail.trim()}
                      >
                        {inviting ? "Inviting…" : "Invite"}
                      </button>
                    </form>
                  )}

                  {membersError && <p className="modal-error">{membersError}</p>}
                  {inviteError && <p className="modal-error">{inviteError}</p>}
                  {added && (
                    <p className="modal-success" role="status">
                      <strong>{added.email}</strong> is on the team now, as {roleName(added.role)}.
                    </p>
                  )}
                  {removed && (
                    <p className="modal-success" role="status" tabIndex={-1} ref={removedLine}>
                      <strong>{removed}</strong> was removed.
                    </p>
                  )}
                  {roleChanged && (
                    <p className="modal-success" role="status">
                      {roleChanged.m.email} is now {roleName(roleChanged.to)} (was{" "}
                      {roleName(roleChanged.from)}).{" "}
                      <button
                        type="button"
                        className="link-button"
                        onClick={() => void saveRole(roleChanged.m, roleChanged.from, roleChanged.to).then(() => setRoleChanged(null))}
                      >
                        Undo
                      </button>
                    </p>
                  )}

                  {sentInvite?.mail === "sent" && (
                    <p className="modal-success invite-sent" role="status">
                      Invitation emailed to <strong>{sentInvite.email}</strong>.
                      They join the team when they accept it.
                    </p>
                  )}

                  {sentInvite && sentInvite.mail !== "sent" && (
                    <div className="invite-link" role="status">
                      <p className={sentInvite.mail === "failed" ? "modal-error" : "modal-hint"}>
                        {sentInvite.mail === "failed"
                          ? `Couldn't email ${sentInvite.email}. Copy this link and send it to them yourself.`
                          : `Email isn't set up on this server, so nothing went to ${sentInvite.email}. Copy this link and send it to them yourself.`}
                      </p>
                      <div className="invite-link-row">
                        <input
                          className="invite-link-input"
                          type="text"
                          readOnly
                          aria-label="Invite link"
                          value={sentInvite.link}
                          onFocus={(e) => e.currentTarget.select()}
                        />
                        <button onClick={() => void copyLink(sentInvite.id)}>
                          {copiedId === sentInvite.id ? "Copied" : "Copy link"}
                        </button>
                      </div>
                    </div>
                  )}

                  <div className="team-scroll">
                    {members.length === 0 && !membersError ? (
                      <p className="modal-hint">Nobody on this team yet.</p>
                    ) : (
                      <ul className="team-roster">
                        {members.map((m) => (
                          <li key={m.userId} className="team-person">
                            <span className="team-avatar" aria-hidden="true">
                              {monogram(m.email)}
                            </span>
                            <span className="team-person-text">
                              <span className="team-person-email">{m.email}</span>
                            </span>
                            {canManage ? (
                              <select
                                className="team-role-select"
                                aria-label={`Role for ${m.email}`}
                                title={
                                  isLastOwner(m)
                                    ? "A team needs at least one owner, so you can't change this role."
                                    : undefined
                                }
                                value={m.role}
                                onChange={(e) =>
                                  void changeRole(m, e.target.value as TeamRole)
                                }
                              >
                                {roleOptions(rolesFor(m))}
                              </select>
                            ) : (
                              <span className="phase-badge" title={ROLE_NOTE[m.role]}>
                                {roleName(m.role)}
                              </span>
                            )}
                            {/* The server refuses to remove the last owner, so the button only led to an error. */}
                            {canManage && !isLastOwner(m) && (
                              <button
                                className="team-danger"
                                onClick={() => {
                                  setRemoved("");
                                  setRemoving(m);
                                }}
                              >
                                Remove
                              </button>
                            )}
                          </li>
                        ))}
                      </ul>
                    )}

                    {invites.length > 0 && (
                      <>
                        <div className="team-roster-divider">Invited</div>
                        <ul className="team-roster">
                          {invites.map((inv) => (
                            <li key={inv.id} className="team-person pending">
                              <span className="team-avatar" aria-hidden="true">
                                {monogram(inv.email)}
                              </span>
                              <span className="team-person-text">
                                <span className="team-person-email">{inv.email}</span>
                                <span className="team-person-meta">
                                  {expiryLabel(inv.expiresAt)}
                                </span>
                              </span>
                              <span className="phase-badge" title={ROLE_NOTE[inv.role]}>
                                {roleName(inv.role)}
                              </span>
                              {inviteLinks[inv.id] && (
                                <button onClick={() => void copyLink(inv.id)}>
                                  {copiedId === inv.id ? "Copied" : "Copy link"}
                                </button>
                              )}
                              {canManage && (
                                <button
                                  title={emailSetUp ? "Email a new link. The one sent before stops working." : "Make a new link. The one sent before stops working."}
                                  onClick={() => void resendInvite(inv)}
                                >
                                  {emailSetUp ? "Resend" : "New link"}
                                </button>
                              )}
                              <button
                                className="team-danger"
                                onClick={() => revokeInvite(inv)}
                              >
                                Revoke
                              </button>
                            </li>
                          ))}
                        </ul>
                      </>
                    )}
                  </div>

                  {!canManage && (
                    <p className="modal-hint">
                      Only an owner or admin can change who is on this team.
                    </p>
                  )}
                </div>
              )}

              {selectedTeam && shown === "groups" && (
                <div className="team-pane">
                  <div className="team-pane-head">
                    <h4 className="team-pane-title">Groups</h4>
                    <span className="team-pane-count">
                      {groups.length} {groups.length === 1 ? "group" : "groups"}
                    </span>
                  </div>
                  <p className="modal-lead">
                    Groups let you give several people the same access at once. You
                    don&apos;t need an identity provider.
                  </p>

                  {groupError && <p className="modal-error">{groupError}</p>}

                  {canManage && (
                    <form
                      className="team-form"
                      onSubmit={(e) => {
                        e.preventDefault();
                        void createGroup();
                      }}
                    >
                      <input
                        className="team-form-grow"
                        value={newGroupName}
                        placeholder="New group name"
                        onChange={(e) => setNewGroupName(e.target.value)}
                      />
                      <button
                        className="primary"
                        type="submit"
                        disabled={groupBusy || !newGroupName.trim()}
                      >
                        {groupBusy ? "Saving…" : "Create group"}
                      </button>
                    </form>
                  )}

                  <div className="team-scroll">
                    {groups.length === 0 && !groupError ? (
                      <p className="modal-hint">No groups yet.</p>
                    ) : (
                      <ul className="team-roster">
                        {groups.map((g) => (
                          <li
                            key={g.id}
                            className={
                              openGroupId === g.id ? "team-group open" : "team-group"
                            }
                          >
                            <div className="team-group-head">
                              {renamingGroupId === g.id ? (
                                <form
                                  className="team-form team-form-grow"
                                  onSubmit={(e) => {
                                    e.preventDefault();
                                    void renameGroup(g);
                                  }}
                                >
                                  <input
                                    className="team-form-grow"
                                    aria-label={`New name for ${g.name}`}
                                    value={groupRename}
                                    autoFocus
                                    onChange={(e) => setGroupRename(e.target.value)}
                                  />
                                  <button
                                    className="primary"
                                    type="submit"
                                    disabled={groupBusy || !groupRename.trim()}
                                  >
                                    Save
                                  </button>
                                  <button type="button" onClick={() => setRenamingGroupId("")}>
                                    Cancel
                                  </button>
                                </form>
                              ) : (
                                <button
                                  className="team-group-name"
                                  onClick={() => void openGroup(g)}
                                  aria-expanded={openGroupId === g.id}
                                >
                                  <span
                                    className={
                                      openGroupId === g.id
                                        ? "team-caret open"
                                        : "team-caret"
                                    }
                                    aria-hidden="true"
                                  >
                                    ›
                                  </span>
                                  {g.name}
                                </button>
                              )}
                              {g.source === "idp" && (
                                <span className="phase-badge">from your IdP</span>
                              )}
                              {canManage && renamingGroupId !== g.id && (
                                <button
                                  onClick={() => {
                                    setGroupRename(g.name);
                                    setRenamingGroupId(g.id);
                                  }}
                                  disabled={groupBusy}
                                >
                                  Rename
                                </button>
                              )}
                              {/* Mapped groups included: api/groups.go says deleting one is how a wrong mapping is taken back, since nothing edits one in place. */}
                              {canManage && (
                                <button
                                  className="team-danger"
                                  onClick={() => deleteGroup(g)}
                                  disabled={groupBusy}
                                >
                                  Delete
                                </button>
                              )}
                            </div>

                            {openGroupId === g.id && (
                              <div className="team-group-body">
                                {groupMembers.length === 0 ? (
                                  <p className="modal-hint">
                                    Nobody in this group yet.
                                  </p>
                                ) : (
                                  <ul className="team-roster">
                                    {groupMembers.map((m) => (
                                      <li
                                        key={m.inviteId ?? m.userId}
                                        className={
                                          m.pending ? "team-person pending" : "team-person"
                                        }
                                      >
                                        <span
                                          className="team-avatar"
                                          aria-hidden="true"
                                        >
                                          {monogram(m.email)}
                                        </span>
                                        <span className="team-person-text">
                                          <span className="team-person-email">
                                            {m.email}
                                          </span>
                                          {m.pending && (
                                            <span className="team-person-meta">
                                              Invited. Joins the group once they accept.
                                            </span>
                                          )}
                                        </span>
                                        {m.pending && <span className="phase-badge">pending</span>}
                                        {canManage && (
                                          <button
                                            className="team-danger"
                                            disabled={groupBusy}
                                            onClick={() =>
                                              setConfirming({
                                                title: `Remove ${m.email}?`,
                                                body: m.inviteId
                                                  ? "They will not join this group when they accept the invite."
                                                  : "They lose the access this group gives them right away.",
                                                action: "Remove",
                                                dismiss: "Keep",
                                                focusDismiss: true,
                                                run: () =>
                                                  runGroupAction(() =>
                                                    m.inviteId
                                                      ? api.removeGroupInvite(selectedId, g.id, m.inviteId)
                                                      : api.removeGroupMember(selectedId, g.id, m.userId),
                                                  ),
                                              })
                                            }
                                          >
                                            Remove
                                          </button>
                                        )}
                                      </li>
                                    ))}
                                  </ul>
                                )}

                                {canManage && (
                                  <GroupAccess
                                    teamId={selectedId}
                                    groupId={g.id}
                                    title="Gives access to"
                                    empty="Gives access to nothing yet."
                                  />
                                )}

                                {canManage && (
                                  <form
                                    className="team-form"
                                    onSubmit={(e) => {
                                      e.preventDefault();
                                      if (!addToGroupId) return;
                                      const [kind, id] = addToGroupId.split(":", 2);
                                      void runGroupAction(() =>
                                        kind === "invite"
                                          ? api.addGroupInvite(selectedId, g.id, id)
                                          : api.addGroupMember(selectedId, g.id, id),
                                      ).then(() => setAddToGroupId(""));
                                    }}
                                  >
                                    <select
                                      className="team-form-grow"
                                      aria-label="Add a teammate"
                                      value={addToGroupId}
                                      onChange={(e) =>
                                        setAddToGroupId(e.target.value)
                                      }
                                    >
                                      <option value="">Add a teammate…</option>
                                      {members
                                        .filter(
                                          (m) =>
                                            !groupMembers.some(
                                              (gm) => gm.userId === m.userId,
                                            ),
                                        )
                                        .map((m) => (
                                          <option key={m.userId} value={`user:${m.userId}`}>
                                            {m.email}
                                          </option>
                                        ))}
                                      {g.source !== "idp" &&
                                        invites
                                          .filter(
                                            (inv) =>
                                              !groupMembers.some((gm) => gm.inviteId === inv.id),
                                          )
                                          .map((inv) => (
                                            <option key={inv.id} value={`invite:${inv.id}`}>
                                              {inv.email} (invited)
                                            </option>
                                          ))}
                                    </select>
                                    <button
                                      type="submit"
                                      disabled={groupBusy || !addToGroupId}
                                    >
                                      Add
                                    </button>
                                  </form>
                                )}
                              </div>
                            )}
                          </li>
                        ))}
                      </ul>
                    )}
                  </div>
                </div>
              )}

              {selectedTeam && shown === "scoping" && (
                <div className="team-pane">
                  <div className="team-pane-head">
                    <h4 className="team-pane-title">Dispatch scoping</h4>
                    {scoping.kind === "ready" && (
                      <span className="team-pane-count">
                        {scopes.length} {scopes.length === 1 ? "place" : "places"}
                      </span>
                    )}
                  </div>
                  {waitingNotice}
                  <p className="modal-lead">
                    Choose which namespaces each person, group or team role can
                    dispatch to, or grant a whole cluster. While the box below is
                    ticked, anything not granted is refused and logged.
                  </p>

                  {scoping.kind !== "ready" ? (
                  <SeamNotice
                    state={scoping}
                    off={SCOPING_OFF}
                  />
                  ) : (
                  <>
                  {scopeError && <p className="modal-error">{scopeError}</p>}

                  <label className="notif-toggle">
                    <input
                      type="checkbox"
                      checked={scopingMode === "enforce"}
                      disabled={scopeBusy}
                      onChange={(e) =>
                        setScopingMode_(e.target.checked ? "enforce" : "off")
                      }
                    />
                    Refuse dispatches nobody has been granted
                  </label>
                  {scopingMode !== "enforce" && (
                    <p className="modal-hint">
                      Not enforced: runs and triggers without a grant still start. Tick the box to refuse them.
                    </p>
                  )}

                  <form
                    className="team-form team-form-wrap"
                    onSubmit={(e) => {
                      e.preventDefault();
                      void grantScope();
                    }}
                  >
                    <select
                      className="team-role-select"
                      aria-label="Cluster"
                      value={scopeConnectorId}
                      onChange={(e) => {
                        setScopeConnectorId(e.target.value);
                        setScopeInstanceId("");
                        setScopeNamespace("");
                      }}
                    >
                      <option value="">Cluster…</option>
                      {connectors.map((c) => (
                        <option key={c.id} value={c.id}>
                          {c.name}
                        </option>
                      ))}
                    </select>
                    {servedBy(scopeConnectorId).length > 0 ? (
                      <select
                        className="team-role-select"
                        aria-label="Namespace"
                        value={`${scopeInstanceId}/${scopeNamespace}`}
                        onChange={(e) => {
                          const [inst, ...ns] = e.target.value.split("/");
                          setScopeInstanceId(inst);
                          setScopeNamespace(ns.join("/"));
                        }}
                      >
                        <option value="/">The whole cluster</option>
                        {servedBy(scopeConnectorId).map((si) => (
                          <option
                            key={`${si.argoInstanceId}/${si.namespace}`}
                            value={`${si.argoInstanceId}/${si.namespace}`}
                          >
                            {si.namespace}
                            {new Set(servedBy(scopeConnectorId).map((x) => x.argoInstanceId)).size > 1
                              ? argoInstance(si.argoInstanceId)
                              : ""}
                            {si.healthy ? "" : " (not healthy)"}
                          </option>
                        ))}
                      </select>
                    ) : (
                      <>
                        {/* A cluster that has not reported what it serves leaves typing as the only way. */}
                        <input
                          value={scopeInstanceId}
                          placeholder="Argo instance (optional)"
                          onChange={(e) => setScopeInstanceId(e.target.value)}
                        />
                        <input
                          value={scopeNamespace}
                          aria-label="Namespace"
                          placeholder="Blank = whole cluster"
                          onChange={(e) => setScopeNamespace(e.target.value)}
                        />
                      </>
                    )}
                    <select
                      className="team-role-select"
                      aria-label="Who"
                      aria-describedby={viewerChosen ? "scope-viewer-note scope-who-hint" : "scope-who-hint"}
                      value={scopeSubject}
                      onChange={(e) => setScopeSubject(e.target.value)}
                    >
                      <option value="">Who…</option>
                      <optgroup label="Roles">
                        {ROLES.filter((r) => r !== "viewer").map((r) => (
                          <option key={r} value={`role:${r}`}>
                            {DISPATCH_ROLE_LABEL[r]}
                          </option>
                        ))}
                      </optgroup>
                      {groups.length > 0 && (
                        <optgroup label="Groups">
                          {groups.map((g) => (
                            <option key={g.id} value={`group:${g.id}`}>
                              {g.name} (group)
                            </option>
                          ))}
                        </optgroup>
                      )}
                      <optgroup label="People">
                        {members.map((m) => (
                          <option key={m.userId} value={`user:${m.userId}`}>
                            {m.email}
                          </option>
                        ))}
                      </optgroup>
                    </select>
                    <button
                      className="primary"
                      type="submit"
                      disabled={scopeBusy || !!allowHint}
                      aria-describedby={allowHint ? "scope-allow-hint" : undefined}
                    >
                      {scopeBusy ? "Saving…" : "Allow"}
                    </button>
                  </form>
                  {viewerChosen && (
                    <p className="modal-hint" id="scope-viewer-note">{VIEWER_GRANT_NOTE}</p>
                  )}
                  {allowHint && (
                    <p className="modal-hint" id="scope-allow-hint">{allowHint}</p>
                  )}
                  <p className="modal-hint" id="scope-who-hint">
                    A role grant covers that role and every role above it, including people who get the role later. Someone whose role drops below it is no longer covered. Viewers are never covered.
                  </p>

                  <div className="team-scroll">
                    {scopes.length === 0 ? (
                      <p className="modal-hint">
                        Nobody has been granted a namespace. Add a grant above.
                      </p>
                    ) : (
                      <ul className="team-roster">
                        {scopes.map((sc) => {
                          const wide = sc.grants.length === 0 ? wholeClusterGrants(sc) : [];
                          return (
                            <li key={sc.id} className="team-card">
                              <div className="team-card-head">
                                <span className="team-card-name">{scopePlace(sc)}</span>
                              </div>
                              {sc.grants.length === 0 ? (
                                <span className="team-card-meta">
                                  {wide.length > 0 ? `${wide.map(granteeLabel).join(", ")}, from the whole cluster` : "Nobody yet."}
                                  {wide.some((g) => isViewer(g.userId)) && <span>. {VIEWER_GRANT_NOTE}</span>}
                                  {!sc.ephemeral && (
                                    <button
                                      className="team-danger"
                                      disabled={scopeBusy}
                                      onClick={() => removeScope(sc)}
                                    >
                                      {wide.length > 0 ? "Remove namespace" : "Remove"}
                                    </button>
                                  )}
                                </span>
                              ) : (
                                <div className="team-grants">
                                  {sc.grants.map((g) => (
                                    <span
                                      key={`${g.userId ?? ""}${g.groupId ?? ""}${g.role ?? ""}`}
                                      className="team-grant"
                                    >
                                      {granteeLabel(g)}
                                      {isViewer(g.userId) && <span>{VIEWER_GRANT_NOTE}</span>}
                                      {coveredBy(sc, g) && <span>already covered by {coveredBy(sc, g)}</span>}
                                      {!heldForTrigger(sc, g) && (
                                        <button
                                          className="team-grant-x"
                                          aria-label={`Revoke ${granteeLabel(g)} from ${scopePlace(sc)}`}
                                          title={`Revoke ${granteeLabel(g)} from ${scopePlace(sc)}`}
                                          disabled={scopeBusy}
                                          onClick={() => revokeGrant(sc, g)}
                                        >
                                          ✕
                                        </button>
                                      )}
                                    </span>
                                  ))}
                                </div>
                              )}
                            </li>
                          );
                        })}
                      </ul>
                    )}
                  </div>
                  </>
                  )}
                </div>
              )}

              {selectedTeam && shown === "namespaces" && (
                <div className="team-pane">
                  <div className="team-pane-head">
                    <h4 className="team-pane-title">Namespaces</h4>
                    {scoping.kind === "ready" && (
                      <span className="team-pane-count">
                        {ownedNamespaces.length}{" "}
                        {ownedNamespaces.length === 1 ? "namespace" : "namespaces"}
                      </span>
                    )}
                  </div>
                  <p className="modal-lead">
                    Dagweave creates these namespaces and deletes them, with every
                    pod, volume and secret inside. A group&apos;s namespace stays
                    until you delete it here, and a per-run namespace goes when the
                    run ends.
                  </p>

                  {scoping.kind !== "ready" ? (
                  <SeamNotice
                    state={scoping}
                    off={NAMESPACES_OFF}
                  />
                  ) : (
                  <>
                  {scopeError && <p className="modal-error">{scopeError}</p>}

                  <form
                    className="team-form team-form-wrap"
                    onSubmit={(e) => {
                      e.preventDefault();
                      void createNamespace(nsModeShown);
                    }}
                  >
                    <select
                      className="team-role-select"
                      aria-label="Cluster"
                      value={nsConnectorId}
                      onChange={(e) => {
                        setNsConnectorId(e.target.value);
                        setNsInstanceId("");
                      }}
                    >
                      <option value="">Cluster…</option>
                      {connectors.map((c) => (
                        <option key={c.id} value={c.id}>
                          {c.name}
                        </option>
                      ))}
                    </select>
                    {new Set(servedBy(nsConnectorId).map((si) => si.argoInstanceId)).size > 1 ? (
                      <select
                        className="team-role-select"
                        aria-label="Argo instance"
                        value={nsInstanceId}
                        onChange={(e) => setNsInstanceId(e.target.value)}
                      >
                        <option value="">Any Argo instance</option>
                        {[...new Set(servedBy(nsConnectorId).map((si) => si.argoInstanceId))].map((id) => (
                          <option key={id} value={id}>
                            {id}
                          </option>
                        ))}
                      </select>
                    ) : (
                      servedBy(nsConnectorId).length === 0 && (
                        <input
                          value={nsInstanceId}
                          placeholder="Argo instance (optional)"
                          onChange={(e) => setNsInstanceId(e.target.value)}
                        />
                      )
                    )}
                    <select
                      className="team-role-select"
                      aria-label="Lifetime"
                      value={nsModeShown}
                      onChange={(e) =>
                        setNsMode(e.target.value as EphemeralNamespaceMode)
                      }
                    >
                      <option value="group">One namespace the group keeps</option>
                      <option value="run" disabled={!perRunAvailable}>
                        A namespace for each run
                      </option>
                    </select>
                    <input
                      value={nsName}
                      aria-label="Namespace"
                      placeholder={
                        nsModeShown === "run" ? "Base name for each run" : "Namespace"
                      }
                      onChange={(e) => setNsName(e.target.value)}
                    />
                    {nsModeShown === "group" && (
                      <select
                        className="team-role-select"
                        aria-label="Which group may dispatch there"
                        value={nsGroupId}
                        onChange={(e) => setNsGroupId(e.target.value)}
                      >
                        <option value="">Which group may dispatch there…</option>
                        {groups.map((g) => (
                          <option key={g.id} value={g.id}>
                            {g.name}
                          </option>
                        ))}
                      </select>
                    )}
                    <button
                      className="primary"
                      type="submit"
                      disabled={scopeBusy || !nsConnectorId || !nsName.trim()}
                    >
                      {scopeBusy ? "Saving…" : "Create"}
                    </button>
                  </form>

                  {nsConnectorId && !perRunAvailable && (
                    <p className="modal-hint">
                      A namespace for each run needs Argo Workflows installed
                      cluster-wide. Set spec.argoInstallScope on this cluster&apos;s
                      ArgoConnection to allow it.
                    </p>
                  )}

                  <div className="team-scroll">
                    {ownedNamespaces.length === 0 ? (
                      <p className="modal-hint">
                        No managed namespaces.
                      </p>
                    ) : (
                      <ul className="team-roster">
                        {ownedNamespaces.map((sc) => (
                          <li key={sc.id} className="team-card">
                            <div className="team-card-head">
                              <span className="team-card-name">{scopePlace(sc)}</span>
                              <span className="phase-badge">
                                {sc.ephemeralMode === "run"
                                  ? "one per run"
                                  : "one for the group"}
                              </span>
                            </div>
                            {sc.ephemeralMode === "run" && (
                              <span className="team-card-meta">
                                Each run gets its own namespace under this name
                                and loses it when the run ends.
                              </span>
                            )}
                            <div className="team-card-actions">
                              <button
                                className="team-danger"
                                disabled={scopeBusy}
                                onClick={() => deleteNamespace(sc)}
                              >
                                Delete
                              </button>
                            </div>
                          </li>
                        ))}
                      </ul>
                    )}
                  </div>
                  </>
                  )}
                </div>
              )}

              {selectedTeam && shown === "identity" && (
                <div className="team-pane">
                  <div className="team-pane-head">
                    <h4 className="team-pane-title">Run identity</h4>
                    {identity.kind === "ready" && (
                      <span className="team-pane-count">
                        {specs.length}{" "}
                        {specs.length === 1 ? "identity" : "identities"}
                      </span>
                    )}
                  </div>

                  {identity.kind !== "ready" ? (
                  <SeamNotice
                    state={identity}
                    off={IDENTITY_OFF}
                  />
                  ) : (
                  <>
                  {allTemplates.length === 0 ? (
                    <p className="modal-lead">
                      Your cluster has no permission templates yet. Whoever installed it can add
                      them under runIdentity.templates in the chart. Until then, runs use the
                      service account their namespace gives them.
                    </p>
                  ) : (
                    <p className="modal-lead">
                      Choose what a person or group&apos;s runs can do in the
                      cluster, from the list your platform team set up. Approved
                      identities are locked, so editing one creates a new version
                      for review.
                    </p>
                  )}

                  {specError && <p className="modal-error">{specError}</p>}

                  <label className="notif-toggle">
                    <input
                      type="checkbox"
                      checked={autoApprove}
                      disabled={specBusy}
                      onChange={(e) => setAutoApprove_(e.target.checked)}
                    />
                    Let the person who builds an identity approve it themselves
                  </label>

                  {allTemplates.length > 0 && (
                    <form
                      className="team-form team-form-wrap"
                      onSubmit={(e) => {
                        e.preventDefault();
                        void createSpec();
                      }}
                    >
                      <input
                        value={specName}
                        placeholder="Name"
                        onChange={(e) => setSpecName(e.target.value)}
                      />
                      <select
                        className="team-role-select"
                        aria-label="What may it do"
                        value={specTemplateId}
                        onChange={(e) => {
                          setSpecTemplateId(e.target.value);
                          setSpecParams({});
                        }}
                      >
                        <option value="">What may it do…</option>
                        {allTemplates.map((t) => (
                          <option key={t.id} value={t.id}>
                            {t.label || t.id}
                          </option>
                        ))}
                      </select>
                      {(chosenTemplate?.params ?? []).map((param) => (
                        <input
                          key={param.name}
                          value={specParams[param.name] ?? ""}
                          placeholder={
                            (param.label || param.name) +
                            (param.required ? "" : " (optional)")
                          }
                          onChange={(e) =>
                            setSpecParams({
                              ...specParams,
                              [param.name]: e.target.value,
                            })
                          }
                        />
                      ))}
                      <select
                        className="team-role-select"
                        aria-label="Where"
                        value={specScopeId}
                        onChange={(e) => setSpecScopeId(e.target.value)}
                      >
                        <option value="">Where…</option>
                        {scopes.map((sc) => (
                          <option key={sc.id} value={sc.id}>
                            {scopeLabel(sc.id)}
                          </option>
                        ))}
                      </select>
                      <select
                        className="team-role-select"
                        aria-label="Who runs as it"
                        value={specSubject}
                        onChange={(e) => setSpecSubject(e.target.value)}
                      >
                        <option value="">Who runs as it…</option>
                        <option value="team:">Everyone on the team</option>
                        {groups.map((g) => (
                          <option key={g.id} value={`group:${g.id}`}>
                            {g.name} (group)
                          </option>
                        ))}
                        {members.map((m) => (
                          <option key={m.userId} value={`user:${m.userId}`}>
                            {m.email}
                          </option>
                        ))}
                      </select>
                      <button
                        className="primary"
                        type="submit"
                        disabled={
                          specBusy ||
                          !specName.trim() ||
                          !specTemplateId ||
                          !specScopeId ||
                          !specSubject
                        }
                      >
                        {specBusy ? "Saving…" : editingSpecId ? "Save draft" : "Build"}
                      </button>
                      {editingSpecId && (
                        <button type="button" onClick={clearSpecForm} disabled={specBusy}>
                          Cancel
                        </button>
                      )}
                    </form>
                  )}
                  {editingSpecId && (
                    <p className="modal-hint" data-testid="spec-editing">
                      Editing the draft{" "}
                      {specs.find((x) => x.id === editingSpecId)?.name ?? ""} v
                      {specs.find((x) => x.id === editingSpecId)?.version ?? ""}. Save it,
                      then submit it for review.
                    </p>
                  )}

                  <div className="team-scroll">
                    {specs.length === 0 ? (
                      <p className="modal-hint">Nothing built yet.</p>
                    ) : (
                      <ul className="team-roster">
                        {specs.map((sp) => (
                          <li key={sp.id} className="team-card">
                            <div className="team-card-head">
                              <span className="team-card-name">
                                {sp.name} v{sp.version}
                              </span>
                              <span className="phase-badge">{sp.state}</span>
                            </div>
                            <span className="team-card-meta">
                              {sp.templateId} &rarr; {specSubjectLabel(sp)}
                              {sp.scopeIds.length > 0 &&
                                ` on ${sp.scopeIds.map(scopeLabel).join(", ")}`}
                            </span>
                            {Object.keys(sp.params ?? {}).length > 0 && (
                              <span className="team-card-meta" data-testid="spec-params">
                                {Object.entries(sp.params ?? {})
                                  .map(([k, v]) => `${k} = ${v}`)
                                  .join(" · ")}
                              </span>
                            )}
                            {sp.decidedBy && (
                              <span className="team-card-meta" data-testid="spec-decision">
                                {sp.state === "approved" ? "Approved" : sp.state === "rejected" ? "Rejected" : sp.state === "revoked" ? "Revoked" : "Decided"}{" "}
                                by {memberLabel(sp.decidedBy)}
                                {sp.decidedAt ? ` on ${new Date(sp.decidedAt).toLocaleDateString()}` : ""}
                                {sp.decisionNote ? `: "${sp.decisionNote}"` : ""}
                              </span>
                            )}
                            <div className="team-card-actions">
                              {sp.state === "draft" && (
                                <>
                                  <button
                                    className="primary"
                                    disabled={specBusy}
                                    onClick={() =>
                                      void runSpecAction(() =>
                                        api.decideSASpec(sp.id, "submit"),
                                      )
                                    }
                                  >
                                    Submit
                                  </button>
                                  {allTemplates.length > 0 && (
                                    <button
                                      disabled={specBusy || editingSpecId === sp.id}
                                      onClick={() => editSpec(sp)}
                                    >
                                      Edit
                                    </button>
                                  )}
                                  <button
                                    className="team-danger"
                                    disabled={specBusy}
                                    onClick={() =>
                                      void runSpecAction(() =>
                                        api.deleteSASpec(sp.id),
                                      )
                                    }
                                  >
                                    Delete
                                  </button>
                                </>
                              )}
                              {sp.state === "pending" && (
                                <>
                                  <button
                                    className="primary"
                                    disabled={specBusy}
                                    onClick={() =>
                                      void runSpecAction(() =>
                                        api.decideSASpec(sp.id, "approve"),
                                      )
                                    }
                                  >
                                    Approve
                                  </button>
                                  <button
                                    className="team-danger"
                                    disabled={specBusy}
                                    onClick={() => decideWithReason(sp, "reject")}
                                  >
                                    Reject
                                  </button>
                                </>
                              )}
                              {sp.state === "approved" && (
                                <button
                                  className="team-danger"
                                  disabled={specBusy}
                                  onClick={() => decideWithReason(sp, "revoke")}
                                >
                                  Revoke
                                </button>
                              )}
                              {sp.state !== "draft" && (
                                <button
                                  disabled={specBusy}
                                  onClick={() => void forkSpec(sp)}
                                >
                                  New version
                                </button>
                              )}
                            </div>
                          </li>
                        ))}
                      </ul>
                    )}
                  </div>
                  </>
                  )}
                </div>
              )}

              {selectedTeam && shown === "signin" && (
                <div className="team-pane">
                  <div className="team-pane-head">
                    <h4 className="team-pane-title">Sign-in</h4>
                  </div>
                  {sso && ssoProviders.length === 0 ? (
                    <>
                      <p className="modal-lead">
                        Single sign-on isn&apos;t set up on this server.{" "}
                        {instanceAdmin ? (
                          <a href={routePath({ page: "settings", pane: "setup" })}>Set it up in Setup</a>
                        ) : (
                          "Ask whoever runs it to set it up."
                        )}
                      </p>
                      <details open={instanceAdmin}>
                        <summary>Server setup steps</summary>
                        <p className="modal-hint">
                          Set GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET, or OIDC_ISSUER, OIDC_CLIENT_ID
                          and OIDC_CLIENT_SECRET, and register both callbacks, or set
                          SAML_IDP_METADATA_URL.
                        </p>
                      </details>
                    </>
                  ) : (
                  <>
                  {ssoManagedBy ? (
                    <p className="modal-lead" data-testid="sso-managed">
                      {ssoManagedBy.name} manages single sign-on for this team. An admin of the organisation can change it
                      under Organisation. You still map provider groups to this team&apos;s groups and roles here.
                    </p>
                  ) : (
                    <p className="modal-lead">
                      Sign your team in with {ssoOIDC ? ssoName : "Google Workspace"}, in {ssoOIDC ? "four" : "five"} steps.
                    </p>
                  )}

                  {ssoError && <p className="modal-error">{ssoError}</p>}

                  <ol className="sso-steps">
                    {!ssoManagedBy && (
                    <>
                    <li className={sso?.domain ? "sso-step done" : "sso-step"}>
                      <SsoStepHead n={1} done={!!sso?.domain}>
                        {ssoGitHub ? "Enter the name of your GitHub organisation." : ssoOIDC ? "Enter the email domain your team signs in from." : "Enter your Workspace domain."}
                      </SsoStepHead>
                      {ssoProviders.length > 1 && (
                        <label className="notif-toggle">
                          Sign in with
                          <select
                            className="team-role-select"
                            aria-label="Sign-in provider"
                            value={ssoProviderId}
                            // Changed back to the unedited provider is no pick, so a later load still moves the select.
                            onChange={(e) => setSsoProvider(e.target.value === ssoUnedited ? savedProvider(sso) : e.target.value)}
                          >
                            {ssoProviders.map((p) => (
                              <option key={p.id} value={p.id}>
                                {p.name}
                              </option>
                            ))}
                          </select>
                        </label>
                      )}
                      {ssoOIDC && ssoIssuer && (
                        <p className="sso-step-note">{ssoProviderId === "saml" ? "Identity provider" : "Issuer"}: {ssoIssuer}</p>
                      )}
                      {sso?.domain && ssoProviderId !== (sso.provider ?? "google") && (
                        <p className="sso-step-warn">Saving with another provider clears the proof and turns enforcement off.</p>
                      )}
                      <form
                        className="team-form"
                        onSubmit={(e) => {
                          e.preventDefault();
                          const save = () => saveSso(ssoDomain, "");
                          const ask = changeSignOn(sso, ssoDomain, ssoProviderId, ssoName, save);
                          if (ask) setConfirming(ask);
                          else void save();
                        }}
                      >
                        <input
                          className="team-form-grow"
                          type="text"
                          aria-label={ssoGitHub ? "GitHub organisation" : ssoOIDC ? "Email domain" : "Workspace domain"}
                          placeholder={ssoGitHub ? "acme" : "acme.co.uk"}
                          value={ssoDomain}
                          onChange={(e) => setSsoDomain(e.target.value)}
                        />
                        <button type="submit" className="primary" disabled={!ssoDomain.trim()}>
                          Save domain
                        </button>
                      </form>
                      <RedirectAddresses provider={ssoProviderView} />
                    </li>

                    {!ssoOIDC && (
                    <li className={sso?.adminSubject ? "sso-step done" : "sso-step"}>
                      <SsoStepHead n={2} done={!!sso?.adminSubject}>
                        Enter an admin in that domain. Dagweave reads your groups as that admin.
                      </SsoStepHead>
                      <form
                        className="team-form"
                        onSubmit={(e) => {
                          e.preventDefault();
                          if (sso?.domain) void saveSso(sso.domain, ssoSubject);
                        }}
                      >
                        <input
                          className="team-form-grow"
                          type="email"
                          aria-label="Directory admin"
                          placeholder={sso?.domain ? `admin@${sso.domain}` : "admin@acme.co.uk"}
                          value={ssoSubject}
                          disabled={!sso?.domain}
                          onChange={(e) => setSsoSubject(e.target.value)}
                        />
                        <button
                          type="submit"
                          className="primary"
                          disabled={!sso?.domain || !ssoSubject.trim()}
                        >
                          Save admin
                        </button>
                      </form>
                      {sso?.domain && !sso.adminSubject && (
                        <p className="sso-step-warn">Until you do, nothing is read from Google.</p>
                      )}
                    </li>
                    )}

                    <li className={sso?.verified ? "sso-step done" : "sso-step"}>
                      <SsoStepHead n={ssoOIDC ? 2 : 3} done={!!sso?.verified}>
                        {sso?.domain
                          ? `Sign in with your ${sso.domain} ${ssoName} account to prove you own it.`
                          : `Sign in with your ${ssoName} account to prove you own it.`}
                      </SsoStepHead>
                      {/* A popup and not a redirect, so the admin keeps this pane and their session. */}
                      <div className="team-form">
                        <button
                          type="button"
                          className={sso?.verified ? undefined : "primary"}
                          disabled={!sso?.domain}
                          onClick={() => ssoTest.start(`${api.base}/api/teams/${encodeURIComponent(selectedTeam.id)}/sso/verify`)}
                        >
                          Test with {ssoName}
                        </button>
                      </div>
                      <SsoTestResult test={ssoTest} name={ssoName} />
                      {sso?.domain && (
                        <p className="sso-step-note">
                          {sso.verified ? `Verified as ${sso.domain}.` : "Not verified yet."}
                        </p>
                      )}
                      {ssoOIDC && sso?.verified && (
                        <p className="sso-step-note" data-testid="sso-test-groups">
                          {sso.testGroups?.length
                            ? `That sign-in carried these groups: ${sso.testGroups.join(", ")}.`
                            : `That sign-in carried no groups. Check that ${ssoName} puts ${ssoProviderId === "saml" ? "a groups attribute in the assertion" : "a groups claim in the ID token"}, or nobody is added by group.`}
                        </p>
                      )}
                    </li>

                    </>
                    )}

                    <li className={usedGroups.length > 0 ? "sso-step done" : "sso-step"}>
                      {ssoManagedBy ? (
                        <p className="sso-step-head">Map a provider group to a Dagweave group and a role.</p>
                      ) : (
                        <SsoStepHead n={ssoOIDC ? 3 : 4} done={usedGroups.length > 0}>
                          {`Map a ${mapProvider} group to a Dagweave group and a role.`}
                        </SsoStepHead>
                      )}
                      <form
                        className="notif-form"
                        onSubmit={(e) => {
                          e.preventDefault();
                          void (async () => {
                            try {
                              await api.createGroup(selectedTeam.id, mapGroupName, {
                                idpGroupId: mapIdpGroup,
                                ssoRole: mapRole,
                              });
                              setMapIdpGroup("");
                              setMapGroupName("");
                              const list = await api.listGroups(selectedTeam.id);
                              if (selectedRef.current !== selectedTeam.id) return;
                              setGroups(list);
                              setGroupsFor(selectedTeam.id);
                              setSsoError(null);
                            } catch (err) {
                              if (selectedRef.current !== selectedTeam.id) return;
                              setSsoError(err instanceof Error ? err.message : String(err));
                            }
                          })();
                        }}
                      >
                        <label>
                          {ssoManagedBy ? "Identity provider group" : `${mapProvider} group`}
                          <input
                            type="text"
                            list={ssoOIDC && !ssoManagedBy ? "sso-test-groups" : undefined}
                            placeholder={ssoManagedBy ? "Engineering" : ssoOIDC ? sso?.testGroups?.[0] ?? "Engineering" : "engineering@acme.co.uk"}
                            value={mapIdpGroup}
                            disabled={!canMap}
                            onChange={(e) => setMapIdpGroup(e.target.value)}
                          />
                        </label>
                        <label>
                          Fills the Dagweave group
                          <input
                            type="text"
                            placeholder="Engineering"
                            value={mapGroupName}
                            disabled={!canMap}
                            onChange={(e) => setMapGroupName(e.target.value)}
                          />
                        </label>
                        <label>
                          Its members get
                          {/* Owner is left off because no sync demotes one, and a role the sync cannot rank empties the group. */}
                          <select
                            className="team-role-select"
                            value={mapRole}
                            disabled={!canMap}
                            onChange={(e) => setMapRole(e.target.value as SSORole)}
                          >
                            {roleOptions(ROLES.filter((r) => r !== "owner"))}
                          </select>
                        </label>
                        <button
                          type="submit"
                          className="primary"
                          disabled={
                            !canMap || !mapIdpGroup.trim() || !mapGroupName.trim()
                          }
                        >
                          Map group
                        </button>
                      </form>
                      {ssoOIDC && (
                        <datalist id="sso-test-groups">
                          {sso?.testGroups?.map((g) => <option key={g} value={g} />)}
                        </datalist>
                      )}
                      <p className="sso-step-warn">
                        A mapping can&apos;t be edited. To change one, delete it and map the group again.
                      </p>
                      {ssoOIDC && !ssoManagedBy && !sso?.enforced && (
                        <p className="sso-step-warn">Nobody is added from {ssoName} until step 4 is on.</p>
                      )}
                      {ssoOIDC && !ssoManagedBy && !!sso?.testGroups?.length && (
                        <ul className="team-roster" data-testid="sso-mapping-preview">
                          {sso.testGroups.map((tg) => {
                            const hit = usedGroups.find(
                              (g) => g.idpGroupId.trim().toLowerCase() === tg.trim().toLowerCase(),
                            );
                            return (
                              <li key={tg} className="team-person">
                                <span className="team-person-text">
                                  <span className="team-person-email">{tg}</span>
                                </span>
                                <span className="phase-badge">
                                  {hit ? `joins ${hit.name} as ${hit.ssoRole}` : "not mapped"}
                                </span>
                              </li>
                            );
                          })}
                        </ul>
                      )}
                      {mappedGroups.length > 0 ? (
                        <ul className="team-roster">
                          {mappedGroups.map((g) => (
                            <li key={g.id} className="team-person">
                              <span className="team-person-text">
                                <span className="team-person-email">{g.idpGroupId}</span>
                              </span>
                              <span className="phase-badge">{g.name}</span>
                              <span className="phase-badge">{g.ssoRole}</span>
                              {g.unused && (
                                <span className="sso-step-warn">
                                  {ssoManagedBy
                                    ? "Not used with the organisation's sign-on. To use it, delete it and map the group again."
                                    : "Not used: it was made for the organisation's sign-on. To use it, delete it and map the group again."}
                                </span>
                              )}
                              <button className="team-danger" onClick={() => deleteGroup(g)}>
                                Delete
                              </button>
                            </li>
                          ))}
                        </ul>
                      ) : (
                        <p className="sso-step-note">
                          No groups mapped, so nobody is added from {ssoManagedBy ? "the identity provider" : ssoName}.
                        </p>
                      )}
                    </li>

                    {!ssoManagedBy && (
                    <li className={sso?.enforced ? "sso-step done" : "sso-step"}>
                      <SsoStepHead n={ssoOIDC ? 4 : 5} done={!!sso?.enforced}>
                        Make {ssoName} the only way in.
                      </SsoStepHead>
                      <label className="notif-toggle">
                        <input
                          type="checkbox"
                          checked={sso?.enforced ?? false}
                          disabled={!sso?.verified}
                          onChange={(e) => {
                            const on = e.target.checked;
                            const set = async () => {
                              try {
                                setSso(await ssoWrite(api.setTeamSSOEnforced(selectedTeam.id, on)));
                                setSsoError(null);
                              } catch (err) {
                                setSsoError(err instanceof Error ? err.message : String(err));
                              }
                            };
                            if (on) {
                              const github = (savedProvider(sso) || ssoProviderId) === "github";
                              setConfirming(requireSignOn(ssoName, sso?.domain ?? "", { team: selectedTeam.name }, github, set));
                            } else void set();
                          }}
                        />
                        Require {ssoName} sign-in for this team
                      </label>
                      <MachineSignInLimit
                        days={sso?.machineSignInDays ?? 7}
                        disabled={!sso?.domain}
                        onChange={(days) => {
                          void (async () => {
                            try {
                              setSso(await ssoWrite(api.setTeamSSOMachineSignIn(selectedTeam.id, days)));
                              setSsoError(null);
                            } catch (err) {
                              setSsoError(err instanceof Error ? err.message : String(err));
                            }
                          })();
                        }}
                      />
                      <p className="sso-step-warn">
                        {(savedProvider(sso) || ssoProviderId) === "github"
                          ? `This binds members of the mapped GitHub teams, whatever their address: they can only sign in through the ${sso?.domain || "connected"} GitHub organisation.`
                          : `Passwords and GitHub stop working for anyone on the team with an @${sso?.domain} address.`}{" "}
                        Everyone else signs in as before.
                      </p>
                    </li>
                    )}
                  </ol>
                  {!ssoManagedBy && sso?.domain && (
                    <div className="team-form-foot">
                      <button className="team-danger" onClick={removeSso}>
                        Remove {ssoName} sign-in
                      </button>
                    </div>
                  )}
                  </>
                  )}
                </div>
              )}

              {selectedTeam && shown === "notifications" && (
                <div className="team-pane">
                  <div className="team-pane-head">
                    <h4 className="team-pane-title">Notifications</h4>
                  </div>
                  {canManage && (
                    <p className="modal-lead">
                      Choose who hears about failed runs, runs waiting for approval and offline clusters.
                    </p>
                  )}

                  {notifError && <p className="modal-error">{notifError}</p>}

                  {!canManage && notifSummary && (
                    <p className="modal-hint" data-testid="notif-status">
                      {memberAlertStatus(notifSummary)}
                    </p>
                  )}

                  {emailSetUp && (canManage || notifSummary?.email !== false) && <>
                  <label className="notif-toggle">
                    <input
                      type="checkbox"
                      aria-describedby="alert-mute-hint"
                      checked={alertsMuted === true}
                      disabled={alertsMuted === null}
                      onChange={(e) => void saveAlertMute(e.target.checked)}
                    />
                    Do not email me these alerts
                  </label>
                  <p className="modal-hint" id="alert-mute-hint">
                    The rest of the team still gets them.
                  </p>
                  </>}

                  {canManage && <form
                    className="notif-form"
                    onSubmit={(e) => {
                      e.preventDefault();
                      void saveNotifications();
                    }}
                  >
                    <label className="notif-toggle">
                      <input
                        type="checkbox"
                        checked={notifyOnFailure}
                        onChange={(e) => {
                          setNotifyOnFailure(e.target.checked);
                          setNotifSaved(false);
                        }}
                      />
                      Alert when a run fails
                    </label>

                    <label className="notif-toggle">
                      <input
                        type="checkbox"
                        aria-describedby="alert-approval-hint"
                        checked={notifyOnApproval}
                        onChange={(e) => {
                          setNotifyOnApproval(e.target.checked);
                          setNotifSaved(false);
                        }}
                      />
                      Alert when a run waits for approval
                    </label>
                    <p className="modal-hint" id="alert-approval-hint">
                      Sent to the same email and Slack as the other alerts, once for each step of a run.
                    </p>

                    <label className="notif-toggle">
                      <input
                        type="checkbox"
                        checked={!muteConnectorOffline}
                        onChange={(e) => {
                          setMuteConnectorOffline(!e.target.checked);
                          setNotifSaved(false);
                        }}
                      />
                      Alert when a cluster goes offline
                    </label>
                    <p className="modal-hint">
                      One alert each time a cluster stops answering.
                    </p>

                    <label>
                      Send alert email to
                      <input
                        type="email"
                        value={notifyEmail}
                        placeholder="Blank sends it to the team's owners"
                        readOnly={!emailSetUp}
                        aria-disabled={!emailSetUp || undefined}
                        aria-describedby="notif-recipients"
                        onChange={(e) => {
                          setNotifyEmail(e.target.value);
                          setNotifSaved(false);
                        }}
                      />
                    </label>
                    <p className="modal-hint" id="notif-recipients" data-testid="notif-recipients">
                      {!emailSetUp
                        ? slackWebhookUrl.trim()
                          ? "Email is not set up on this server, so alerts go by Slack only."
                          : "Email is not set up on this server and there is no Slack webhook, so nobody gets these alerts."
                        : notifyEmail.trim()
                        ? `Alert email goes to ${notifyEmail.trim()}.`
                        : ownerEmails.length
                          ? `Alert email goes to the team's owners: ${ownerEmails.join(", ")}.`
                          : slackWebhookUrl.trim()
                            ? "No owner gets alert email, so alerts go by Slack only."
                            : "No owner gets alert email and there is no Slack webhook, so nobody gets these alerts."}
                    </p>

                    <label>
                      Slack webhook
                      <input
                        type="url"
                        value={slackWebhookUrl}
                        placeholder="Slack incoming-webhook URL (optional)"
                        onChange={(e) => {
                          setSlackWebhookUrl(e.target.value);
                          setNotifSaved(false);
                        }}
                      />
                    </label>
                    <p className="modal-hint">
                      Every alert ticked above also posts here, whoever the email goes to.
                    </p>

                    <p className="modal-hint" data-testid="notif-status">
                      {!notifAnyOn
                        ? "Off. Nothing is sent."
                        : notifReachable
                          ? `On for ${andList([notifyOnFailure && "failed runs", notifyOnApproval && "runs waiting for approval", !muteConnectorOffline && "clusters going offline"])}.`
                          : "Not sent: no email or Slack webhook can receive these alerts."}
                      {notifDirty ? " You have changes that are not saved yet." : ""}
                    </p>
                    {(!notifAnyOn || notifReachable) && <>
                      <p className="modal-hint" data-testid="notif-rate">
                        {[
                          notifyOnFailure && "One message the first time a run fails.",
                          notifyOnApproval && "One message when a run starts waiting for approval.",
                          !muteConnectorOffline &&
                            "One message each time a cluster stops answering. Nothing is repeated while a cluster stays down.",
                        ]
                          .filter(Boolean)
                          .join(" ") || "Nothing is sent."}
                      </p>
                      {notifyOnFailure && (
                        <div className="notif-preview" data-testid="notif-preview">
                          <p className="modal-hint">What a failed run sends:</p>
                          <pre>
                            {`Subject: dagweave run failed: nightly-etl\n\nYour dagweave run for "nightly-etl" failed.\n\nFailed step: load\nError: exit code 1\n\nView the run: <link to the run>`}
                          </pre>
                        </div>
                      )}

                      {notifyOnApproval && (
                        <div className="notif-preview" data-testid="notif-preview-approval">
                          <p className="modal-hint">What a waiting run sends:</p>
                          <pre>
                            {`Subject: dagweave run needs approval: release-with-approval\n\nrelease-with-approval is waiting for approval at approve-prod.\n\nView the run: <link to the run>`}
                          </pre>
                        </div>
                      )}
                    </>}

                    <div className="team-form-foot">
                      <button
                        className="primary"
                        type="submit"
                        disabled={notifSaving}
                      >
                        {notifSaving ? "Saving…" : notifSaved ? "Saved" : "Save"}
                      </button>
                    </div>
                  </form>}
                </div>
              )}
            </main>
          </div>
        )}
      </div>

      {removing && (
        <RemoveMemberDialog
          teamId={selectedId}
          member={removing}
          onClose={() => {
            setRemoving(null);
            // A refused removal may have shown that the roster is out of date.
            void loadMembers(selectedId);
          }}
          onRemoved={() => memberRemoved(removing)}
        />
      )}

      {confirming && (
        <ConfirmDialog
          confirmation={confirming}
          onClose={() => setConfirming(null)}
        />
      )}
    </div>
  );
}

function andList(parts: (string | false)[]): string {
  const on = parts.filter(Boolean);
  return on.length > 1 ? `${on.slice(0, -1).join(", ")} and ${on[on.length - 1]}` : String(on[0]);
}

function notifKey(onFailure: boolean, onApproval: boolean, muteOffline: boolean, email: string, slack: string): string {
  return JSON.stringify([onFailure, onApproval, muteOffline, email.trim(), slack.trim()]);
}
