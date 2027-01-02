// Puts the cursor in the first box of the row an "Add" button is about to add under box.
export function focusNewRow(box: HTMLElement | null) {
  if (!box) return;
  const fields = () => [...box.querySelectorAll<HTMLElement>("input, select, textarea")];
  const before = new Set(fields());
  requestAnimationFrame(() => fields().find((f) => !before.has(f))?.focus());
}
