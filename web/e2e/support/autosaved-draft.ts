import { expect, type Page } from "@playwright/test";

type Draft = Record<string, unknown> & { nodes?: { typeId?: string; config?: { image?: string } }[] };

// The app's own autosaved IR, so the graph served back is one it thinks is valid. The app saves
// on a delay, so the draft can still be the one from before the container step was added: wait
// for the one that holds it.
export async function autosavedIR(page: Page): Promise<Draft> {
  let draft: Draft = {};
  await expect
    .poll(async () => {
      draft = await page.evaluate(() => JSON.parse(localStorage.getItem("dagweave:draft:v1") ?? "{}"));
      return !!draft.nodes?.some((n) => n.typeId === "run-container" && n.config?.image);
    })
    .toBe(true);
  return draft;
}
