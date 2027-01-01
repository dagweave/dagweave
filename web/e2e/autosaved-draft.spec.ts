import { test, expect } from "@playwright/test";
import { autosavedIR } from "./support/autosaved-draft";

// The helper must not hand back a draft saved before the container step was added.
test("autosavedIR waits for a draft that holds the container step", async ({ page }) => {
  // A same-origin page that does not run the app, so no autosave overwrites what is stored here.
  await page.goto("/api/examples");
  const store = (draft: unknown) =>
    page.evaluate((d) => localStorage.setItem("dagweave:draft:v1", d), JSON.stringify(draft));

  let returned = false;
  const waiting = autosavedIR(page).then((ir) => {
    returned = true;
    return ir;
  });
  // Nothing stored, a trigger alone, a step of another type and a container step with no image.
  for (const nodes of [
    undefined,
    [],
    [{ id: "n1", typeId: "git-checkout", config: { image: "alpine:3.20" } }],
    [{ id: "n1", typeId: "run-container", config: {} }],
  ]) {
    if (nodes) await store({ nodes, trigger: { kind: "manual", position: { x: 0, y: -170 } } });
    await page.waitForTimeout(1_200);
    expect(returned, JSON.stringify(nodes)).toBe(false);
  }

  const full = { nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }] };
  await store(full);
  expect(await waiting).toEqual(full);
});
