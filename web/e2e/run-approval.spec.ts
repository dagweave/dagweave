import { expect, test } from "@playwright/test";
import type { Page } from "@playwright/test";
import { mockRunLogs } from "./run-log-mock";

// A run paused at a Suspend step: what the Runs list, the header and the run page say, and what
// approving or rejecting sends. The API is mocked; the server's own rules have Go tests.

const RUN_ID = "run-needs-approval";
const SINCE = new Date(Date.now() - 7 * 24 * 3600 * 1000).toISOString();

type Mock = { seen: string[]; resumes: number; terminates: number; logRequests: number; approved: boolean; resumeStatus: number };

function runBody(m: Mock) {
  return {
    id: RUN_ID,
    workflowId: "wf1",
    workflowName: "release-with-approval",
    connectorId: "c1",
    phase: "RUNNING",
    startedAt: new Date(Date.now() - 90_000).toISOString(),
    awaitingStep: m.approved ? "" : "approve-prod",
    approvals: m.approved ? [{ by: "dana@example.com", at: new Date().toISOString(), steps: "approve-prod" }] : [],
    nodes: [
      { id: "pod-1", name: "build", phase: "SUCCEEDED" },
      {
        id: "pod-2",
        name: "approve-prod",
        type: "Suspend",
        phase: m.approved ? "SUCCEEDED" : "RUNNING",
        message: "Ship build 42 to production?",
      },
      { id: "pod-3", name: "deploy", phase: m.approved ? "RUNNING" : "PENDING" },
    ],
  };
}

async function mock(page: Page, opts: { approvals?: number; failed?: number } = {}) {
  const m: Mock = { seen: [], resumes: 0, terminates: 0, logRequests: 0, approved: false, resumeStatus: 200 };
  const waiting = opts.approvals ?? 1;
  await page.route("**/api/runs/" + RUN_ID, (route) => route.fulfill({ json: runBody(m) }));
  await page.route("**/api/runs/" + RUN_ID + "/resume", (route) => {
    m.resumes++;
    if (m.resumeStatus !== 200) return route.fulfill({ status: m.resumeStatus, json: { error: "Only an approver can approve this run." } });
    m.approved = true;
    return route.fulfill({ status: 204, body: "" });
  });
  await page.route("**/api/runs/" + RUN_ID + "/terminate", (route) => {
    m.terminates++;
    return route.fulfill({ status: 204, body: "" });
  });
  await mockRunLogs(page, RUN_ID, () => "INFO a log line");
  page.on("request", (r) => {
    if (r.url().includes("/api/runs/" + RUN_ID + "/nodes/pod-2/log")) { m.logRequests++; m.seen.push(r.url()); }
  });
  await page.route(
    (url) => url.pathname === "/api/metrics/workflows",
    (route) =>
      route.fulfill({
        json: {
          since: SINCE,
          days: 7,
          bucketSeconds: 86400,
          workflows: [
            {
              workflowId: "wf1",
              workflowName: "release-with-approval",
              total: 3 + waiting,
              succeeded: 3,
              failed: opts.failed ?? 0,
              errored: 0,
              running: 0,
              needsApproval: waiting,
              queued: 0,
            },
          ],
        },
      }),
  );
  const listPhases: (string | null)[] = [];
  await page.route(
    (url) => url.pathname === "/api/runs",
    (route) => {
      const phase = new URL(route.request().url()).searchParams.get("phase");
      listPhases.push(phase);
      const row = {
        id: RUN_ID,
        workflowId: "wf1",
        workflowName: "release-with-approval",
        connectorId: "c1",
        phase: "RUNNING",
        awaitingStep: "approve-prod",
        startedAt: new Date(Date.now() - 90_000).toISOString(),
        createdAt: new Date(Date.now() - 90_000).toISOString(),
      };
      return route.fulfill({ json: phase === "approval" || phase == null ? (waiting ? [row] : []) : [] });
    },
  );
  await page.route((url) => url.pathname === "/api/runs/adopted", (route) => route.fulfill({ json: [] }));
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  return { m, listPhases };
}

