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
