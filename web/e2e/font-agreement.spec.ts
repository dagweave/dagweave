import { test, expect, type Page } from "@playwright/test";

// The browser running this file is not the browser CI runs it in: nixpkgs#chromium on
// a laptop, Chrome for Testing inside the playwright image on the e2e node, two majors
// apart and moved by two pins neither of which can see the other. They draw the app the
// same only because that image's own apt line installs fonts-dejavu-core. The widths
// below are the agreement written down, measured on both sides. Most bare generics do
// not agree, which is why the second test refuses a family nobody has measured.

const SAMPLE = "abcdefghijklmnopqrstuvwxyz".repeat(2);

// The families the app draws text with, and the width DejaVu gives each at 16px.
const AGREED: Record<string, number> = {
  "var(--font-mono)": 500.9063,
  "var(--font-sans)": 468.6719,
  "var(--mono, monospace)": 500.9063,
  monospace: 500.9063,
};

// DejaVu at 16px/normal. WenQuanYi, the face the image falls back to, gives 20.
const LINE_BOX = 19;

// The whole set a rule may name. The Inter stack is the pre-auth brand and is the one
// entry with no width above: it ships from public/fonts, so it is the same face in
// both environments, but it has not been measured on the e2e node.
const MEASURED = [
  "inherit",
  "inter",
  "inter,system-ui,-apple-system,segoe ui,roboto,sans-serif",
  "monospace",
  "var(--font-mono)",
  "var(--font-mono,monospace)",
  "var(--font-sans)",
  "var(--font-sans,inherit)",
  "var(--mono,monospace)",
];

function measure(page: Page, stacks: string[]) {
  return page.evaluate(
    ({ stacks, sample }) => {
      const probe = document.createElement("span");
      probe.textContent = sample;
      probe.style.position = "absolute";
      probe.style.whiteSpace = "pre";
      probe.style.fontSize = "16px";
      probe.style.lineHeight = "normal";
      document.body.appendChild(probe);
      const out: Record<string, { width: number; lineBox: number }> = {};
      for (const stack of stacks) {
        probe.style.fontFamily = stack;
        const box = probe.getBoundingClientRect();
        out[stack] = {
          width: Math.round(box.width * 10000) / 10000,
          lineBox: box.height,
        };
      }
      probe.remove();
      return out;
    },
    { stacks, sample: SAMPLE },
  );
}

test("the face behind every font variable is the one both browsers measured", async ({
  page,
}) => {
  await page.goto("/");
  const got = await measure(page, Object.keys(AGREED));
  for (const [stack, width] of Object.entries(AGREED)) {
    expect(got[stack], `${stack} is no longer DejaVu, or is no longer this DejaVu`).toEqual({
      width,
      lineBox: LINE_BOX,
    });
  }
});

test("no rule reaches its face by a family nobody has measured", async ({ page }) => {
  await page.goto("/");
  const declared = await page.evaluate(() => {
    const found = new Set<string>();
    const walk = (rules: CSSRuleList) => {
      for (const rule of Array.from(rules)) {
        const family = (rule as CSSStyleRule).style?.fontFamily;
        // Quoting and spacing are the minifier's business, so only the names are kept.
        if (family) {
          found.add(
            family
              .replace(/["']/g, "")
              .replace(/\s*,\s*/g, ",")
              .replace(/\s+/g, " ")
              .trim()
              .toLowerCase(),
          );
        }
        const nested = (rule as CSSGroupingRule).cssRules;
        if (nested) walk(nested);
      }
    };
    for (const sheet of Array.from(document.styleSheets)) {
      // No cross-origin sheet is expected, but a throw here is still not ours to fail on.
      try {
        walk(sheet.cssRules);
      } catch {
        continue;
      }
    }
    return Array.from(found).sort();
  });
  // A subset of the set: CodeMirror mounts its base theme when an editor opens.
  expect(
    declared.filter((family) => !MEASURED.includes(family)),
    "measure it in both browsers before it can carry a layout assertion",
  ).toEqual([]);
});
