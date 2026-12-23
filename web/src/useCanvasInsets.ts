"use client";

import { useEffect, useState } from "react";

// What the overlays leave of the canvas pane. The pane (.canvas-wrap) owns two custom
// properties that the banners, the tour and Fit View all read, so nothing else positions
// itself against the top of the pane:
//   --notice-stack-h  the pane top to the bottom of .canvas-banners, 0 when the column is empty
//   --tour-h          the tour card's height plus 2 * var(--sp-6), 0 when the tour is closed
//   --canvas-inset-bottom  the checklist's row, 0 when it is gone
// --canvas-inset-top is their calc() in App.css. The numbers are also returned, because
// Fit View takes pixels and not a custom property.

const SP_6 = 16;
// The 32px pill plus 8px of air.
const CHECKLIST_ROW = 40;

export type CanvasInsets = { top: number; bottom: number; width: number; height: number };

const NONE: CanvasInsets = { top: 0, bottom: 0, width: 0, height: 0 };

export function useCanvasInsets(
  pane: HTMLElement | null,
  tour: HTMLElement | null,
  checklistMounted: boolean,
): CanvasInsets {
  const [insets, setInsets] = useState(NONE);

  useEffect(() => {
    if (!pane) return;
    const banners = pane.querySelector<HTMLElement>(".canvas-banners");
    const read = () => {
      const p = pane.getBoundingClientRect();
      // An empty column is still an 8px box of padding, and must not move anything.
      const notice =
        banners && banners.childElementCount > 0
          ? Math.max(0, banners.getBoundingClientRect().bottom - p.top)
          : 0;
      const tourH = tour ? tour.getBoundingClientRect().height + 2 * SP_6 : 0;
      const bottom = checklistMounted ? CHECKLIST_ROW : 0;
      pane.style.setProperty("--notice-stack-h", `${notice}px`);
      pane.style.setProperty("--tour-h", `${tourH}px`);
      pane.style.setProperty("--canvas-inset-bottom", `${bottom}px`);
      const next = { top: notice + tourH, bottom, width: p.width, height: p.height };
      setInsets((prev) =>
        prev.top === next.top && prev.bottom === next.bottom && prev.width === next.width && prev.height === next.height
          ? prev
          : next,
      );
    };
    const ro = new ResizeObserver(read);
    ro.observe(pane);
    if (banners) ro.observe(banners);
    if (tour) ro.observe(tour);
    read();
    return () => ro.disconnect();
  }, [pane, tour, checklistMounted]);

  return insets;
}
