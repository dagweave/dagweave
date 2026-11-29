import { test, expect } from "@playwright/test";

// Bulk import has two doors. app.spec.ts covers pasting a multi-document YAML;
// this covers "Choose files...".
//
// onFilesChosen must copy the files out of the FileList before the handler runs
// e.target.value = "": clearing the value empties the live FileList, so an
// Array.from(list) inside the setFiles updater (which React runs later) would see
// nothing and Import all would stay greyed out.
function manifest(name: string) {
  return `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: ${name}
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: only
            template: echo
    - name: echo
      container:
        image: alpine:3.20
        command: [echo]
        args: ["hi"]`;
}

test("choosing files fills the list and imports them", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.getByRole("menuitem", { name: "Import" }).click();
  const modal = page.locator(".modal.code");
  await modal.getByRole("button", { name: "Save many as workflows" }).click();

  await modal.locator('input[type="file"]').setInputFiles([
    { name: "one.yaml", mimeType: "text/yaml", buffer: Buffer.from(manifest("chosen-one")) },
    { name: "two.yaml", mimeType: "text/yaml", buffer: Buffer.from(manifest("chosen-two")) },
  ]);

  // Both named, in the order picked, so a silent drop of one shows up.
  await expect(modal.locator(".import-file-list li")).toHaveCount(2);
  await expect(modal.locator(".import-file-list")).toContainText("one.yaml");
  await expect(modal.locator(".import-file-list")).toContainText("two.yaml");

  // A second pick appends rather than replacing, which is what clearing the input
  // value allows.
  await modal.locator('input[type="file"]').setInputFiles([
    { name: "three.yaml", mimeType: "text/yaml", buffer: Buffer.from(manifest("chosen-three")) },
  ]);
  await expect(modal.locator(".import-file-list li")).toHaveCount(3);

  await modal.getByRole("button", { name: "Import all" }).click();
  await expect(modal.locator(".import-results-head")).toContainText("Imported 3 of 3");
});
