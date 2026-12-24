import { expect, test } from "@playwright/test";

// A step whose log is longer than the tail the view opens with. The view has to say
// it is a tail, let the reader page back, and hand over the whole log as a file.
// The server side is api/full_log_test.go; here the log API is mocked.

const RUN_ID = "full-log-run";
const NEWEST = Array.from({ length: 5000 }, (_, i) => `line ${String(7000 + i).padStart(5, "0")}`);
const OLDER = Array.from({ length: 7000 }, (_, i) => `line ${String(i).padStart(5, "0")}`);
const WHOLE = [...OLDER, ...NEWEST].join("\n") + "\n";

test("a long step log says it is a tail, pages back, and downloads whole", async ({ page }) => {
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: {
        id: RUN_ID,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "SUCCEEDED",
        nodes: [{ id: "pod-1", name: "go-test", phase: "SUCCEEDED" }],
      },
    }),
  );
  const asked: string[] = [];
  await page.route(`**/api/runs/${RUN_ID}/nodes/pod-1/logs**`, (route) => {
    const url = new URL(route.request().url());
    asked.push(url.search);
    if (url.searchParams.has("download")) {
      return route.fulfill({
        contentType: "text/plain; charset=utf-8",
        headers: { "Content-Disposition": 'attachment; filename="pod-1.log"' },
        body: WHOLE,
      });
    }
    if (url.searchParams.get("before") === "1700000000000000001") {
      return route.fulfill({ json: { kind: "content", nodeId: "pod-1", content: OLDER.slice(-1000).join("\n") } });
    }
    return route.fulfill({
      json: {
        kind: "content",
        nodeId: "pod-1",
        content: NEWEST.join("\n"),
        earlier: "1700000000000000001",
      },
    });
  });
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto(`/runs/${RUN_ID}?tab=overview`);
  const modal = page.locator(".rp-main");
  await modal.getByRole("button", { name: /go-test/ }).click();

  const cut = modal.getByTestId("run-log-cut");
  await expect(cut).toContainText("Showing the last 5,000 lines, not the whole log.");
  await expect(modal.locator(".log-line").first()).toHaveText("line 07000");

  // The tail opened at its maximum, so what is left is paging back.
  await modal.getByRole("button", { name: "Load up to 5,000 lines" }).click();
  await modal.getByRole("button", { name: "Load earlier lines" }).click();
  await expect(modal.locator(".log-line").first()).toHaveText("line 06000");
  await expect(modal.locator(".log-line")).toHaveCount(6000);
  expect(asked.some((s) => s.includes("before=1700000000000000001"))).toBe(true);

  // A browser download is not routed through the page's mocks, so the link is checked
  // for what it asks the server and the body for what the server answers with.
  const link = modal.getByRole("link", { name: "Download full log" });
  await expect(link).toHaveAttribute("download", "");
  const href = await link.getAttribute("href");
  expect(href).toBe(`/api/runs/${RUN_ID}/nodes/pod-1/logs?download=1`);
  const text = await page.evaluate(async (u) => (await fetch(u!)).text(), href);
  expect(text.split("\n").filter(Boolean)).toHaveLength(12000);
  expect(text.startsWith("line 00000\n")).toBe(true);
});