for (const viewport of [
  { width: 1366, height: 768 },
  { width: 390, height: 844 },
]) {
  test.describe(viewport.width + "px", () => {
    test.use({ viewport });

    test("the Runs list tags the run, counts it in its tab and names the step", async ({ page }) => {
      await mock(page);
      await page.goto("/runs");
      const tab = page.locator(".exec-tab").filter({ hasText: "Needs approval" });
      await expect(tab).toContainText("1");
      const row = page.getByRole("row").filter({ hasText: "release-with-approval" });
      await expect(row.locator(".phase-tag-APPROVAL")).toBeVisible();
      await expect(row).toContainText("approve-prod");
      const review = row.getByRole("link", { name: "Review" });
      await expect(review).toBeVisible();
      if (viewport.width === 390) expect((await review.boundingBox())!.height).toBeGreaterThanOrEqual(44);
      await expect(row).not.toContainText("Running");
    });

    test("the header pill opens the Needs approval tab, and has no horizontal overflow", async ({ page }) => {
      await mock(page, { approvals: 12, failed: 34 });
      await page.goto("/");
      const pill = page.getByRole("link", { name: "12 waiting for approval" });
      await expect(pill).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
      await pill.click();
      await expect(page).toHaveURL(/phase=approval/);
    });

    test("the header pill is absent when nothing needs approval", async ({ page }) => {
      await mock(page, { approvals: 0 });
      await page.goto("/");
      await expect(page.locator(".tb-runs")).toBeVisible();
      await expect(page.locator(".tb-approval-pill")).toHaveCount(0);
    });
  });
}

test("the pill's text meets 4.5:1 against its background", async ({ page }) => {
  await mock(page);
  await page.goto("/");
  const pill = page.locator(".tb-approval-pill");
  await expect(pill).toBeVisible();
  const ratio = await pill.evaluate((el) => {
    const c = document.createElement("canvas").getContext("2d", { willReadFrequently: true })!;
    const rgba = (s: string) => {
      c.clearRect(0, 0, 1, 1);
      c.fillStyle = "#000";
      c.fillStyle = s;
      c.fillRect(0, 0, 1, 1);
      return [...c.getImageData(0, 0, 1, 1).data];
    };
    const lin = (v: number) => {
      const x = v / 255;
      return x <= 0.03928 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4;
    };
    const lum = (p: number[]) => 0.2126 * lin(p[0]) + 0.7152 * lin(p[1]) + 0.0722 * lin(p[2]);
    const st = getComputedStyle(el);
    const fg = rgba(st.color);
    // The pill sits on its own tint over the header surface, so flatten the tint over it.
    const bg = rgba(st.backgroundColor);
    const base = rgba(getComputedStyle(document.querySelector(".topbar")!).backgroundColor);
    const a = bg[3] / 255;
    const flat = [0, 1, 2].map((i) => bg[i] * a + base[i] * (1 - a));
    const [hi, lo] = [lum(flat), lum(fg)].sort((x, y) => y - x);
    return (hi + 0.05) / (lo + 0.05);
  });
  expect(ratio).toBeGreaterThanOrEqual(4.5);
});

