// The tokens modal's read history: each token's calls per endpoint per hour. The
// audit log has each successful call as its own row. Each case below asks a
// question an auditor would ask off the screen instead of whether anything
// drew: which token made this call, over what stretch of hours, and what got
// turned away. The modal needs a signed-in session and the gate's server pair
// runs with auth off, so the rollup behind it is what gets pinned here.
import { test, expect } from "@playwright/test";
import type { ApiToken, ApiUsageHistory } from "../src/api";
import { rollUpReads } from "../src/tokenReads";

// An hour that is not the same hour anywhere else, so a local render shows up.
process.env.TZ = "Asia/Tokyo";

function token(id: string, name: string, revoked?: string): ApiToken {
  return {
    id,
    name,
    scopes: ["runs:read"],
    createdAt: "2026-07-01T00:00:00Z",
    ...(revoked ? { revokedAt: revoked } : {}),
  };
}

const TOKENS: ApiToken[] = [
  token("tok-status", "status-dashboard"),
  token("tok-audit", "compliance-export"),
  token("tok-cli", "platform-cli", "2026-08-02T00:00:00Z"),
];

function bucket(
  tokenId: string,
  start: string,
  endpoint: string,
  outcome: string,
  requests: number,
) {
  return { tokenId, start, endpoint, outcome, requests };
}

// Newest bucket first for the poller, so nothing here can be read off in order.
const HISTORY: ApiUsageHistory = {
  since: "2026-08-01T00:00:00Z",
  bucketSeconds: 3600,
  buckets: [
    bucket("tok-status", "2026-08-05T22:00:00Z", "GET /api/v1/runs", "ok", 96),
    bucket("tok-status", "2026-08-05T22:00:00Z", "GET /api/v1/runs", "rate_limited", 14),
    bucket("tok-status", "2026-08-03T09:00:00Z", "GET /api/v1/runs", "ok", 120),
    bucket("tok-status", "2026-08-04T02:00:00Z", "GET /api/v1/runs/{id}/logs", "denied", 6),
    bucket("tok-audit", "2026-08-02T04:00:00Z", "GET /api/v1/audit", "ok", 2),
    bucket("tok-audit", "2026-08-02T04:00:00Z", "GET /api/v1/runs", "ok", 1),
    bucket("tok-cli", "2026-08-01T11:00:00Z", "GET /api/v1/workflows", "ok", 9),
  ],
};

const read = (name: string, endpoint: string) =>
  rollUpReads(HISTORY, TOKENS).find(
    (r) => r.tokenName === name && r.endpoint === endpoint,
  );

test("a shared endpoint is charged to the token that called it, not to both", () => {
  expect(read("status-dashboard", "GET /api/v1/runs")?.calls).toBe(230);
  expect(read("compliance-export", "GET /api/v1/runs")?.calls).toBe(1);
  // 231 on one line is the whole defect: two integrations reading as one.
  expect(rollUpReads(HISTORY, TOKENS).map((r) => r.calls)).not.toContain(231);
});

test("each token's endpoints stay together, busiest first", () => {
  expect(
    rollUpReads(HISTORY, TOKENS).map((r) => `${r.tokenName} ${r.endpoint}`),
  ).toEqual([
    "compliance-export GET /api/v1/audit",
    "compliance-export GET /api/v1/runs",
    "platform-cli GET /api/v1/workflows",
    "status-dashboard GET /api/v1/runs",
    "status-dashboard GET /api/v1/runs/{id}/logs",
  ]);
});

test("says the hours a token read between, in the hours the counter was kept in", () => {
  const polling = read("status-dashboard", "GET /api/v1/runs");
  expect(polling?.first).toBe("3 Aug, 09:00 to 10:00");
  expect(polling?.last).toBe("5 Aug, 22:00 to 23:00");
  // One hour of it, so both ends are the same hour and not an open range.
  const logs = read("status-dashboard", "GET /api/v1/runs/{id}/logs");
  expect(logs?.first).toBe("4 Aug, 02:00 to 03:00");
  expect(logs?.last).toBe("4 Aug, 02:00 to 03:00");
});

test("what was turned away is named beside the total, not folded into it", () => {
  const polling = read("status-dashboard", "GET /api/v1/runs");
  expect(polling?.refused).toEqual([{ label: "rate limited", calls: 14 }]);
  const logs = read("status-dashboard", "GET /api/v1/runs/{id}/logs");
  expect(logs?.refused).toEqual([{ label: "denied", calls: 6 }]);
  expect(read("compliance-export", "GET /api/v1/audit")?.refused).toEqual([]);
});

test("a revoked token still says what it read, under the name it read as", () => {
  const gone = read("platform-cli", "GET /api/v1/workflows");
  expect(gone?.calls).toBe(9);
  expect(gone?.first).toBe("1 Aug, 11:00 to 12:00");
});
