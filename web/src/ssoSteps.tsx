import { useCallback, useEffect, useRef, useState } from "react";
import type { Confirmation } from "./ConfirmDialog";
import type { SSOConnection, SSOProvider } from "./types";

// The pieces of the sign-on steps that a team's and an organisation's settings share.
export function SsoStepHead({ n, done, children }: { n: number; done: boolean; children: React.ReactNode }) {
  return (
    <p className="sso-step-head">
      <span className="sso-step-num" aria-hidden="true">
        {done ? "\u2713" : n}
      </span>
      <span className="sr-only">{done ? `Step ${n}, done: ` : `Step ${n}: `}</span>
      {children}
    </p>
  );
}

export function MachineSignInLimit({ days, disabled, onChange }: { days: number; disabled: boolean; onChange: (days: number) => void }) {
  return (
    <>
      <div className="notif-form">
        <label>
          Disconnect machines after
          <select className="team-role-select" value={days} disabled={disabled} onChange={(e) => onChange(Number(e.target.value))}>
            {Array.from({ length: 30 }, (_, i) => (
              <option key={i + 1} value={i + 1}>
                {i === 0 ? "1 day" : `${i + 1} days`}
              </option>
            ))}
            <option value={0}>Never</option>
          </select>
        </label>
      </div>
      <p className="sso-step-note">
        While sign-in is required, a member&apos;s machines stop connecting once they haven&apos;t signed in through
        the provider for that long. Owners are not affected.
      </p>
      {days === 0 && <p className="sso-step-warn">Machines of people disabled in your directory will stay connected.</p>}
    </>
  );
}

// What the admin has to register with the provider, before a test can work.
export function RedirectAddresses({ provider }: { provider?: SSOProvider }) {
  const [copied, setCopied] = useState("");
  const [failed, setFailed] = useState("");
  const copy = async (url: string) => {
    try {
      await navigator.clipboard.writeText(url);
      setCopied(url);
      setFailed("");
    } catch {
      setCopied("");
      setFailed(url);
    }
  };
  if (!provider?.redirects?.length) return null;
  return (
    <div className="sso-redirects">
      <p className="sso-step-note">Redirect addresses to register with {provider.name}:</p>
      <ul>
        {provider.redirects.map((url, i) => {
          const label = provider.id === "saml" ? (i === 0 ? "ACS URL" : "Metadata URL") : "";
          const what = provider.id === "saml" ? (i === 0 ? "ACS URL" : "metadata URL") : `${i === 0 ? "sign-in" : "test"} redirect address`;
          const action = copied === url ? "Copied" : failed === url ? "Couldn't copy" : "Copy";
          return (
            <li key={url}>
              {label && <span className="sso-step-note">{label}</span>}
              <code>{url}</code>
              <button
                type="button"
                aria-label={`${action} ${what}`}
                onClick={() => void copy(url)}
              >
                {action}
              </button>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

// The popup shares this origin, so its last page leaves the outcome in storage: "" for a pass, else the reason.
export function useSsoTest(target: string, reload: () => unknown) {
  const key = `dagweave-sso-test:${target}`;
  const [reason, setReason] = useState("");
  const [unfinished, setUnfinished] = useState(false);
  const timer = useRef<number | undefined>(undefined);

  useEffect(() => {
    const read = () => {
      setReason(localStorage.getItem(key) ?? "");
      setUnfinished(false);
    };
    read();
    const onStorage = (e: StorageEvent) => {
      if (e.key === key) read();
    };
    window.addEventListener("storage", onStorage);
    return () => {
      window.removeEventListener("storage", onStorage);
      window.clearInterval(timer.current);
    };
  }, [key]);

  const start = useCallback(
    (url: string) => {
      localStorage.removeItem(key);
      setReason("");
      setUnfinished(false);
      window.clearInterval(timer.current);
      const popup = window.open(url, "dagweave-sso-verify", "width=520,height=640");
      if (!popup) return;
      timer.current = window.setInterval(() => {
        // A provider page can cut the popup loose, which reads as closed while it is still in front.
        if (!popup.closed || !document.hasFocus()) return;
        window.clearInterval(timer.current);
        void reload();
        const left = localStorage.getItem(key);
        setReason(left ?? "");
        setUnfinished(left === null);
      }, 500);
    },
    [key, reload],
  );

  return { reason, unfinished, start };
}

export function SsoTestResult({ test, name }: { test: { reason: string; unfinished: boolean }; name: string }) {
  return (
    <div role="status">
      {test.reason && <p className="sso-step-warn">The last test failed: {test.reason}</p>}
      {test.unfinished && (
        <p className="sso-step-warn">
          The last test didn&apos;t finish. If {name} showed an error, check that the redirect addresses above are
          registered with it.
        </p>
      )}
    </div>
  );
}

// Requiring signs people out, so it asks first and says who.
export function requireSignOn(
  name: string,
  domain: string,
  where: { org: string } | { team: string },
  github: boolean,
  run: () => Promise<void>,
): Confirmation {
  const who = github
    ? `Everyone placed on ${"org" in where ? "these teams" : "this team"} by the ${domain} GitHub organisation is signed out now and can only sign in through it.`
    : `Everyone ${"org" in where ? `on a team in ${where.org}` : `on ${where.team}`} with an @${domain} address is signed out now and can only sign in with ${name}.`;
  return {
    title: `Require ${name} sign-in?`,
    body: `${who} You stay signed in.`,
    action: "Require and sign out",
    focusDismiss: true,
    run,
  };
}

// A different domain or provider drops the proof, and the requirement with it. Null when neither changes.
export function changeSignOn(
  sso: SSOConnection | null,
  domain: string,
  provider: string,
  name: string,
  run: () => Promise<void>,
): Confirmation | null {
  if (!sso?.domain || !(sso.verified || sso.enforced)) return null;
  const next = domain.trim().toLowerCase();
  const sameDomain = next === sso.domain.trim().toLowerCase();
  if (sameDomain && provider === (sso.provider || "google")) return null;
  const proof = sameDomain ? "the proof that it works" : `the proof for ${sso.domain}`;
  return {
    title: sameDomain ? `Change the sign-in provider to ${name}?` : `Change the domain to ${next}?`,
    body: sso.enforced
      ? `${name} sign-in stops being required and ${proof} is cleared. Test with ${name} and turn the requirement on again afterwards.`
      : `${proof[0].toUpperCase()}${proof.slice(1)} is cleared. Test with ${name} again afterwards.`,
    action: "Change",
    focusDismiss: true,
    run,
  };
}