test.describe("the run page", () => {
  test("shows the badge, the strip and the Approve button, with no Resume run", async ({ page }) => {
    await mock(page);
    await page.goto("/runs/" + RUN_ID);
    await expect(page.locator(".phase-badge")).toHaveText("Needs approval");
    await expect(page.locator(".phase-badge")).toHaveAttribute("title", /approve-prod/);
    await expect(page.locator("#rp-strip-text")).toContainText("approve-prod");
    await expect(page.getByRole("button", { name: "Approve approve-prod" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Reject" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Resume run" })).toHaveCount(0);
    await expect(page).toHaveTitle(/Needs approval/);
    await expect(page.locator(".rp-step", { hasText: "approve-prod" })).toContainText("Waiting for approval");
  });

  test("Not yet sends nothing; Approve sends one resume, shows the toast and leaves Needs approval", async ({ page }) => {
    const { m } = await mock(page);
    await page.goto("/runs/" + RUN_ID);
    await page.getByRole("button", { name: "Approve approve-prod" }).click();
    const dialog = page.getByRole("alertdialog", { name: "Approve approve-prod?" });
    await expect(dialog).toBeVisible();
    await expect(dialog.getByRole("button", { name: "Not yet" })).toBeFocused();
    expect(m.resumes).toBe(0);
    await dialog.getByRole("button", { name: "Not yet" }).click();
    await expect(dialog).toBeHidden();
    expect(m.resumes).toBe(0);

    await page.getByRole("button", { name: "Approve approve-prod" }).click();
    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    expect(m.resumes).toBe(0);

    await page.getByRole("button", { name: "Approve approve-prod" }).click();
    await dialog.getByRole("button", { name: "Approve", exact: true }).click();
    const toast = page.getByRole("status").filter({ hasText: "Approved approve-prod" });
    await expect(toast).toBeVisible();
    await expect(page.locator(".phase-badge")).toHaveText("Running", { timeout: 5000 });
    await expect(page.getByRole("button", { name: /^Approve/ })).toHaveCount(0);
    expect(m.resumes).toBe(1);
    // Still there: no auto-hide, until dismissed.
    await expect(toast).toBeVisible();
    await toast.getByRole("button", { name: "Dismiss" }).click();
    await expect(toast).toBeHidden();

    await page.getByRole("link", { name: "Overview" }).click();
    await expect(page.getByText("Approved by dana@example.com")).toBeVisible();
    // The approver survives a reload and a second session.
    await page.reload();
    await page.getByRole("link", { name: "Overview" }).click();
    await expect(page.getByText("Approved by dana@example.com")).toBeVisible();
  });

  test("a viewer's 403 shows the server's sentence and the run still needs approval", async ({ page }) => {
    const { m } = await mock(page);
    m.resumeStatus = 403;
    await page.goto("/runs/" + RUN_ID);
    await page.getByRole("button", { name: "Approve approve-prod" }).click();
    await page.getByRole("alertdialog").getByRole("button", { name: "Approve", exact: true }).click();
    await expect(page.getByText("Couldn't approve the run: Only an approver can approve this run.")).toBeVisible();
    await expect(page.locator(".phase-badge")).toHaveText("Needs approval");
    await expect(page.getByText("Approved by")).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Approve approve-prod" })).toBeVisible();
  });

  test("Reject asks first and then sends one terminate", async ({ page }) => {
    const { m } = await mock(page);
    await page.goto("/runs/" + RUN_ID);
    await page.getByRole("button", { name: "Reject" }).click();
    const dialog = page.getByRole("alertdialog", { name: "Reject and end this run?" });
    await expect(dialog).toBeVisible();
    expect(m.terminates).toBe(0);
    await dialog.getByRole("button", { name: "Reject", exact: true }).click();
    await expect.poll(() => m.terminates).toBe(1);
  });

  test("Approve is off with the reason when the connector is too old, and on when it is not", async ({ page }) => {
    const { m } = await mock(page);
    const reason = "This connector is too old to retry or resume runs. Update the connector to turn them on.";
    let controlsUnavailable: string | undefined = reason;
    await page.route("**/api/runs/" + RUN_ID, (route) => route.fulfill({ json: { ...runBody(m), controlsUnavailable } }));
    await page.goto("/runs/" + RUN_ID);
    const approve = page.getByRole("button", { name: "Approve approve-prod" });
    await expect(approve).toBeDisabled();
    await expect(approve).toHaveAttribute("title", reason);
    await expect(page.getByRole("button", { name: "Reject" })).toBeEnabled();

    controlsUnavailable = undefined;
    await page.reload();
    await expect(approve).toBeEnabled();
    await expect(approve).not.toHaveAttribute("title");
  });

  test("a Suspend step is never asked for a log, selected or not, and says why", async ({ page }) => {
    const { m } = await mock(page);
    await page.goto("/runs/" + RUN_ID);
    await expect(page.locator(".rp-step", { hasText: "approve-prod" })).toBeVisible();
    await page.locator(".rp-step", { hasText: "approve-prod" }).click();
    await expect(page.getByText("This step has no log. It pauses the run until someone approves it.")).toBeVisible();
    await expect(page.getByText("Message from the workflow: Ship build 42 to production?")).toBeVisible();
    await expect(page.getByText(/loki/i)).toHaveCount(0);
    expect(m.seen).toEqual([]);
  });

  test("a long step name is cut on a phone and kept whole in the button's name", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await mock(page);
    const long = "approve-the-production-rollout-of-everything";
    await page.route("**/api/runs/" + RUN_ID, (route) => {
      const body = runBody({ approved: false } as Mock);
      body.awaitingStep = long;
      body.nodes[1].name = long;
      return route.fulfill({ json: body });
    });
    await page.goto("/runs/" + RUN_ID);
    const button = page.getByRole("button", { name: "Approve " + long });
    await expect(button).toBeInViewport();
    const box = (await button.boundingBox())!;
    expect(box.x + box.width).toBeLessThanOrEqual(390);
  });
});

