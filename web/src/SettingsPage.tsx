"use client";

import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { AuthUser } from "./api";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";
import { LeaveGuardContext } from "./settingsGuard";
import { routePath } from "./route";
import { TEAM_SECTIONS, type TeamSection } from "./TeamSettingsModal";
import { useCan } from "./useCan";

// One page with a list of panes on the left. Each pane is what a dialog used to be; the page owns
// the list, who sees which entry, and the question before a pane that holds something is left.

type Entry = { id: string; label: string; count?: number };
type Group = { title: string; entries: Entry[] };

// What a pane needs from the signed-in user. Auth off has no user, so the account panes are not offered.
const STATIC_PANES: { id: string; label: string; group: string; needs: "none" | "user" | "superadmin" | "instanceAdmin" | "teamAdmin" }[] = [
  { id: "clusters", label: "Clusters", group: "Workspace", needs: "none" },
  { id: "clusters/live", label: "Live objects", group: "Workspace", needs: "none" },
  { id: "git", label: "Git", group: "Workspace", needs: "none" },
  { id: "security", label: "Security", group: "Account", needs: "user" },
  { id: "tokens", label: "API tokens", group: "Account", needs: "user" },
  { id: "audit", label: "Audit log", group: "Account", needs: "teamAdmin" },
  { id: "admin", label: "Admin stats", group: "Instance", needs: "superadmin" },
  { id: "setup", label: "Setup", group: "Instance", needs: "instanceAdmin" },
];

// What a pane that failed to render calls itself.
export const PANE_TITLES: Record<string, string> = Object.fromEntries(STATIC_PANES.map((p) => [p.id, p.label]));

const NEEDS_WORDS = {
  user: "You need to be signed in for this. Sign in, or ask an admin to turn sign-in on.",
  superadmin: "You need to be an instance administrator for this. Ask an admin.",
  instanceAdmin: "You need to be an instance administrator for this. Ask an admin.",
  teamAdmin: "Only owners and admins can read the audit log. Ask an admin of this team.",
};

// The team panes lead the list, in the order a team lead looks for them.
const TEAM_FIRST = ["team", "people", "notifications"];

