"use client";

import { useEffect, useRef, useState } from "react";
import { api, type AdminStats, type AdminTeam, type LetInResult } from "./api";
import { usePane } from "./useDialog";
import { useLeaveGuard } from "./settingsGuard";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";

type Props = {
  // The team to open straight away.
  openTeamId?: string;
};

// Read-only superadmin stats dashboard. Renders the single cross-team summary
// from GET /api/admin/stats: headline tiles, a signups-over-time sparkline, and a
// capped per-team workflow/run leaderboard. The server enforces the superadmin
// gate; this modal is only mounted for a superadmin, and a lost session surfaces
// as a plain error.
export function AdminModal({ openTeamId }: Props) {
  const dialog = usePane();
  const [stats, setStats] = useState<AdminStats | null>(null);
  const [error, setError] = useState<string | null>(null);
  const errorRef = useRef<HTMLParagraphElement>(null);
  useEffect(() => {
    if (error) errorRef.current?.focus();
  }, [error]);

  // The address the let-in form holds.
  const [letInEmail, setLetInEmail] = useState("");

  // Impersonation controls. A superadmin picks a target (by user or team id; a
  // personal team's id equals its owner's user id, so the leaderboard "Impersonate"
  // buttons fill this in) and supplies a fresh MFA code, which the server requires
  // to begin the read-mostly, audited session.
  const [targetId, setTargetId] = useState("");
  const [mfaCode, setMfaCode] = useState("");
  const [impBusy, setImpBusy] = useState(false);
  const [impError, setImpError] = useState<string | null>(null);
  const mfaInput = useRef<HTMLInputElement>(null);
  useLeaveGuard(letInEmail.trim() || mfaCode.trim() ? "A form on this pane has text that is not submitted." : null);

  function pickTarget(id: string) {
    setTargetId(id);
    mfaInput.current?.scrollIntoView({ block: "center" });
    mfaInput.current?.focus();
  }

  // Both proofs land the same way, so the only difference is which one is sent.
  async function startImpersonation(withPasskey: boolean) {
    setImpBusy(true);
    setImpError(null);
    try {
      if (withPasskey) {
        await api.startImpersonationWithPasskey(targetId.trim());
      } else {
        await api.startImpersonation(targetId.trim(), mfaCode.trim());
      }
      window.location.reload();
    } catch (e) {
      setImpError(e instanceof Error ? e.message : String(e));
      setImpBusy(false);
    }
  }

  useEffect(() => {
    let live = true;
    api
      .adminStats()
      .then((s) => live && setStats(s))
      .catch((e) => live && setError(e instanceof Error ? e.message : String(e)));
    return () => {
      live = false;
    };
  }, []);

  return (
    <div className="settings-pane">
      <div
        className="modal code"
        role="region"
        aria-label="Admin"
        tabIndex={-1}
        ref={dialog.panel}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="code-header">
          <h2>Admin · signups and usage</h2>
          <div className="code-actions">
          </div>
        </div>

        {error && (
          <p className="modal-error" role="alert" tabIndex={-1} ref={errorRef}>
            {error}
          </p>
        )}

        <div className="admin-body">
          <TeamsSection openTeamId={openTeamId} onImpersonate={pickTarget} />
          <LetInSection email={letInEmail} onEmail={setLetInEmail} />
        </div>

        {!stats && !error && <p className="modal-hint">Loading stats…</p>}

        {stats && (
          <div className="admin-body">
            <div className="exec-stats">
              <Stat label="Teams" value={fmt(stats.totalTeams)} />
              <Stat label="Users" value={fmt(stats.totalUsers)} />
              <Stat label="Workflows" value={fmt(stats.totalWorkflows)} />
              <Stat label="Runs" value={fmt(stats.totalRuns)} />
              <Stat label="Clusters enrolled" value={fmt(stats.connectorsEnrolled)} />
              <Stat label="Clusters online now" value={fmt(stats.connectorsLive)} />
              <Stat
                label={`Runs in the last ${stats.recentRunDays} days`}
                value={fmt(stats.recentRuns)}
              />
              <div className="exec-spark-cell">
                <span className="exec-stat-label">Signups over time</span>
                <SignupSparkline signups={stats.signups} />
              </div>
            </div>

            <TeamTable teams={stats.topTeams} cap={stats.topTeamsCap} onPick={pickTarget} />

            <UnattributedLogs tenants={stats.unattributedLogTenants} />

            <section className="admin-section">
              <h3>Impersonate a user</h3>
              <p className="modal-hint">
                See the app as a user does. Sessions are read-only, audited and last 30
                minutes. Start one with a fresh authenticator code or a passkey.
              </p>
              {targetId.trim() && (
                <p className="modal-hint" data-testid="impersonation-target">
                  You&apos;ll act as{" "}
                  <strong>
                    {stats.topTeams.find((t) => t.teamId === targetId.trim())?.name ||
                      targetId.trim()}
                  </strong>{" "}
                  for 30 minutes, read-only. Everything you do is audited.
                </p>
              )}
              <div className="admin-imp-form">
                <input
                  type="text"
                  placeholder="Target user / team id"
                  value={targetId}
                  onChange={(e) => setTargetId(e.target.value)}
                  aria-label="Target user id"
                />
                <input
                  type="text"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  ref={mfaInput}
                  placeholder="Your 2FA code"
                  value={mfaCode}
                  onChange={(e) => setMfaCode(e.target.value)}
                  aria-label="Your two-factor code"
                />
                <button
                  type="button"
                  onClick={() => startImpersonation(false)}
                  disabled={impBusy || !targetId.trim() || !mfaCode.trim()}
                >
                  {impBusy ? "Starting…" : "Start impersonation"}
                </button>
                {/* A passkey has no code to type, so this one is gated on the target alone. */}
                <button
                  type="button"
                  onClick={() => startImpersonation(true)}
                  disabled={impBusy || !targetId.trim()}
                >
                  {impBusy ? "Starting…" : "Use a passkey"}
                </button>
              </div>
              {impError && <p className="modal-error">{impError}</p>}
            </section>
          </div>
        )}
      </div>
    </div>
  );
}