test.describe("a timed pause", () => {
  // Serves the run with "cool-off", a running Suspend step with a duration, in place of the
  // approval step, or beside it.
  async function timed(page: Page, withApproval: boolean) {
    await mock(page, { approvals: withApproval ? 1 : 0 });
    await page.route("**/api/runs/" + RUN_ID, (route) => {
      const body = runBody({ approved: false } as Mock);
      const pause = { id: "pod-4", name: "cool-off", type: "Suspend", phase: "RUNNING", suspendDuration: "30m" };
      if (withApproval) body.nodes.push(pause);
      else {
        body.awaitingStep = "";
        body.nodes[1] = pause;
      }
      return route.fulfill({ json: body });
    });
    await page.goto("/runs/" + RUN_ID);
  }
  const step = (page: Page, name: string) => page.locator(".rp-step", { hasText: name });
  const timelineRow = (page: Page, name: string) => page.locator(".rtl-row", { hasText: name });

  test("a timed pause alone has no Approve button and no approval wording", async ({ page }) => {
    await timed(page, false);
    await expect(step(page, "cool-off")).toContainText("Running");
    await expect(page.locator(".phase-badge")).toHaveText("Running");
    await expect(page.getByRole("button", { name: /^Approve/ })).toHaveCount(0);
    await expect(page.getByText("Waiting for approval")).toHaveCount(0);
    await step(page, "cool-off").click();
    await expect(page.getByText("This step has no log. It pauses the run for a set time.")).toBeVisible();
    await page.getByRole("link", { name: "Overview" }).click();
    await expect(timelineRow(page, "cool-off")).toContainText("Running");
    await expect(page.getByText("Waiting for approval")).toHaveCount(0);
  });

  test("beside a real approval, a timed pause is neither named nor counted", async ({ page }) => {
    await timed(page, true);
    await expect(page.getByRole("button", { name: "Approve approve-prod" })).toBeVisible();
    await expect(page.locator("#rp-strip-text")).not.toContainText("cool-off");
    await expect(step(page, "approve-prod")).toContainText("Waiting for approval");
    await expect(step(page, "cool-off")).not.toContainText("Waiting for approval");
    await page.getByRole("link", { name: "Overview" }).click();
    await expect(timelineRow(page, "approve-prod")).toContainText("Waiting for approval");
    await expect(timelineRow(page, "cool-off")).not.toContainText("Waiting for approval");
  });
});