export function SettingsPage({
  pane,
  user,
  onPane,
  onBack,
  hasOpenWorkflow,
  renderTeam,
  renderPane,
}: {
  pane?: string;
  user: AuthUser | null;
  onPane: (pane: string, replace?: boolean) => void;
  onBack: () => void;
  hasOpenWorkflow: boolean;
  // The team panes are one component, which tells the page which of them this team offers.
  renderTeam: (pane: string | undefined, onSections: (s: TeamSection[], teamsRead: boolean) => void) => ReactNode;
  // go moves to another pane, asking first when this one holds unsaved input.
  renderPane: (id: string, go: (id: string) => void) => ReactNode;
}) {
  const [teamSections, setTeamSections] = useState<TeamSection[]>([]);
  const [teamsRead, setTeamsRead] = useState(false);
  const onSections = useCallback((s: TeamSection[], read: boolean) => {
    setTeamSections(s);
    setTeamsRead(read);
  }, []);
  const [guard, setGuard] = useState<string | null>(null);
  const [asking, setAsking] = useState<Confirmation | null>(null);

  const caps = useCan();
  // The audit log is the team managers'. Hidden until the capability read answers; a failed read shows it, and the server decides.
  const has = (needs: string) =>
    needs === "none" ||
    (needs === "teamAdmin" && !!user && caps.status !== "loading" && (caps.status === "failed" || caps.can.manage)) ||
    (needs === "user" && !!user) || (needs === "superadmin" && !!user?.isSuperadmin) || (needs === "instanceAdmin" && !!user?.isInstanceAdmin);

  const teamEntries = useMemo(() => {
    const rank = (id: string) => (TEAM_FIRST.includes(id) ? TEAM_FIRST.indexOf(id) : TEAM_FIRST.length);
    return [...teamSections].sort((a, b) => rank(a.id) - rank(b.id));
  }, [teamSections]);

  const groups: Group[] = [];
  if (user && teamEntries.length > 0) groups.push({ title: "Team", entries: teamEntries });
  for (const title of ["Workspace", "Account", "Instance"]) {
    const entries = STATIC_PANES.filter((p) => p.group === title && has(p.needs)).map(({ id, label }) => ({ id, label }));
    if (entries.length > 0) groups.push({ title, entries });
  }
  const visible = groups.flatMap((g) => g.entries);

  const staticPane = STATIC_PANES.find((p) => p.id === pane);
  // Neither a pane of this page nor any team pane, offered here or not.
  const unknown = pane !== undefined && !staticPane && !(TEAM_SECTIONS as readonly string[]).includes(pane);
  // The link out of the unknown page needs the team panes, so it waits for them.
  const waiting =
    (staticPane?.needs === "teamAdmin" && !!user && caps.status === "loading") || (unknown && !teamsRead);
  const denied = staticPane && !waiting && !has(staticPane.needs) ? staticPane : null;
  // The audit log's denied pane points at People, where an admin is found.
  const landing = (denied?.needs === "teamAdmin" && visible.find((e) => e.id === "people")) || visible[0];
  // A team pane, or none: signed in, /settings opens on People; with no team to have people, on Clusters.
  // With auth off a team pane named in the URL still opens: it has nothing to show, but says so.
  const teamActive = (!!user || pane !== undefined) && !staticPane && !unknown;
  const clustersLanding = !user && pane === undefined;
  const requested = pane ?? "people";
  const active = unknown
    ? pane
    : staticPane
    ? staticPane.id
    : clustersLanding
      ? "clusters"
      : teamEntries.length === 0 || teamEntries.some((e) => e.id === requested)
        ? requested
        : "people";

  // /settings and /resources are not panes of their own: the address bar names the pane that shows.
  useEffect(() => {
    const path = window.location.pathname.replace(/\/+$/, "");
    if (pane === undefined || path === "/resources") onPane(active, true);
    // Runs on arrival only; after that the URL always names a pane.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pane]);

  const go = useCallback(
    (id: string) => {
      if (id === pane) return;
      if (guard) {
        setAsking({
          title: "Leave this pane?",
          body: guard,
          action: "Leave",
          dismiss: "Stay",
          run: async () => onPane(id),
        });
        return;
      }
      onPane(id);
    },
    [pane, guard, onPane],
  );

  // On a phone the list is a strip that scrolls sideways: bring the open pane's tab into view,
  // and mark which edge has more tabs past it so the CSS can fade that edge.
  const stripRef = useRef<HTMLElement>(null);
  // The tabs a pane list gains once the team loads move the open one, so they re-centre it too.
  const tabs = groups.flatMap((g) => g.entries.map((e) => e.id)).join(",");
  useEffect(() => {
    const strip = stripRef.current;
    if (!strip) return;
    const mark = () => {
      const left = strip.scrollLeft > 1;
      const right = strip.scrollLeft + strip.clientWidth < strip.scrollWidth - 1;
      strip.dataset.more = left && right ? "both" : left ? "left" : right ? "right" : "none";
    };
    strip.querySelector('[aria-current="page"]')?.scrollIntoView({ inline: "center", block: "nearest" });
    mark();
    strip.addEventListener("scroll", mark, { passive: true });
    window.addEventListener("resize", mark);
    return () => {
      strip.removeEventListener("scroll", mark);
      window.removeEventListener("resize", mark);
    };
  }, [active, tabs]);

  return (
    <LeaveGuardContext.Provider value={setGuard}>
      <div className="settings-page" id="main-content" tabIndex={-1}>
        <nav className="settings-list" aria-label="Settings" ref={stripRef}>
          <h1 className="settings-title">Settings</h1>
          {groups.map((g) => (
            <div key={g.title} className="settings-group" role="group" aria-label={g.title}>
              <div className="settings-group-title">{g.title}</div>
              {g.entries.map((e) => (
                <a
                  key={e.id}
                  className={e.id === active ? "settings-item active" : "settings-item"}
                  href={routePath({ page: "settings", pane: e.id })}
                  aria-current={e.id === active ? "page" : undefined}
                  onClick={(ev) => {
                    if (ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.button !== 0) return;
                    ev.preventDefault();
                    go(e.id);
                  }}
                >
                  <span className="settings-item-label">{e.label}</span>
                  {e.count !== undefined && <span className="team-nav-count" aria-hidden="true">{e.count}</span>}
                </a>
              ))}
            </div>
          ))}
          <button type="button" className="settings-back" onClick={onBack}>
            {hasOpenWorkflow ? "Back to the editor" : "Back to Workflows"}
          </button>
        </nav>
        <main className="settings-main">
          {(user || (pane !== undefined && !staticPane)) && (
            <div className="settings-team" hidden={!teamActive}>
              {renderTeam(pane, onSections)}
            </div>
          )}
          {denied && (
            <div className="settings-denied" role="status">
              <h2>{denied.label}</h2>
              <p>{NEEDS_WORDS[denied.needs as keyof typeof NEEDS_WORDS]}</p>
              {landing && (
                <a
                  href={routePath({ page: "settings", pane: landing.id })}
                  onClick={(ev) => {
                    ev.preventDefault();
                    onPane(landing.id);
                  }}
                >
                  Go to {landing.label}
                </a>
              )}
            </div>
          )}
          {unknown && !waiting && (
            <div className="settings-denied" role="status">
              <h2>Page not found</h2>
              <p>There is no settings page called {pane}.</p>
              {visible[0] && (
                <a
                  href={routePath({ page: "settings", pane: visible[0].id })}
                  onClick={(ev) => {
                    ev.preventDefault();
                    onPane(visible[0].id);
                  }}
                >
                  Go to {visible[0].label}
                </a>
              )}
            </div>
          )}
          {waiting && (
            <p className="settings-loading" role="status">
              Loading…
            </p>
          )}
          {!denied && !waiting && !unknown && !teamActive && renderPane(active, go)}
        </main>
      </div>
      {asking && <ConfirmDialog confirmation={asking} onClose={() => setAsking(null)} />}
    </LeaveGuardContext.Provider>
  );
}
