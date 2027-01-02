"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { api, ApiError } from "./api";
import { useDialog } from "./useDialog";
import type { Grant, GrantRelation, Group, TeamMember } from "./types";
import { unreadNotice } from "./unreadNotice";
import { routePath } from "./route";
import { useCan } from "./useCan";

type Props = {
  // The object being shared. objType is one of the grantable resource types
  // (workflow/connector/template); name is shown in the header.
  objType: "workflow" | "connector" | "template";
  id: string;
  name: string;
  onClose: () => void;
};

// Only a workflow has a run relation (authz/model.fga).
function relationsFor(objType: Props["objType"]): GrantRelation[] {
  return objType === "workflow"
    ? ["viewer", "runner", "deleter", "editor"]
    : ["viewer", "deleter", "editor"];
}

export const RELATION_LABEL: Record<GrantRelation, string> = {
  viewer: "Can view",
  runner: "Can run",
  editor: "Can edit",
  deleter: "Can delete",
};

// What each role allows, and which roles it takes in, per authz/model.fga.
function relationHint(r: GrantRelation, objType: Props["objType"]): string {
  switch (r) {
    case "viewer":
      return objType === "connector"
        ? "Can view: see this cluster and its health. Everyone on the team can already do this."
        : "Can view: see it, but not change it.";
    case "runner":
      return "Can run: start runs, but not change it. Give Can view as well if they should see it.";
    case "editor":
      return objType === "workflow"
        ? "Can edit: change it. Includes Can view, Can run and Can delete."
        : objType === "connector"
          ? "Can edit: change this cluster and remove it. Includes Can view and Can delete."
          : "Can edit: change it. Includes Can view and Can delete.";
    case "deleter":
      return objType === "connector"
        ? "Can delete: remove this cluster, but not change it."
        : "Can delete: delete it, but not change it.";
  }
}

// What team roles give before anything is shared by name.
const ROLE_ACCESS: Record<Props["objType"], string> = {
  workflow: "everyone can view it, and editors, admins and owners can also change and run it.",
  template: "everyone can view it, and editors, admins and owners can also change it.",
  connector: "everyone on the team can see this cluster.",
};

// Said when the roster read fails. A team holds at least the caller, so an empty
// picker is always a failed read, and it must not look like a team with nobody
// in it.
const ROSTER_UNREAD = unreadNotice(
  "this team's members and groups",
  "a team with nobody in it",
  "Reload to try again.",
);

