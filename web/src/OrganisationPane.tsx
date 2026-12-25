"use client";

// Team settings > Organisation, for the active team: the organisation it is in and
// the teams in it, the invitations waiting for it, and the actions its owner or an
// organisation admin may take.
import { useCallback, useEffect, useState } from "react";
import { api } from "./api";
import { useLeaveGuard } from "./settingsGuard";
import type { OrganisationState, Team } from "./types";

type Props = {
  team: Team;
  // The team list carries each team's organisation, so it is reloaded after a change.
  onChanged: () => void;
};

export function OrganisationPane({ team, onChanged }: Props) {
  const [state, setState] = useState<OrganisationState | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [name, setName] = useState("");
  const [inviteId, setInviteId] = useState("");
  const [notice, setNotice] = useState<string | null>(null);
  const owner = team.role === "owner";
  useLeaveGuard(name.trim() || inviteId.trim() ? "A form on this pane has changes that are not saved." : null);

  const load = useCallback(async () => {
    setError(null);
    try {
      setState(await api.getOrganisation());
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load, team.id]);

  async function act(run: () => Promise<unknown>, done: string): Promise<boolean> {
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      await run();
      setNotice(done);
      await load();
      onChanged();
      return true;
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      return false;
    } finally {
      setBusy(false);
    }
  }

  const org = state?.organisation ?? null;
  return (
    <div className="team-pane" data-testid="organisation-pane">
      <div className="team-pane-head">
        <h4 className="team-pane-title">Organisation</h4>
      </div>
      <p className="modal-lead">
        Teams in one organisation can list WorkflowTemplates in the marketplace for each other to install.
        Each team keeps its own people.
      </p>
      {error && <p className="modal-error">{error}</p>}
      {notice && <p className="modal-hint">{notice}</p>}
      {state === null && !error && <p className="modal-hint">Loading…</p>}

      {org && (
        <>
          <p>
            {team.name} is in <strong>{org.name}</strong>.
          </p>
          <ul className="org-teams">
            {org.teams.map((t) => (
              <li key={t.id}>{t.id === team.id ? `${t.name} (this team)` : t.name}</li>
            ))}
          </ul>

          {org.admin && (
            <form
              className="team-new"
              onSubmit={(e) => {
                e.preventDefault();
                const id = inviteId.trim();
                if (!id) return;
                void act(() => api.inviteTeamToOrganisation(id), "Invited. The team joins when one of its owners accepts.").then(
                  (ok) => ok && setInviteId(""),
                );
              }}
            >
              <input
                value={inviteId}
                placeholder="Team id to invite"
                aria-label="Team id to invite"
                onChange={(e) => setInviteId(e.target.value)}
              />
              <button type="submit" disabled={busy || !inviteId.trim()}>
                Invite team
              </button>
            </form>
          )}
          {org.admin && (org.invited ?? []).length > 0 && (
            <p className="modal-hint">Invited, not joined yet: {(org.invited ?? []).map((t) => t.name).join(", ")}.</p>
          )}

          {owner && (
            <button
              type="button"
              disabled={busy}
              onClick={() =>
                void act(
                  () => api.leaveOrganisation(),
                  `${team.name} has left ${org.name}. Templates other teams installed from it stay theirs.`,
                )
              }
            >
              Take {team.name} out of {org.name}
            </button>
          )}
        </>
      )}

      {state && !org && (
        <>
          <p>{team.name} isn't in an organisation.</p>
          {state.invitations.length > 0 && (
            <ul className="org-invitations">
              {state.invitations.map((o) => (
                <li key={o.id}>
                  {o.name} has invited {team.name}.{" "}
                  {owner ? (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => void act(() => api.acceptOrganisation(o.id), `${team.name} has joined ${o.name}.`)}
                    >
                      Join {o.name}
                    </button>
                  ) : (
                    "A team owner can accept it."
                  )}
                </li>
              ))}
            </ul>
          )}
          {owner && (
            <form
              className="team-new"
              onSubmit={(e) => {
                e.preventDefault();
                const n = name.trim();
                if (!n) return;
                void act(() => api.createOrganisation(n), `Created ${n} with ${team.name} in it.`).then(
                  (ok) => ok && setName(""),
                );
              }}
            >
              <input
                value={name}
                placeholder="New organisation name"
                aria-label="New organisation name"
                maxLength={100}
                onChange={(e) => setName(e.target.value)}
              />
              <button type="submit" disabled={busy || !name.trim()}>
                Create organisation
              </button>
            </form>
          )}
          <p className="modal-hint">
            To join an existing organisation, give one of its admins this team&apos;s id: <code>{team.id}</code>
          </p>
        </>
      )}
    </div>
  );
}
