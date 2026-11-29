// The team's log storage, as far as the ingest ledger knows it: what the team
// sent over the last 30 days and how fast. How long logs are kept is set by the
// Loki this install reads, and the card says so.
//
// Every figure is an estimate worked out from what the team sent, so each one
// says "about".
"use client";

import type { LogUsage } from "./api";

type Props = {
  usage: LogUsage;
};

export function LogStorageCard({ usage }: Props) {
  const since = usage.since ? new Date(usage.since) : null;

  return (
    <section className="usage-card" aria-label="Log storage">
      <div className="usage-head">
        <span className="usage-label">Logs sent</span>
        {since && <span className="usage-window">Since {formatDate(since)}</span>}
      </div>

      <div className="usage-figure">
        <strong className="usage-value">about {formatBytes(usage.sentBytes)}</strong>
      </div>

      <p className="usage-foot">
        {since ? "Sizes are what your cluster sent, before compression." : "Nothing has been sent yet."}
      </p>

      {usage.bytesPerDay > 0 && (
        <p className="usage-foot">At your current rate, about {formatBytes(usage.bytesPerDay)} a day.</p>
      )}

      <p className="usage-foot">How long logs are kept is set by the Loki this install reads.</p>
    </section>
  );
}

function formatDate(d: Date): string {
  return d.toLocaleDateString(undefined, { day: "numeric", month: "long", year: "numeric" });
}

// Decimal units, what clouds bill logs in; binary GiB would read low against their bill.
function formatBytes(n: number): string {
  if (n < 1000) return `${Math.round(n)} B`;
  const units = ["kB", "MB", "GB", "TB", "PB"];
  let v = n / 1000;
  let i = 0;
  while (v >= 1000 && i < units.length - 1) {
    v /= 1000;
    i++;
  }
  return `${v < 100 ? v.toFixed(1) : Math.round(v)} ${units[i]}`;
}
