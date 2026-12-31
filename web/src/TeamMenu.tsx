"use client";

import { useCallback, useEffect, useState, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { api, ApiError } from "./api";
import type { Team } from "./types";

// What the header knows about the caller's teams. "off" is a server with teams disabled.
export type TeamsState =
  | { status: "off" }
  | { status: "loading" }
  | { status: "error" }
  | { status: "ready"; teams: Team[]; activeTeamId: string };

export function useTeams(enabled: boolean): { state: TeamsState; reload: () => void } {
  const [state, setState] = useState<TeamsState>({ status: enabled ? "loading" : "off" });
  const reload = useCallback(() => {
    if (!enabled) return;
    api
      .listTeams()
      .then((r) => setState({ status: "ready", teams: r.teams, activeTeamId: r.activeTeamId }))
      .catch((e) => setState({ status: e instanceof ApiError && e.status === 404 ? "off" : "error" }));
  }, [enabled]);
  useEffect(() => {
    if (!enabled) {
      setState({ status: "off" });
      return;
    }
    setState((s) => (s.status === "ready" ? s : { status: "loading" }));
    reload();
  }, [enabled, reload]);
  return { state, reload };
}

// Lands on the workflows list, not a reload: a run page of the old team would say it could not load.
function useSwitch(reload: () => void) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const pick = async (id: string) => {
    setBusy(true);
    setError(null);
    try {
      await api.switchTeam(id);
      window.location.assign("/workflows");
    } catch (e) {
      setError("Couldn't switch team: " + (e instanceof Error ? e.message : String(e)));
      setBusy(false);
      if (e instanceof ApiError && e.status === 403) reload();
    }
  };
  return { busy, error, pick };
}

export function whoseTeam(t: Team): string {
  if (t.yours) return "Your personal team";
  const role = t.role.charAt(0).toUpperCase() + t.role.slice(1);
  return t.ownerEmail ? `${role}, owner ${t.ownerEmail}` : role;
}

function Radios({
  teams,
  activeTeamId,
  switcher,
}: {
  teams: Team[];
  activeTeamId: string;
  switcher: ReturnType<typeof useSwitch>;
}) {
  return (
    <>
      {teams.map((t) => (
        <button
          key={t.id}
          role="menuitemradio"
          aria-checked={t.id === activeTeamId}
          className="tb-team-item"
          disabled={switcher.busy}
          onClick={() => (t.id === activeTeamId ? undefined : void switcher.pick(t.id))}
        >
          <span className="tb-team-name">{t.name}</span>
          <small className="tb-team-sub">{whoseTeam(t)}</small>
        </button>
      ))}
      {switcher.busy && (
        <p className="tb-dropdown-why" role="status">
          Switching…
        </p>
      )}
      {switcher.error && (
        <p className="modal-error tb-team-error" role="alert">
          {switcher.error}
        </p>
      )}
    </>
  );
}

// The other teams a caller is in while the one they are looking at is empty, and the click that goes to the first.
export function useSiblingTeams(state: TeamsState | undefined) {
  const switcher = useSwitch(() => undefined);
  if (!state || state.status !== "ready") return null;
  const current = state.teams.find((t) => t.id === state.activeTeamId);
  const others = state.teams.filter((t) => t.id !== state.activeTeamId);
  if (!current || others.length === 0) return null;
  return { current, others, busy: switcher.busy, error: switcher.error, pick: () => void switcher.pick(others[0].id) };
}

export function teamLabel(name: string): string {
  return name.length > 18 ? name.slice(0, 17) + "…" : name;
}

// The desktop chip. Absent until the teams have loaded and there are two or more.
export function TeamChip({
  teams,
  reload,
  open,
  onToggle,
  onSettings,
  onKeyDown,
  plain,
}: {
  teams: Extract<TeamsState, { status: "ready" }>;
  reload: () => void;
  open: boolean;
  onToggle: () => void;
  onSettings: () => void;
  onKeyDown: (e: ReactKeyboardEvent<HTMLElement>) => void;
  // Impersonation: the route is closed, so the name is only shown.
  plain: boolean;
}) {
  const switcher = useSwitch(reload);
  const active = teams.teams.find((t) => t.id === teams.activeTeamId);
  if (teams.teams.length < 2 || !active) return null;
  if (plain) {
    return (
      <span className="tb-team-plain" title={active.name}>
        {teamLabel(active.name)}
      </span>
    );
  }
  return (
    <span className="tb-menu">
      <button
        type="button"
        className="tb-team"
        title={active.name}
        aria-label={"Team: " + active.name + ". Switch team"}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={onToggle}
      >
        <span className="tb-team-label">{teamLabel(active.name)}</span>
        <span aria-hidden="true">▾</span>
      </button>
      {open && (
        <div className="tb-dropdown tb-dropdown-right" role="menu" onKeyDown={onKeyDown}>
          <p className="tb-dropdown-why">Team</p>
          <Radios teams={teams.teams} activeTeamId={teams.activeTeamId} switcher={switcher} />
          <div className="tb-dropdown-sep" role="separator" />
          <button role="menuitem" onClick={onSettings}>
            Team settings
          </button>
        </div>
      )}
    </span>
  );
}

// The phone's version, inside the avatar menu: the team is named even with one, switchable with two or more.
export function TeamMenuSection({
  state,
  reload,
  plain,
}: {
  state: TeamsState;
  reload: () => void;
  plain: boolean;
}) {
  const switcher = useSwitch(reload);
  if (state.status === "off") return null;
  if (state.status === "loading") {
    return (
      <p className="tb-dropdown-why" role="status">
        Loading teams…
      </p>
    );
  }
  if (state.status === "error") {
    return (
      <>
        <p className="tb-dropdown-why">Couldn't load your teams.</p>
        <button role="menuitem" onClick={reload}>
          Try again
        </button>
        <div className="tb-dropdown-sep" role="separator" />
      </>
    );
  }
  const active = state.teams.find((t) => t.id === state.activeTeamId);
  return (
    <>
      <p className="tb-dropdown-why tb-team-line">Team: {active?.name ?? ""}</p>
      {state.teams.length > 1 && !plain && (
        <Radios teams={state.teams} activeTeamId={state.activeTeamId} switcher={switcher} />
      )}
      <div className="tb-dropdown-sep" role="separator" />
    </>
  );
}