function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

// Finding a team and acting on it. Search is by name or id, or by a member's
// whole address, since nothing lists users by part of one.
function TeamsSection({
  openTeamId,
  onImpersonate,
}: {
  openTeamId?: string;
  onImpersonate: (userId: string) => void;
}) {
  const [query, setQuery] = useState("");
  const [found, setFound] = useState<AdminTeam[] | null>(null);
  const [open, setOpen] = useState<AdminTeam | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!openTeamId) return;
    let live = true;
    api
      .adminTeam(openTeamId)
      .then((t) => live && setOpen(t))
      .catch((e) => live && setError(message(e)));
    return () => {
      live = false;
    };
  }, [openTeamId]);

  async function find(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const { teams } = await api.adminFindTeams(query.trim());
      setFound(teams);
      setOpen(teams.length === 1 ? teams[0] : null);
    } catch (err) {
      setError(message(err));
    } finally {
      setBusy(false);
    }
  }

  function changed(t: AdminTeam) {
    setOpen(t);
    setFound((f) => f && f.map((x) => (x.id === t.id ? t : x)));
  }

  return (
    <section className="admin-section">
      <h3>Teams</h3>
      <form className="admin-imp-form" onSubmit={find}>
        <input
          type="search"
          placeholder="Team name or id, or a member's email address"
          aria-label="Find a team"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <button type="submit" disabled={busy || !query.trim()}>
          {busy ? "Finding…" : "Find"}
        </button>
      </form>
      {error && <p className="modal-error">{error}</p>}
      {found && found.length === 0 && <p className="modal-hint">No team matches that.</p>}
      {found && found.length > 1 && (
        <table className="admin-table">
          <thead>
            <tr>
              <th>Team</th>
              <th>Members</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            {found.map((t) => (
              <tr key={t.id}>
                <td title={t.id}>
                  {t.name}
                  {t.personal && <span className="admin-badge"> personal</span>}
                </td>
                <td>{t.members.map((m) => m.email || m.userId).join(", ")}</td>
                <td className="num">
                  <button type="button" className="admin-imp-pick" onClick={() => setOpen(t)}>
                    Open
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {open && <TeamDetail key={open.id} team={open} onChanged={changed} onImpersonate={onImpersonate} />}
    </section>
  );
}

function TeamDetail({
  team,
  onChanged,
  onImpersonate,
}: {
  team: AdminTeam;
  onChanged: (t: AdminTeam) => void;
  onImpersonate: (userId: string) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [runId, setRunId] = useState("");
  const [confirming, setConfirming] = useState<Confirmation | null>(null);

  // Every emergency action lands the same way: say what happened, or why not.
  async function act(what: () => Promise<string>) {
    setBusy(true);
    setError(null);
    setDone(null);
    try {
      setDone(await what());
    } catch (err) {
      setError(message(err));
    } finally {
      setBusy(false);
    }
  }

  function removeSSO() {
    setConfirming({
      title: `Remove ${team.sso?.providerName} sign-in from ${team.name}?`,
      body: managed
        ? `${team.sso?.domain} stops being this team's. ${org?.name}'s sign-on stays required. It's in their audit log.`
        : `${team.sso?.domain} stops being theirs and everyone on the team signs in with a password or GitHub again. It's in their audit log.`,
      action: "Remove SSO",
      run: () =>
        act(async () => {
          await api.adminRemoveSSO(team.id);
          onChanged({ ...team, sso: undefined });
          return managed
            ? `${team.name}'s own sign-in is removed.`
            : `${team.name} signs in with passwords again. Let them know.`;
        }),
    });
  }

  function endRun() {
    const id = runId.trim();
    setConfirming({
      title: `End run ${id}?`,
      body: "Only for a run the cluster has stopped reporting on. It is marked failed, the failure alert goes out, and its slot comes back.",
      action: "End run",
      run: () =>
        act(async () => {
          const res = await api.adminEndRun(team.id, id);
          setRunId("");
          return `Run ${res.runId} is ${res.phase.toLowerCase()} now.`;
        }),
    });
  }

  const org = team.organisation;
  // While this is set the team's own connection is kept and not used.
  const managed = !!org?.sso?.enforced;

  function removeOrganisationSSO() {
    if (!org?.sso) return;
    setConfirming({
      title: `Remove ${org.sso.providerName} single sign-on from the organisation ${org.name}?`,
      body: `${org.sso.domain} stops being theirs, and every team in ${org.name} goes back to its own sign-in. It's in their audit logs.`,
      action: "Remove SSO",
      run: () =>
        act(async () => {
          await api.adminRemoveOrganisationSSO(org.id);
          onChanged({ ...team, organisation: { id: org.id, name: org.name } });
          return `${org.name} has no single sign-on of its own now. Let them know.`;
        }),
    });
  }

  return (
    <div className="admin-team" aria-label={`Team ${team.name}`} role="group">
      <h4>
        {team.name}
        {team.personal && <span className="admin-badge"> personal</span>}
      </h4>
      <p className="modal-hint">Team id {team.id}.</p>
      {done && <p className="modal-hint admin-team-done">{done}</p>}
      {error && <p className="modal-error">{error}</p>}
      <table className="admin-table">
        <thead>
          <tr>
            <th>Member</th>
            <th>Role</th>
            <th></th>
          </tr>
        </thead>
        <tbody>
          {team.members.map((m) => (
            <tr key={m.userId}>
              <td title={m.userId}>{m.email || m.userId}</td>
              <td>{m.role}</td>
              <td className="num">
                <button type="button" className="admin-imp-pick" onClick={() => onImpersonate(m.userId)}>
                  Impersonate
                </button>
              </td>
            </tr>
          ))}
        </tbody>
      </table>

      {team.sso && (
        <p className="modal-hint">
          {managed
            ? `Its own sign-in for ${team.sso.domain} is set aside while ${org?.name} requires its own.`
            : `Signs in with ${team.sso.providerName} for ${team.sso.domain}${team.sso.enforced ? ", and nothing else works" : ""}.`}{" "}
          <button type="button" className="danger" disabled={busy} onClick={removeSSO}>
            Remove SSO
          </button>
        </p>
      )}

      {org?.sso && (
        <p className="modal-hint">
          Its organisation {org.name} has {org.sso.providerName} single sign-on for {org.sso.domain}
          {org.sso.enforced ? ", required of every team in it" : ", not required"}.{" "}
          <button type="button" className="danger" disabled={busy} onClick={removeOrganisationSSO}>
            Remove organisation SSO
          </button>
        </p>
      )}

      <form
        className="admin-imp-form"
        onSubmit={(e) => {
          e.preventDefault();
          endRun();
        }}
      >
        <input
          type="text"
          placeholder="Run id the cluster stopped reporting on"
          aria-label="Run to end"
          value={runId}
          onChange={(e) => setRunId(e.target.value)}
        />
        <button type="submit" className="danger" disabled={busy || !runId.trim()}>
          End run
        </button>
      </form>

      {confirming && <ConfirmDialog confirmation={confirming} onClose={() => setConfirming(null)} />}
    </div>
  );
}

// The other half of closed signup: an account, and a link that signs it in once.
function LetInSection({ email, onEmail }: { email: string; onEmail: (email: string) => void }) {
  const [teamName, setTeamName] = useState("");
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState<LetInResult | null>(null);
  const [error, setError] = useState<string | null>(null);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(null);
    setDone(null);
    try {
      setDone(await api.letIn(email.trim(), teamName.trim()));
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="admin-section">
      <h3>Let someone in</h3>
      <p className="modal-hint">
        Creates their account and first team, then emails a one-time
        sign-in link. A blank team name uses their email address. Running this again before they
        sign in sends a new link.
      </p>
      <form className="admin-imp-form" onSubmit={submit}>
        <input
          type="email"
          placeholder="Email address"
          aria-label="Email address to let in"
          required
          value={email}
          onChange={(e) => onEmail(e.target.value)}
        />
        <input
          type="text"
          placeholder="Team name (optional)"
          aria-label="Team name"
          value={teamName}
          onChange={(e) => setTeamName(e.target.value)}
        />
        <button type="submit" disabled={busy || !email.trim()}>
          {busy ? "Letting in…" : "Let in"}
        </button>
      </form>
      {done && (
        <p className="modal-hint admin-let-in-done">
          {done.created ? "Made an account" : "Their account was already waiting"} for {done.email}, in the team {done.teamName}. The sign-in link is on its way.
        </p>
      )}
      {error && <p className="modal-error">{error}</p>}
    </section>
  );
}

type TeamRow = AdminStats["topTeams"][number];

// The per-team table.
//
// The rows are the top N by activity, chosen server-side, so sorting by logs here
// reorders that set and does not find the biggest loggers on the instance. The
// heading says so.
//
// A team with no meter reading shows an em dash and not a zero, since the two make
// different claims.
function TeamTable({
  teams,
  cap,
  onPick,
}: {
  teams: TeamRow[];
  cap: number;
  onPick: (id: string) => void;
}) {
  const [byLogs, setByLogs] = useState(false);
  const rows = byLogs
    ? [...teams].sort((a, b) => (b.logBytes ?? -1) - (a.logBytes ?? -1))
    : teams;

  return (
    <section className="admin-section">
      <h3>
        Top teams by activity
        {teams.length >= cap && <span className="admin-cap"> (top {cap})</span>}
      </h3>
      {teams.length === 0 ? (
        <p className="modal-hint">No activity yet.</p>
      ) : (
        <table className="admin-table">
          <thead>
            <tr>
              <th>Team</th>
              <th className="num">Workflows</th>
              <th className="num">Runs</th>
              <th className="num">
                <button
                  type="button"
                  className="admin-sort"
                  onClick={() => setByLogs((v) => !v)}
                  aria-pressed={byLogs}
                  title="Sort the most active teams by log volume"
                >
                  Logs this month{byLogs ? " ↓" : ""}
                </button>
              </th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            {rows.map((t) => (
              <tr key={t.teamId}>
                <td title={t.teamId}>
                  {t.name || t.teamId}
                  {t.personal && <span className="admin-badge"> personal</span>}
                </td>
                <td className="num">{fmt(t.workflows)}</td>
                <td className="num">{fmt(t.runs)}</td>
                <td className="num">
                  {t.logBytes === null ? "—" : bytes(t.logBytes)}
                </td>
                <td className="num">
                  {t.personal && (
                    <button
                      type="button"
                      className="admin-imp-pick"
                      onClick={() => onPick(t.teamId)}
                    >
                      Impersonate
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}

// Log ingest Loki took under a tenant id that is not a known team. It cannot
// appear in the table above, which has a row per known team, and usage accounting
// skips it too, so this is the only place it is mentioned. Hidden when there is none.
//
// The tenant string is the diagnosis. "fake" is Loki's default for a push that
// carried no tenant, which means something is shipping logs without dagweave's
// labels. Anything else is usually a team id that has gone away.
function UnattributedLogs({ tenants }: { tenants: AdminStats["unattributedLogTenants"] }) {
  if (tenants.length === 0) return null;
  return (
    <section className="admin-section">
      <h3>Unattributed log ingest</h3>
      <p className="modal-hint">
        Logs Loki took this month that belong to no team. No team&apos;s usage counts them, and they
        use disk until retention clears them. The tenant &quot;fake&quot; is Loki&apos;s
        default: something is sending logs without Dagweave&apos;s labels.
      </p>
      <table className="admin-table">
        <thead>
          <tr>
            <th>Tenant</th>
            <th className="num">Logs this month</th>
          </tr>
        </thead>
        <tbody>
          {tenants.map((t) => (
            <tr key={t.tenant}>
              <td>{t.tenant}</td>
              <td className="num">{bytes(t.bytes)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

// Decimal units, matching what the user's own card shows.
function bytes(n: number): string {
  if (n < 1000) return `${n} B`;
  const units = ["kB", "MB", "GB", "TB", "PB"];
  let v = n / 1000;
  let i = 0;
  while (v >= 1000 && i < units.length - 1) {
    v /= 1000;
    i++;
  }
  return `${v < 100 ? v.toFixed(1) : Math.round(v)} ${units[i]}`;
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="exec-stat">
      <span className="exec-stat-value">{value}</span>
      <span className="exec-stat-label">{label}</span>
    </div>
  );
}

// A minimal bar sparkline of daily signup counts, mirroring ExecutionsModal's
// runs-over-time sparkline (reused CSS classes).
function SignupSparkline({ signups }: { signups: { day: string; count: number }[] }) {
  if (signups.length === 0) {
    return <span className="exec-stat-label">No signups</span>;
  }
  const w = 120;
  const h = 28;
  const gap = 2;
  const bw = Math.max(1, (w - gap * (signups.length - 1)) / signups.length);
  const max = Math.max(...signups.map((d) => d.count), 1);
  return (
    <svg
      className="exec-spark"
      width={w}
      height={h}
      viewBox={`0 0 ${w} ${h}`}
      role="img"
      aria-label="signups over time"
    >
      {signups.map((d, i) => {
        const bh = Math.max(1, (d.count / max) * h);
        return (
          <rect
            key={d.day}
            x={i * (bw + gap)}
            y={h - bh}
            width={bw}
            height={bh}
            className="exec-spark-bar"
          />
        );
      })}
    </svg>
  );
}

function fmt(n: number): string {
  return n.toLocaleString("en-US");
}

