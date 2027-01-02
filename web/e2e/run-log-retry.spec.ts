import { expect, test, type Page } from "@playwright/test";

// What an opened log row costs while Loki is still ingesting. The row re-polls on
// a backoff: the first few tries land inside the first fifteen seconds, where the
// usual ~30s Vector lag resolves, and a step that never ships logs stops at
// nineteen tries and does not poll for as long as the tab is open. Both are read
// off a mocked clock, so the real minute and three quarters costs a few seconds here.
// The retry lives in web/src/RunViewer.tsx; the "collecting" answer it polls is
// api/logsource_loki.go.

const RUN_ID = "log-retry-run";

type Feed = { requests: number; responses: number };

// Virtual time moves in steps, settling after each response, because every retry
// is scheduled off the answer to the one before it: one long jump fires one timer,
// and jumping before the answer lands makes the next delay start from the wrong
// instant.
async function walkTo(
  page: Page,
  feed: Feed,
  from: number,
  to: number,
  onTick: (t: number) => void = () => {},
  step = 250,
) {
  for (let t = from + step; t <= to; t += step) {
    onTick(t);
    await page.clock.fastForward(step);
    if (feed.requests > feed.responses) {
      await expect.poll(() => feed.responses).toBe(feed.requests);
    }
  }
}

const NOT_HOSTED =
  "This cluster doesn't send step logs to your Dagweave server, so there are none to show here. " +
  "Its connector keeps them in the cluster or sends them to your own log store. " +
  "To see them here, set logForwarder.enabled=true, logs.sink.type=loki and logs.sink.loki.dagweaveHosted=true in the connector's Helm values.";

const UPGRADE =
  "Dagweave didn't start this run, so this cluster's connector doesn't send its logs yet. " +
  "Upgrade the connector to chart 0.13.0 or later and runs like this one will show their logs here.";

type Served = "collecting" | "content" | "notHosted" | "printedNothing" | "waitOnly" | "upgrade";

const BODIES: Record<Served, object> = {
  collecting: { kind: "collecting", nodeId: "pod-1", message: "collecting logs…" },
  content: { kind: "content", nodeId: "pod-1", content: "hello world" },
  notHosted: { kind: "collecting", nodeId: "pod-1", message: NOT_HOSTED, notHosted: true },
  printedNothing: {
    kind: "collecting",
    nodeId: "pod-1",
    message: "This step printed nothing.",
    reason: "printed-nothing",
  },
  waitOnly: { kind: "content", nodeId: "pod-1", content: 'level=info msg="sub-process exited"' },
  upgrade: { kind: "none", nodeId: "pod-1", message: UPGRADE, reason: "connector-upgrade" },
};

async function openCollectingRow(page: Page, serve: (url: string) => Served) {
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: {
        id: RUN_ID,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "SUCCEEDED",
        nodes: [{ id: "pod-1", name: "hello-world", phase: "SUCCEEDED" }],
      },
    }),
  );

  const feed: Feed = { requests: 0, responses: 0 };
  const logsPath = `/api/runs/${RUN_ID}/nodes/pod-1/logs`;
  page.on("response", (r) => {
    if (r.url().includes(logsPath)) feed.responses++;
  });
  await page.route(`**${logsPath}**`, (route) => {
    feed.requests++;
    route.fulfill({ json: BODIES[serve(route.request().url())] });
  });

  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.clock.install();
  await page.goto(`/runs/${RUN_ID}?tab=overview`);
  const modal = page.locator(".rp-main");
  await expect(page.locator(".rp-head .phase-badge")).toContainText("Succeeded");
  await modal.getByRole("button", { name: /hello-world/ }).click();
  await expect.poll(() => feed.responses).toBe(1);
  return { modal, feed };
}

