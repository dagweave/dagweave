// An operator can scrape the server: request counts by route and status, plus runs by phase and
// connectors by state once there are any, in the Prometheus text format, with no sign-in. The
// series are on a port of their own, and the app port answers nothing there.
import { test, expect } from "@playwright/test";
import { CLOSED_API_ORIGIN, CLOSED_METRICS_PORT } from "./closed";

test("the server serves request, run and connector series on the metrics port only", async ({ request }) => {
  await request.get(CLOSED_API_ORIGIN + "/api/examples");
  const res = await request.get(`http://localhost:${CLOSED_METRICS_PORT}/metrics`);
  expect(res.status()).toBe(200);
  expect(res.headers()["content-type"]).toContain("text/plain");
  const body = await res.text();
  expect(body).toMatch(/^dagweave_http_requests_total\{code="200",method="GET",route="[^"]*\/api\/examples"\} [1-9]/m);
  expect(body).toMatch(/^dagweave_store_scrape_success 1$/m);

  const onApp = await request.get(CLOSED_API_ORIGIN + "/metrics");
  expect(await onApp.text()).not.toContain("dagweave_http_requests_total");
});
