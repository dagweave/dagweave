// The counter rows behind a token's public reads, rolled up for the screen.
// /api/tokens/usage/history stores a row per token per hour per endpoint per
// outcome and leaves the rollup to the caller. This screen shows what a token
// read and when, so the outcomes fold back into one row per endpoint, with the
// refused ones kept named beside the total: a scope refusal and a rate limit are
// why anybody opens this. Hours print in UTC because the bucket is a UTC hour.
// These counters are the only record of a read.

import type { ApiToken, ApiUsageHistory } from "./api";

export type TokenRead = {
  tokenId: string;
  tokenName: string;
  endpoint: string;
  calls: number;
  // Everything that was not "ok", largest first, empty when nothing was refused.
  refused: { label: string; calls: number }[];
  first: string;
  last: string;
};

// One endpoint's calls from one token, before the outcomes are folded together.
type Accumulated = {
  tokenId: string;
  endpoint: string;
  calls: number;
  refused: Map<string, number>;
  first: string;
  last: string;
};

const MONTHS = [
  "Jan", "Feb", "Mar", "Apr", "May", "Jun",
  "Jul", "Aug", "Sep", "Oct", "Nov", "Dec",
];

// "14 Aug, 09:00 to 10:00", UTC: calls are counted per hour, so a bucket is a span.
// Built by hand so the string does not move with a locale.
export function fmtHour(iso: string): string {
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  const hh = (h: number) => `${String(h % 24).padStart(2, "0")}:00`;
  return `${d.getUTCDate()} ${MONTHS[d.getUTCMonth()]}, ${hh(d.getUTCHours())} to ${hh(d.getUTCHours() + 1)}`;
}

export function rollUpReads(
  history: ApiUsageHistory,
  tokens: ApiToken[],
): TokenRead[] {
  const names = new Map(tokens.map((t) => [t.id, t.name || "Unnamed"]));
  const rows = new Map<string, Accumulated>();
  for (const b of history.buckets) {
    // A token id cannot hold a newline, so nothing else can forge this key.
    const key = `${b.tokenId}\n${b.endpoint}`;
    let row = rows.get(key);
    if (!row) {
      row = {
        tokenId: b.tokenId,
        endpoint: b.endpoint,
        calls: 0,
        refused: new Map(),
        first: b.start,
        last: b.start,
      };
      rows.set(key, row);
    }
    row.calls += b.requests;
    if (b.outcome !== "ok") {
      row.refused.set(b.outcome, (row.refused.get(b.outcome) ?? 0) + b.requests);
    }
    // RFC3339 in UTC sorts lexicographically, so the span needs no parsing.
    if (b.start < row.first) row.first = b.start;
    if (b.start > row.last) row.last = b.start;
  }

  const out: TokenRead[] = [...rows.values()].map((row) => ({
    tokenId: row.tokenId,
    // A revoked token still reports what it spent, so its name is still in the list.
    tokenName: names.get(row.tokenId) ?? row.tokenId,
    endpoint: row.endpoint,
    calls: row.calls,
    refused: [...row.refused.entries()]
      .map(([outcome, calls]) => ({ label: outcome.replace(/_/g, " "), calls }))
      .sort((a, b) => b.calls - a.calls || a.label.localeCompare(b.label)),
    first: fmtHour(row.first),
    last: fmtHour(row.last),
  }));
  // A token's rows stay together, busiest first, so one token reads as one block.
  out.sort(
    (a, b) =>
      a.tokenName.localeCompare(b.tokenName) ||
      a.tokenId.localeCompare(b.tokenId) ||
      b.calls - a.calls ||
      a.endpoint.localeCompare(b.endpoint),
  );
  return out;
}