test.describe("what approving starts, and telling waiting runs apart", () => {
  async function open(page: Page) {
    const { m } = await mock(page);
    await page.route("**/api/runs/" + RUN_ID, (route) =>
      route.fulfill({
        json: {
          ...runBody(m),
          actorEmail: "dana@example.com",
          params: { env: "prod", tag: "v42", region: "eu", dry: "no" },
          afterApproval: ["deploy"],
          afterApprovalSteps: [{ name: "deploy", image: "alpine:3.20", command: "./ship.sh --to prod" }],
        },
      }),
    );
    await page.goto("/runs/" + RUN_ID);
  }

  test("the banner and the Approve dialog name the step, its image and its command", async ({ page }) => {
    await open(page);
    const line = "deploy · alpine:3.20 · ./ship.sh --to prod";
    const strip = page.locator(".rp-strip");
    await expect(strip).toContainText("After approval, these steps run:");
    await expect(strip.getByRole("listitem")).toHaveText([line]);
    await page.getByRole("button", { name: "Approve approve-prod" }).click();
    await expect(page.getByRole("alertdialog").getByRole("listitem")).toHaveText([line]);
  });

  test("the banner says who started the run, when, and with what", async ({ page }) => {
    await open(page);
    const strip = page.locator(".rp-strip");
    await expect(strip).toContainText(/Started by dana@example\.com at \d/);
    await expect(strip).toContainText("env=prod");
    await expect(strip).toContainText("region=eu");
    await expect(strip).not.toContainText("dry=no");
    await strip.getByRole("link", { name: "and 1 more" }).click();
    await expect(page).toHaveURL(/tab=parameters/);
  });

  test("rejecting does not promise an end at once or a Failed run", async ({ page }) => {
    await open(page);
    await page.getByRole("button", { name: "Reject" }).click();
    const dialog = page.getByRole("alertdialog");
    await expect(dialog).toContainText("ends as soon as the cluster has stopped its steps");
    await dialog.getByRole("button", { name: "Reject", exact: true }).click();
    await expect(page.getByRole("status").filter({ hasText: "Rejected at approve-prod. The run ends as soon as the cluster has stopped its steps." })).toBeVisible();
    await expect(page.getByText("show as Failed")).toHaveCount(0);
  });
});

