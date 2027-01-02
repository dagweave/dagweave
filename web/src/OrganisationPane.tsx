"use client";

// Team settings > Organisation, for the active team: the organisation it is in and
// the teams in it, the invitations waiting for it, and the actions its owner or an
// organisation admin may take.
import { useCallback, useEffect, useRef, useState } from "react";
import { api, ApiError } from "./api";
import { routePath } from "./route";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";
import { useLeaveGuard } from "./settingsGuard";
import { MachineSignInLimit, RedirectAddresses, SsoStepHead, SsoTestResult, changeSignOn, requireSignOn, useSsoTest } from "./ssoSteps";
import type { OrganisationState, SSOConnection, Team } from "./types";

type Props = {
  team: Team;
  // The team list carries each team's organisation, so it is reloaded after a change.
  onChanged: () => void;
  instanceAdmin: boolean;
};

export function OrganisationPane({ team, onChanged, instanceAdmin }: Props) {
  const [state, setState] = useState<OrganisationState | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [name, setName] = useState("");
  const [inviteId, setInviteId] = useState("");
  const [notice, setNotice] = useState<string | null>(null);
  const owner = team.role === "owner";
  const [ssoUnsaved, setSsoUnsaved] = useState(false);
  // One guard for the pane: a second would clear this one's message.
  useLeaveGuard(name.trim() || inviteId.trim() || ssoUnsaved ? "A form on this pane has changes that are not saved." : null);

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
          {!org.admin && (
            <p className="modal-hint">
              {org.ssoRequired ? `${org.name} requires single sign-on.` : `${org.name} doesn't require single sign-on.`}
            </p>
          )}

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

          {/* The routes act for the active team, so nothing is shown while the answer is still another team's. */}
          {org.admin && state?.teamId === team.id && (
            <OrganisationSignOn key={org.id} id={org.id} name={org.name} onChanged={load} onUnsaved={setSsoUnsaved} instanceAdmin={instanceAdmin} />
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
                  {o.name} has invited {team.name}. Once it joins, admins of {o.name} can set how people on the team sign
                  in.{o.ssoRequired ? ` ${o.name} already requires single sign-on.` : ""}{" "}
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

type SignOnProps = {
  id: string;
  name: string;
  // Whether single sign-on is required is also shown outside these steps.
  onChanged: () => void;
  onUnsaved: (unsaved: boolean) => void;
};

// The organisation's single sign-on, for its admins: the steps a team has, without the group
// mapping, which stays each team's own.
function OrganisationSignOn({ id, name, onChanged, onUnsaved, instanceAdmin }: SignOnProps & { instanceAdmin: boolean }) {
  const [sso, setSso] = useState<SSOConnection | null>(null);
  // The provider picked here and not yet saved, "" for none.
  const [picked, setPicked] = useState("");
  const [domain, setDomain] = useState("");
  const [subject, setSubject] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [confirming, setConfirming] = useState<Confirmation | null>(null);
  const shown = useRef<SSOConnection | null>(null);
  // Moves when a write starts and ends, so a load that overlapped one is dropped.
  const writes = useRef(0);

  // A field takes the new value only if it still holds the old one, so what was typed stays.
  const apply = useCallback((got: SSOConnection) => {
    const was = shown.current;
    shown.current = got;
    setSso(got);
    setDomain((typed) => (typed === (was?.domain ?? "") ? got.domain : typed));
    setSubject((typed) => (typed === (was?.adminSubject ?? "") ? got.adminSubject : typed));
  }, []);

  const load = useCallback(async () => {
    const at = writes.current;
    try {
      const got = await api.getOrganisationSSO();
      if (at !== writes.current) return;
      apply(got);
      setLoadError(null);
    } catch (e) {
      // The routes are only there when the server has a provider.
      if (e instanceof ApiError && e.status === 404) setLoadError("Single sign-on isn't set up on this server.");
      else setLoadError(e instanceof Error ? e.message : String(e));
    }
  }, [apply]);

  // The test sign-in's popup closes itself, so this refetches when the window gets focus back.
  useEffect(() => {
    void load();
    const onFocus = () => void load();
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [load]);

  const test = useSsoTest(`@organisation:${id}`, load);

  const providers = sso?.providers ?? [];
  const saved = sso?.domain ? sso.provider || "google" : providers[0]?.id ?? "google";
  const provider = picked || saved;
  const github = provider === "github";
  const oidc = provider === "oidc" || provider === "saml" || github;
  const view = providers.find((p) => p.id === provider);
  const providerName = oidc ? view?.name ?? "your identity provider" : "Google";

  const unsaved =
    !!sso && (domain.trim() !== sso.domain || subject.trim() !== sso.adminSubject || provider !== saved);
  useEffect(() => {
    onUnsaved(unsaved);
    return () => onUnsaved(false);
  }, [unsaved, onUnsaved]);

  async function write(run: () => Promise<SSOConnection>, then?: (got: SSOConnection) => void) {
    writes.current++;
    setBusy(true);
    let failed = false;
    try {
      const got = await run();
      apply(got);
      then?.(got);
      setError(null);
    } catch (e) {
      failed = true;
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      writes.current++;
      setBusy(false);
    }
    // A refusal can come with the change made: requiring stays on when signing people out fails.
    if (failed) await load();
    onChanged();
  }

  function remove() {
    if (!sso) return;
    setConfirming({
      title: `Remove ${providerName} sign-in for ${sso.domain}?`,
      body: `Each team in ${name} goes back to its own sign-in settings. Mapped groups stay with their teams.`,
      action: "Remove",
      run: () =>
        write(
          async () => {
            await api.removeOrganisationSSO();
            return api.getOrganisationSSO();
          },
          () => {
            setPicked("");
            setDomain("");
            setSubject("");
          },
        ),
    });
  }

  return (
    <section data-testid="organisation-sso" aria-label="Organisation single sign-on">
      <h5>Single sign-on for every team</h5>
      {loadError && <p className="modal-error">{loadError}</p>}
      {sso && providers.length === 0 && (
        <p className="modal-hint">
          Single sign-on isn&apos;t set up on this server.{" "}
          {instanceAdmin && <a href={routePath({ page: "settings", pane: "setup" })}>Set it up in Setup</a>}
        </p>
      )}
      {sso && providers.length > 0 && (
        <>
          <p className="modal-hint">
            While required, this is the only sign-on used for the teams in {name}. A team&apos;s own connection is kept and
            set aside. Each team maps provider groups in its own Sign-in pane.
          </p>
          {error && <p className="modal-error">{error}</p>}
          <ol className="sso-steps">
            <li className={sso.domain ? "sso-step done" : "sso-step"}>
              <SsoStepHead n={1} done={!!sso.domain}>
                {github ? "Enter the name of your GitHub organisation." : oidc ? "Enter the email domain your people sign in from." : "Enter your Workspace domain."}
              </SsoStepHead>
              {providers.length > 1 && (
                <label className="notif-toggle">
                  Sign in with
                  <select
                    className="team-role-select"
                    aria-label="Organisation sign-in provider"
                    value={provider}
                    onChange={(e) => setPicked(e.target.value)}
                  >
                    {providers.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name}
                      </option>
                    ))}
                  </select>
                </label>
              )}
              {oidc && view?.issuer && (
                <p className="sso-step-note">{provider === "saml" ? "Identity provider" : "Issuer"}: {view.issuer}</p>
              )}
              {sso.domain && provider !== saved && (
                <p className="sso-step-warn">Saving with another provider clears the proof and stops requiring it.</p>
              )}
              <form
                className="team-form"
                onSubmit={(e) => {
                  e.preventDefault();
                  const save = () =>
                    write(
                      () => api.saveOrganisationSSO(domain, "", provider),
                      (got) => {
                        setPicked("");
                        setDomain(got.domain);
                      },
                    );
                  const ask = changeSignOn(sso, domain, provider, providerName, save);
                  if (ask) setConfirming(ask);
                  else void save();
                }}
              >
                <input
                  className="team-form-grow"
                  type="text"
                  aria-label={github ? "GitHub organisation" : oidc ? "Email domain" : "Workspace domain"}
                  placeholder={github ? "acme" : "acme.co.uk"}
                  value={domain}
                  onChange={(e) => setDomain(e.target.value)}
                />
                <button type="submit" className="primary" disabled={busy || !domain.trim()}>
                  Save domain
                </button>
              </form>
              <RedirectAddresses provider={view} />
            </li>

            {!oidc && (
              <li className={sso.adminSubject ? "sso-step done" : "sso-step"}>
                <SsoStepHead n={2} done={!!sso.adminSubject}>
                  Enter an admin in that domain. Dagweave reads your groups as that admin.
                </SsoStepHead>
                <form
                  className="team-form"
                  onSubmit={(e) => {
                    e.preventDefault();
                    void write(
                      () => api.saveOrganisationSSO(sso.domain, subject, provider),
                      (got) => setSubject(got.adminSubject),
                    );
                  }}
                >
                  <input
                    className="team-form-grow"
                    type="email"
                    aria-label="Directory admin"
                    placeholder={sso.domain ? `admin@${sso.domain}` : "admin@acme.co.uk"}
                    value={subject}
                    disabled={!sso.domain}
                    onChange={(e) => setSubject(e.target.value)}
                  />
                  <button type="submit" className="primary" disabled={busy || !sso.domain || !subject.trim()}>
                    Save admin
                  </button>
                </form>
                {sso.domain && !sso.adminSubject && <p className="sso-step-warn">Until you do, nothing is read from Google.</p>}
              </li>
            )}

            <li className={sso.verified ? "sso-step done" : "sso-step"}>
              <SsoStepHead n={oidc ? 2 : 3} done={sso.verified}>
                {sso.domain
                  ? `Sign in with your ${sso.domain} ${providerName} account to prove you own it.`
                  : `Sign in with your ${providerName} account to prove you own it.`}
              </SsoStepHead>
              <div className="team-form">
                <button
                  type="button"
                  className={sso.verified ? undefined : "primary"}
                  disabled={!sso.domain}
                  onClick={() => test.start(`${api.base}/api/organisation/sso/verify`)}
                >
                  Test with {providerName}
                </button>
              </div>
              <SsoTestResult test={test} name={providerName} />
              {sso.domain && <p className="sso-step-note">{sso.verified ? `Verified as ${sso.domain}.` : "Not verified yet."}</p>}
              {oidc && sso.verified && (
                <p className="sso-step-note">
                  {sso.testGroups?.length
                    ? `That sign-in carried these groups: ${sso.testGroups.join(", ")}.`
                    : "That sign-in carried no groups, so no team could add anybody by group."}
                </p>
              )}
            </li>

            <li className={sso.enforced ? "sso-step done" : "sso-step"}>
              <SsoStepHead n={oidc ? 3 : 4} done={sso.enforced}>
                Make {providerName} the only way in.
              </SsoStepHead>
              <label className="notif-toggle">
                <input
                  type="checkbox"
                  checked={sso.enforced}
                  disabled={busy || !sso.verified}
                  onChange={(e) => {
                    const on = e.target.checked;
                    const set = () => write(() => api.setOrganisationSSOEnforced(on));
                    if (on) setConfirming(requireSignOn(providerName, sso.domain, { org: name }, github, set));
                    else void set();
                  }}
                />
                Require {providerName} sign-in for every team in {name}
              </label>
              <MachineSignInLimit
                days={sso.machineSignInDays}
                disabled={busy || !sso.domain}
                onChange={(days) => void write(() => api.setOrganisationSSOMachineSignIn(days))}
              />
              <p className="sso-step-warn">
                {github
                  ? `Everyone placed on these teams by the ${sso.domain} GitHub organisation can then sign in only through it.`
                  : `Passwords and GitHub stop working for anyone on these teams with an @${sso.domain} address.`}{" "}
                Everyone else signs in as before. Turning it on signs those people out, except you.
              </p>
            </li>
          </ol>
          {sso.domain && (
            <div className="team-form-foot">
              <button type="button" className="team-danger" disabled={busy} onClick={remove}>
                Remove {providerName} sign-in
              </button>
            </div>
          )}
        </>
      )}
      {confirming && <ConfirmDialog confirmation={confirming} onClose={() => setConfirming(null)} />}
    </section>
  );
}
