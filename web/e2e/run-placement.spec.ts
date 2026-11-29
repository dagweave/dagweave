import { test, expect, type Page } from "@playwright/test";

// E2E for the run view answering "why is this on staging when I asked for prod".
// The row names staging and stops, so without this line the answer only exists in
// the database.
//
// Two causes, and they must not read as one. A first choice that could not take
// the run gets the state that stopped it. One that could have taken it and was
// passed over on a measurement gets both waits, because that claim is otherwise
// unfalsifiable.

const AT = new Date(Date.now() - 60 * 1000).toISOString();

type Skip = {
  name: string;
  namespace: string;
  reason: string;
  podWaitSeconds?: number;
};

function placedRun(placement: {
  choice: number;
  name: string;
  namespace: string;
  podWaitSeconds?: number;
  // Optional here and required on the wire: the last case sends a body without it.
  skipped?: Skip[];
}) {
  return {
    id: "run-placed",
    workflowId: "wf",
    connectorId: "conn-staging",
    phase: "SUCCEEDED",
    source: "manual",
    startedAt: AT,
    finishedAt: AT,
    nodes: [],
    placement,
  };
}

async function openRun(page: Page, run: unknown) {
  await page.route("**/api/runs/run-placed", (route) => route.fulfill({ json: run }));
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/runs/run-placed");
  const dialog = page.locator(".modal.code");
  await expect(dialog.getByRole("heading", { name: "Run" })).toBeVisible();
  return dialog.locator(".run-placement");
}

// Drop the placement from the run view and this fails on the line never appearing.
test("a run whose first choice was full says the first choice could not take it", async ({
  page,
}) => {
  const line = await openRun(
    page,
    placedRun({
      choice: 2,
      name: "staging-cluster",
      namespace: "argo",
      skipped: [{ name: "prod-cluster", namespace: "argo", reason: "full" }],
    }),
  );

  await expect(line).toContainText("Ran on your 2nd choice, staging-cluster (argo).");
  await expect(line).toContainText(
    "prod-cluster (argo) — already running as much as this team runs at once",
  );
  // A ceiling is not a measurement, and a number here would be one nobody took.
  await expect(line).not.toContainText("median");
});

// Word a busier skip without its numbers and this fails on both of them.
test("a run that left a working cluster for a quieter one shows both waits", async ({
  page,
}) => {
  const line = await openRun(
    page,
    placedRun({
      choice: 2,
      name: "staging-cluster",
      namespace: "argo",
      podWaitSeconds: 12,
      skipped: [
        { name: "prod-cluster", namespace: "argo", reason: "busier", podWaitSeconds: 95 },
      ],
    }),
  );

  await expect(line).toContainText("Ran on your 2nd choice, staging-cluster (argo).");
  await expect(line).toContainText(
    "prod-cluster (argo) — pods here were waiting a median 95s for a node, against 12s where it ran",
  );
  // Prod could have taken this run: a refusal wording sends the reader after a fault that is not there.
  await expect(line).not.toContainText("already running as much as this team runs");
  await expect(line).not.toContainText("Unavailable");
});

// Show the skip anyway, on whatever wording, and this fails on the row appearing.
test("a cluster passed over with no measurement beside it makes no claim", async ({
  page,
}) => {
  const line = await openRun(
    page,
    placedRun({
      choice: 2,
      name: "staging-cluster",
      namespace: "argo",
      skipped: [{ name: "prod-cluster", namespace: "argo", reason: "busier" }],
    }),
  );

  await expect(line).toContainText("Ran on your 2nd choice, staging-cluster (argo).");
  await expect(line.locator(".run-placement-skip")).toHaveCount(0);
  await expect(line).not.toContainText("prod-cluster");
});

// Print the one wait it does have and this fails on the row, whatever the missing half renders as.
test("one wait without the other is half a comparison and is not shown", async ({
  page,
}) => {
  const line = await openRun(
    page,
    placedRun({
      choice: 2,
      name: "staging-cluster",
      namespace: "argo",
      skipped: [
        { name: "prod-cluster", namespace: "argo", reason: "busier", podWaitSeconds: 95 },
      ],
    }),
  );

  await expect(line).toContainText("Ran on your 2nd choice, staging-cluster (argo).");
  await expect(line.locator(".run-placement-skip")).toHaveCount(0);
  await expect(line).not.toContainText("95s");
});

// A body that declares the array and does not send it, which PlacementLine mapped over.
test("a placement with no skipped array renders instead of throwing", async ({ page }) => {
  const line = await openRun(
    page,
    placedRun({ choice: 2, name: "staging-cluster", namespace: "argo" }),
  );

  await expect(line).toContainText("Ran on your 2nd choice, staging-cluster (argo).");
  await expect(line.locator(".run-placement-skip")).toHaveCount(0);
  // The line itself, not the boundary standing in for the run view.
  await expect(page.locator(".modal.code")).not.toContainText("couldn't be shown");
});