test.describe("a decision somebody else can beat", () => {
  test("Approve sends the step it showed, and a rejection that came first is said and shown", async ({ page }) => {
    const { m } = await mock(page);
    let rejected = false;
    let sent: unknown;
    await page.route("**/api/runs/" + RUN_ID, (route) =>
      route.fulfill({
        json: rejected
          ? { ...runBody(m), awaitingStep: "", rejection: { by: "marco@example.com", at: new Date().toISOString(), steps: "approve-prod" } }
          : runBody(m),
      }),
    );
    await page.route("**/api/runs/" + RUN_ID + "/resume", (route) => {
      sent = route.request().postDataJSON();
      rejected = true;
      return route.fulfill({ status: 409, json: { error: "marco@example.com already rejected this run at approve-prod." } });
    });
    await page.goto("/runs/" + RUN_ID);
    await page.getByRole("button", { name: "Approve approve-prod" }).click();
    await page.getByRole("alertdialog").getByRole("button", { name: "Approve", exact: true }).click();
    const said = page.getByRole("alert").filter({ hasText: "marco@example.com already rejected this run at approve-prod." });
    await expect(said).toBeVisible();
    await expect(said).toBeFocused();
    expect(sent).toEqual({ steps: "approve-prod" });
    await expect(page.locator(".phase-badge")).toHaveText("Rejected");
    await expect(page.getByRole("button", { name: /^Approve/ })).toHaveCount(0);
    await expect(page.getByText("The run is going on.")).toHaveCount(0);
  });

  test("a rejected run says so at once, while the cluster still runs it", async ({ page }) => {
    const { m } = await mock(page);
    let sent: unknown;
    await page.route("**/api/runs/" + RUN_ID + "/terminate", (route) => {
      sent = route.request().postDataJSON();
      return route.fulfill({ status: 204, body: "" });
    });
    await page.goto("/runs/" + RUN_ID);
    await page.getByRole("button", { name: "Reject" }).click();
    await page.getByRole("alertdialog").getByRole("button", { name: "Reject", exact: true }).click();
    await expect(page.locator(".phase-badge")).toHaveText("Rejected");
    expect(sent).toEqual({ steps: "approve-prod" });
    await expect(page.locator("#rp-strip-text")).toContainText("at approve-prod. The run ends as soon as the cluster has stopped its steps.");
    await expect(page.locator(".rp-strip")).toBeFocused();
    await expect(page.getByRole("button", { name: /^(Approve|Reject)/ })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Stop run" })).toHaveCount(0);
    expect(m.approved).toBe(false);
  });

  test("the Runs list calls a rejected run Rejected before it has ended", async ({ page }) => {
    await mock(page);
    const at = new Date().toISOString();
    await page.route(
      (url) => url.pathname === "/api/runs",
      (route) =>
        route.fulfill({
          json: [{ id: RUN_ID, workflowId: "wf1", workflowName: "release-with-approval", connectorId: "c1", phase: "RUNNING", awaitingStep: "approve-prod", startedAt: at, createdAt: at, rejection: { by: "marco@example.com", at, steps: "approve-prod" } }],
        }),
    );
    await page.goto("/runs");
    const row = page.getByRole("row").filter({ hasText: "release-with-approval" });
    await expect(row.locator(".phase-tag")).toHaveText("Rejected");
    await expect(row.getByRole("link", { name: "Review" })).toHaveCount(0);
  });
});

test("the banner and the dialog show the workflow's description, and the dialog's buttons stay on a low screen", async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  const { m } = await mock(page);
  const about = "Ships the build to production. " + "It replaces every pod of the shop. ".repeat(12);
  await page.route("**/api/runs/" + RUN_ID, (route) =>
    route.fulfill({
      json: {
        ...runBody(m),
        workflowDescription: about,
        afterApproval: ["deploy"],
        afterApprovalSteps: [{ name: "deploy", image: "alpine:3.20", command: "./ship.sh prod" }],
      },
    }),
  );
  await page.goto("/runs/" + RUN_ID);
  await expect(page.locator(".rp-strip .rp-about")).toContainText("Ships the build to production.");
  await page.getByRole("button", { name: "Approve approve-prod" }).click();
  const dialog = page.getByRole("alertdialog");
  await expect(dialog).toContainText("It replaces every pod of the shop.");
  await expect(dialog).toContainText("./ship.sh prod");
  await expect(dialog.getByRole("button", { name: "Approve", exact: true })).toBeInViewport({ ratio: 1 });
  await expect(dialog.getByRole("heading")).toBeInViewport({ ratio: 1 });
});

test("a finished run says on its strip who approved it", async ({ page }) => {
  const { m } = await mock(page);
  m.approved = true;
  await page.route("**/api/runs/" + RUN_ID, (route) =>
    route.fulfill({ json: { ...runBody(m), phase: "SUCCEEDED", finishedAt: new Date().toISOString() } }),
  );
  await page.goto("/runs/" + RUN_ID);
  await expect(page.locator(".rp-strip-approved")).toContainText(/^Approved by dana@example\.com at approve-prod, \d/);
  await expect(page.locator(".rp-strip-approved")).toBeInViewport({ ratio: 1 });
});