// Per-resource sharing: list the people and groups a
// workflow (or connector/template) is shared with, add a grant, and revoke one.
// The picker offers the caller's
// active team: its members, and its groups when any exist.
export function ShareModal({ objType, id, name, onClose }: Props) {
  const dialog = useDialog(onClose);
  const { can } = useCan();
  const [grants, setGrants] = useState<Grant[]>([]);
  const [members, setMembers] = useState<TeamMember[]>([]);
  const [self, setSelf] = useState("");
  const [groups, setGroups] = useState<Group[]>([]);
  // Only a list that was read can show that a group is gone.
  const [groupsRead, setGroupsRead] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // The instance has no grants route: sharing needs teams, which an admin turns on.
  const [unavailable, setUnavailable] = useState(false);
  // The route exists but the object does not: the cluster or workflow is gone, which is not a teams matter.
  const [gone, setGone] = useState(false);
  // Distinct again: the roster never arrived, so the picker is short.
  const [rosterUnread, setRosterUnread] = useState(false);

  // One picker for both kinds, encoded as "user:<id>" or "group:<id>".
  const [addSubject, setAddSubject] = useState("");
  const [addRelation, setAddRelation] = useState<GrantRelation>("viewer");
  const [busy, setBusy] = useState(false);
  // The grant whose Revoke was pressed, waiting on a second click.
  const [confirming, setConfirming] = useState<Grant | null>(null);
  // The latest add, which the status line offers to undo.
  const [added, setAdded] = useState<Grant | null>(null);
  const subjectSelect = useRef<HTMLSelectElement>(null);
  const shareButton = useRef<HTMLButtonElement>(null);

  const loadGrants = useCallback(async () => {
    setError(null);
    try {
      setGrants(await api.listGrants(objType, id));
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) {
        // A 404 the server wrote names the object; the mux's own 404 means there is no grants route.
        if (e.serverText) setGone(true);
        else setUnavailable(true);
      }
      else setError(e instanceof Error ? e.message : String(e));
    }
  }, [objType, id]);

  const loadSubjects = useCallback(async () => {
    try {
      const { activeTeamId } = await api.listTeams();
      if (!activeTeamId) return;
      // Nobody shares with themselves. A failed "who am I" leaves the list whole.
      const me = await api.me().catch(() => null);
      const all = await api.listMembers(activeTeamId);
      setMembers(all);
      setSelf(me?.status === "authed" ? me.user.email.toLowerCase() : "");
      try {
        setGroups(await api.listGroups(activeTeamId));
        setGroupsRead(true);
      } catch (e) {
        // Unmounted without a group store, and the mux's 404 does mean none here.
        if (!(e instanceof ApiError && e.status === 404)) throw e;
        setGroups([]);
      }
      setRosterUnread(false);
    } catch {
      setGroupsRead(false);
      setRosterUnread(true);
    }
  }, []);

  useEffect(() => {
    void loadGrants();
    void loadSubjects();
  }, [loadGrants, loadSubjects]);

  if (gone) {
    return (
      <div className="modal-backdrop" {...dialog.backdrop}>
        <div className="modal code" ref={dialog.panel} tabIndex={-1} role="dialog" aria-modal="true" aria-label={`Share · ${name}`} onClick={(e) => e.stopPropagation()}>
          <div className="code-header">
            <h2>Share · {name}</h2>
            <div className="code-actions">
              <button onClick={onClose}>Close</button>
            </div>
          </div>
          <p className="modal-hint" data-testid="share-gone">
            This {objType === "connector" ? "cluster" : objType} no longer exists, so it cannot be shared.
          </p>
        </div>
      </div>
    );
  }

  if (unavailable) {
    return (
      <div className="modal-backdrop" {...dialog.backdrop}>
        <div className="modal code" ref={dialog.panel} tabIndex={-1} role="dialog" aria-modal="true" aria-label={`Share · ${name}`} onClick={(e) => e.stopPropagation()}>
          <div className="code-header">
            <h2>Share · {name}</h2>
            <div className="code-actions">
              <button onClick={onClose}>Close</button>
            </div>
          </div>
          <p className="modal-hint" data-testid="share-unavailable">
            Sharing needs teams. Ask an admin to turn them on.
          </p>
        </div>
      </div>
    );
  }

  // Resolve a grant to something readable, falling back to the raw id.
  const labelFor = (g: Grant) =>
    g.groupId
      ? groups.find((x) => x.id === g.groupId)?.name ?? (groupsRead ? "Deleted group" : g.groupId)
      : members.find((m) => m.userId === g.userId)?.email ?? g.userId ?? "";

  // Submitting disabled the Share button, which drops the keyboard's focus to the page behind. After a
  // fast answer the focus can still be on the button.
  // Focus the person has moved elsewhere stays put.
  function restoreFocus() {
    if (document.activeElement === document.body || document.activeElement === shareButton.current) {
      subjectSelect.current?.focus();
    }
  }

  async function addGrant() {
    if (!addSubject) return;
    setBusy(true);
    setError(null);
    try {
      const [kind, subjectId] = addSubject.split(":");
      const grant: Grant = {
        ...(kind === "group" ? { groupId: subjectId } : { userId: subjectId }),
        relation: addRelation,
      };
      // Sharing what is already shared adds nothing, so Undo must not take the access they had. The list is
      // read here because the one on screen may not have loaded, or may be out of date.
      const before = await api.listGrants(objType, id).catch(() => null);
      const already = before?.some(
        (g) => g.userId === grant.userId && g.groupId === grant.groupId && g.relation === grant.relation,
      );
      await api.createGrant(objType, id, grant);
      setAdded(already === false ? grant : null);
      setAddSubject("");
      restoreFocus();
      await loadSubjects();
      await loadGrants();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      restoreFocus();
    } finally {
      setBusy(false);
    }
  }

  async function revoke(g: Grant) {
    setConfirming(null);
    setError(null);
    try {
      await api.revokeGrant(objType, id, g);
      setAdded((a) =>
        a && a.userId === g.userId && a.groupId === g.groupId && a.relation === g.relation ? null : a,
      );
      await loadSubjects();
      await loadGrants();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div className="modal code" ref={dialog.panel} tabIndex={-1} role="dialog" aria-modal="true" aria-label={`Share · ${name}`} onClick={(e) => e.stopPropagation()}>
        <div className="code-header">
          <h2>Share · {name}</h2>
          <div className="code-actions">
            <button onClick={onClose}>Close</button>
          </div>
        </div>

        {error && <p className="modal-error">{error}</p>}

        <p className="modal-hint" data-testid="share-people-link">
          Only people on your team can be added here.{" "}
          <a href={routePath({ page: "settings", pane: "people" })}>Invite someone in People</a>
        </p>

        <p className="modal-hint">Your team&apos;s roles already give access: {ROLE_ACCESS[objType]}</p>

        {grants.length === 0 && !error ? (
          <p className="modal-hint">
            Not shared with anyone by name yet. Add a teammate or a group below.
          </p>
        ) : (
          <ul className="workflow-list team-member-list">
            {grants.map((g) =>
              confirming === g ? (
                <li
                  key={`${g.groupId ?? g.userId}:${g.relation}`}
                  className="team-member-row exec-row"
                >
                  <span className="team-member-email">
                    Remove {labelFor(g)}&apos;s access to {name} (
                    {RELATION_LABEL[g.relation] ?? g.relation})?
                  </span>
                  <button className="danger" onClick={() => void revoke(g)}>
                    Remove access
                  </button>
                  <button onClick={() => setConfirming(null)}>Keep</button>
                </li>
              ) : (
                <li
                  key={`${g.groupId ?? g.userId}:${g.relation}`}
                  className="team-member-row exec-row"
                >
                  <span className="team-member-email">{labelFor(g)}</span>
                  {g.groupId && <span className="phase-badge">group</span>}
                  <span className="phase-badge">{RELATION_LABEL[g.relation] ?? g.relation}</span>
                  <button className="danger" onClick={() => setConfirming(g)}>
                    Revoke
                  </button>
                </li>
              ),
            )}
          </ul>
        )}

        {rosterUnread && (
          <p className="modal-error" data-testid="share-roster-unread">
            {ROSTER_UNREAD}
          </p>
        )}

        <form
          className="workflow-rename team-add"
          onSubmit={(e) => {
            e.preventDefault();
            void addGrant();
          }}
        >
          <select
            ref={subjectSelect}
            className="team-role-select"
            value={addSubject}
            onChange={(e) => setAddSubject(e.target.value)}
          >
            <option value="">Select a teammate or group…</option>
            {members.filter((m) => m.email.toLowerCase() !== self).map((m) => (
              <option key={m.userId} value={`user:${m.userId}`}>
                {m.email}
              </option>
            ))}
            {groups.map((g) => (
              <option key={g.id} value={`group:${g.id}`}>
                {g.name} (group)
              </option>
            ))}
          </select>
          <select
            className="team-role-select"
            value={addRelation}
            onChange={(e) => setAddRelation(e.target.value as GrantRelation)}
          >
            {relationsFor(objType).map((r) => (
              <option key={r} value={r}>
                {RELATION_LABEL[r]}
              </option>
            ))}
          </select>
          <button
            ref={shareButton}
            className="primary"
            type="submit"
            disabled={busy || !addSubject}
          >
            {busy ? "Sharing…" : "Share"}
          </button>
        </form>
        {/* Always mounted, so a screen reader hears the line arrive. */}
        <div role="status">
          {added && (
            <p className="modal-success">
              Shared with {labelFor(added)}
              {added.groupId ? " (group)" : ""}: {RELATION_LABEL[added.relation]}.{" "}
              <button type="button" onClick={() => void revoke(added)}>
                Undo
              </button>
            </p>
          )}
        </div>
        <p className="modal-hint">{relationHint(addRelation, objType)}</p>
        {objType === "connector" && (
          <p className="modal-hint" data-testid="share-dispatch-line">
            Running workflows on a cluster is set under{" "}
            {can.manage ? (
              <a href={routePath({ page: "settings", pane: "scoping" })}>Dispatch scoping</a>
            ) : (
              "Dispatch scoping"
            )}
            , not here.
          </p>
        )}
      </div>
    </div>
  );
}