test("a step that never ships logs stops at nineteen tries and stays stopped (f7xl)", async ({
  page,
}) => {
  const { modal, feed } = await openCollectingRow(page, () => "collecting");

  // Front-loaded: a try every two seconds for the first ten. Each timer starts when the page takes
  // the answer in, so 19s holds ten requests, or nine when the page lags the mocked clock.
  await walkTo(page, feed, 0, 19_000);
  expect(feed.requests).toBeGreaterThanOrEqual(9);
  expect(feed.requests).toBeLessThanOrEqual(10);

  await walkTo(page, feed, 19_000, 200_000);
  expect(feed.requests).toBe(19);

  // Past the deadline the row goes quiet instead of polling for the life of the tab.
  await page.clock.fastForward(120_000);
  await page.clock.fastForward(120_000);
  expect(feed.requests).toBe(19);

  // And it hands the reader the manual way out, not a stuck spinner.
  await expect(modal.locator(".run-node-collecting-box")).toContainText(/No logs yet/);
  await expect(modal.getByRole("button", { name: "Refresh logs" })).toBeVisible();
});

test("a cluster that has never sent Dagweave a log line says so on the first answer (ngqm.139)", async ({
  page,
}) => {
  let elapsed = 0;
  const { modal, feed } = await openCollectingRow(page, () =>
    elapsed >= 30_000 ? "content" : "notHosted",
  );

  const note = modal.locator(".run-node-not-hosted");
  await expect(note).toContainText(NOT_HOSTED);
  await expect(note.getByRole("link", { name: "How to send step logs to your Dagweave server" })).toHaveAttribute(
    "href",
    "https://docs.dagweave.com/connector/#step-logs-in-dagweave",
  );
  await expect(modal.getByText("Loading logs…")).toHaveCount(0);
  await expect(modal.locator(".run-node-collecting-box")).toHaveCount(0);

  // The server can only judge by the team, so a first log landing late still shows.
  await walkTo(page, feed, 0, 60_000, (t) => {
    elapsed = t;
  });
  await expect(modal.locator(".run-log-content")).toContainText("hello world");
  await expect(note).toHaveCount(0);
});

test("logs landing thirty seconds late are shown long before the retries run out (f7xl)", async ({
  page,
}) => {
  // Two-second tries, then 3s, 4.5s and 6.75s gaps: the thirteenth is the first past 30s.
  let elapsed = 0;
  const { modal, feed } = await openCollectingRow(page, () =>
    elapsed >= 30_000 ? "content" : "collecting",
  );

  await walkTo(page, feed, 0, 60_000, (t) => {
    elapsed = t;
  });

  await expect(modal.locator(".run-log-content")).toContainText("hello world");
  // CI timing moves the exact try by one either way; it has to land well before the 19-try cap.
  expect(feed.requests).toBeGreaterThanOrEqual(12);
  expect(feed.requests).toBeLessThanOrEqual(14);
});

test("a finished step with nothing on main says it printed nothing once the fast retries are spent", async ({
  page,
}) => {
  const { modal, feed } = await openCollectingRow(page, (url) =>
    url.includes("containers=all") ? "waitOnly" : "printedNothing",
  );

  // Inside the fast retries the answer could still be Vector lag, so the row keeps loading.
  await expect(modal.getByText("Loading logs…")).toBeVisible();
  await walkTo(page, feed, 0, 21_000);
  const note = modal.locator(".run-node-printed-nothing");
  await expect(note).toContainText("This step printed nothing.");
  await expect(modal.getByText("Loading logs…")).toHaveCount(0);

  // It stops asking: the pod's other containers arrived, so main is not late.
  const asked = feed.requests;
  await walkTo(page, feed, 21_000, 120_000);
  expect(feed.requests).toBe(asked);

  await note.getByRole("button", { name: "Show all containers" }).click();
  await expect(modal.locator(".run-log-content")).toContainText("sub-process exited");
});

test("a run Dagweave did not start on an older connector names the chart on the first answer", async ({
  page,
}) => {
  const { modal, feed } = await openCollectingRow(page, () => "upgrade");

  await expect(modal.getByText(UPGRADE)).toBeVisible();
  await expect(modal.getByText("Loading logs…")).toHaveCount(0);
  await expect(modal.locator(".run-node-collecting-box")).toHaveCount(0);

  await walkTo(page, feed, 0, 60_000);
  expect(feed.requests).toBe(1);
});