test.describe("a run page left open", () => {
  test("a step that starts waiting brings what approving runs, and the related runs, at once", async ({ page }) => {
    const { m } = await mock(page);
    let waiting = false;
    const idle = () => ({ ...runBody(m), awaitingStep: "", nodes: [{ id: "pod-1", name: "build", phase: "RUNNING" }] });
    await page.route("**/api/runs/" + RUN_ID, (route) =>
      route.fulfill({
        json: waiting
          ? { ...runBody(m), afterApproval: ["deploy"], afterApprovalSteps: [{ name: "deploy", image: "alpine:3.20" }] }
          : idle(),
      }),
    );
    await page.route("**/api/runs/" + RUN_ID + "/tree", (route) => {
      const row = (id: string, workflowName: string) => ({ id, workflowName, phase: "RUNNING", parentRunId: id === RUN_ID ? undefined : RUN_ID });
      return route.fulfill({
        json: { rootId: RUN_ID, runs: [row(RUN_ID, "release-with-approval"), ...(waiting ? [row("child", "child-flow")] : [])] },
      });
    });
    // A stream the test writes to, so no poll stands in for the frame.
    await page.addInitScript(() => {
      const w = window as unknown as { frame: (data: unknown) => void };
      window.EventSource = class extends EventTarget {
        static OPEN = 1;
        readyState = 1;
        constructor() {
          super();
          w.frame = (data) => this.dispatchEvent(new MessageEvent("run", { data: JSON.stringify(data) }));
        }
        close() {}
      } as unknown as typeof EventSource;
    });
    await page.goto("/runs/" + RUN_ID + "?tab=overview");
    await expect(page.locator(".rp-strip")).toContainText("Running");
    waiting = true;
    await page.evaluate(
      (nodes) => (window as unknown as { frame: (d: unknown) => void }).frame({ phase: "RUNNING", awaitingStep: "approve-prod", nodes }),
      runBody(m).nodes,
    );
    await expect(page.locator(".rp-strip")).toContainText("After approval, these steps run:", { timeout: 5000 });
    await expect(page.getByTestId("run-tree")).toContainText("child-flow", { timeout: 5000 });
  });

  // The run as the test wants it to be at each fetch, over a stream the test writes to.
  async function openLive(page: Page, first: Record<string, unknown>) {
    const { m } = await mock(page);
    let now = { ...runBody(m), ...first };
    await page.route("**/api/runs/" + RUN_ID, (route) => route.fulfill({ json: now }));
    await page.addInitScript(() => {
      const w = window as unknown as { frame: (data: unknown) => void };
      window.EventSource = class extends EventTarget {
        static OPEN = 1;
        readyState = 1;
        constructor() {
          super();
          w.frame = (data) => this.dispatchEvent(new MessageEvent("run", { data: JSON.stringify(data) }));
        }
        close() {}
      } as unknown as typeof EventSource;
    });
    await page.goto("/runs/" + RUN_ID);
    return {
      m,
      send: async (next: Record<string, unknown>) => {
        now = { ...now, ...next };
        await page.evaluate((d) => (window as unknown as { frame: (d: unknown) => void }).frame(d), now);
      },
    };
  }

  test("the bar counts the steps still to come and lists them as not started", async ({ page }) => {
    const plan = [{ name: "build" }, { name: "test" }, { name: "deploy" }];
    const live = await openLive(page, {
      awaitingStep: "",
      progress: "0/1",
      plannedSteps: plan,
      nodes: [{ id: "pod-1", name: "build", phase: "RUNNING" }],
    });
    await expect(page.locator("#rp-strip-text")).toContainText("0/3 steps");
    await expect(page.locator(".rp-pending")).toHaveText(["testNot started", "deployNot started"]);
    await live.send({ progress: "1/2", nodes: [{ id: "pod-1", name: "build", phase: "SUCCEEDED" }, { id: "pod-2", name: "test", phase: "RUNNING" }] });
    await expect(page.locator("#rp-strip-text")).toContainText("1/3 steps");
    await expect(page.locator(".rp-pending")).toHaveText(["deployNot started"]);
  });

  test("the bar does not invent a total for a run with loops or conditions", async ({ page }) => {
    await openLive(page, { awaitingStep: "", progress: "1/2", plannedSteps: [{ name: "scan" }], stepsOpen: true });
    await expect(page.locator("#rp-strip-text")).toContainText("1 step done, more may start");
  });

  test("the waiting time is the step's wait, not the run's age", async ({ page }) => {
    const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
    await openLive(page, {
      startedAt: ago(600),
      nodes: [{ id: "pod-2", name: "approve-prod", type: "Suspend", phase: "RUNNING", startedAt: ago(20) }],
    });
    await expect(page.locator("#rp-strip-text")).toHaveText(/^Waiting for approval at approve-prod, [2-5]\ds\.$/);
  });

  for (const answer of ["Approve", "Reject"]) {
    test(`an open ${answer} dialog closes once the step stops waiting`, async ({ page }) => {
      const live = await openLive(page, {});
      await page.getByRole("button", { name: answer === "Approve" ? "Approve approve-prod" : "Reject" }).click();
      await expect(page.getByRole("alertdialog")).toBeVisible();
      await live.send({ awaitingStep: "", rejection: { by: "marco@example.com", at: new Date().toISOString(), steps: "approve-prod" } });
      await expect(page.getByRole("alertdialog")).toHaveCount(0);
      await expect(page.locator(".rp > .modal-error")).toHaveText("This step is no longer waiting for approval. Nothing was sent.");
      expect(live.m.resumes + live.m.terminates).toBe(0);
    });
  }

  test("an open Approve dialog for two steps closes once one of them is settled", async ({ page }) => {
    const gate = (name: string, phase = "RUNNING") => ({ id: "pod-" + name, name, type: "Suspend", phase });
    const live = await openLive(page, { awaitingStep: "approve-eu, approve-us", nodes: [gate("approve-eu"), gate("approve-us")] });
    await page.getByRole("button", { name: "Approve 2 steps" }).click();
    await expect(page.getByRole("alertdialog")).toBeVisible();
    await live.send({ awaitingStep: "approve-us", nodes: [gate("approve-eu", "SUCCEEDED"), gate("approve-us")] });
    await expect(page.getByRole("alertdialog")).toHaveCount(0);
    await expect(page.locator(".rp > .modal-error")).toHaveText("The steps waiting for approval have changed. Nothing was sent.");
    expect(live.m.resumes).toBe(0);
  });

  test("an open Cancel dialog closes when the queued run starts", async ({ page }) => {
    const live = await openLive(page, { phase: "QUEUED", awaitingStep: "", nodes: [] });
    await page.getByRole("button", { name: "Cancel run" }).click();
    await expect(page.getByRole("alertdialog")).toBeVisible();
    // A queued run is polled and sends no frames.
    await live.send({ phase: "RUNNING" });
    await expect(page.getByRole("alertdialog")).toHaveCount(0);
    await expect(page.locator(".rp > .modal-error")).toHaveText("The run has started, so it was not cancelled. Use Stop run.");
  });

  test("a rejected run that is still ending offers no Stop and waits for nobody", async ({ page }) => {
    const live = await openLive(page, {});
    await expect(page.getByRole("button", { name: "Stop run" })).toBeVisible();
    await live.send({ awaitingStep: "", rejection: { by: "marco@example.com", at: new Date().toISOString(), steps: "approve-prod" } });
    await expect(page.locator(".rp-step").filter({ hasText: "approve-prod" })).toContainText("Rejected");
    await expect(page.getByRole("button", { name: /^(Stop|Suspend) run/ })).toHaveCount(0);
  });
});

for (const size of [
  { width: 390, height: 844 },
  { width: 1366, height: 768 },
]) {
  test(`a refused approval is said clear of the screen edge at ${size.width}px`, async ({ page }) => {
    await page.setViewportSize(size);
    const { m } = await mock(page);
    m.resumeStatus = 409;
    await page.goto("/runs/" + RUN_ID);
    await page.getByRole("button", { name: "Approve approve-prod" }).click();
    await page.getByRole("alertdialog").getByRole("button", { name: /Approve/ }).click();
    const message = page.locator(".rp > .modal-error");
    await expect(message).toBeVisible();
    // The box spans the page, so measure where the words are.
    const edges = await message.evaluate((e) => {
      const r = document.createRange();
      r.selectNodeContents(e);
      const b = r.getBoundingClientRect();
      return { left: b.left, right: window.innerWidth - b.right };
    });
    expect(edges.left).toBeGreaterThanOrEqual(8);
    expect(edges.right).toBeGreaterThanOrEqual(8);
  });
}
