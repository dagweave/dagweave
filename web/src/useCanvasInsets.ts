"use client";

import { useEffect, useState } from "react";

// What the overlays leave of the canvas pane. The pane (.canvas-wrap) owns a custom property
// that the banners and Fit View both read, so nothing else positions itself against the top of the pane:
//   --notice-stack-h  the pane top to the bottom of .canvas-banners, 0 when the column is empty
// --canvas-inset-top is its calc() in App.css. The number is also returned, because
// Fit View takes pixels and not a custom property.

export type CanvasInsets = { top: number; width: number; height: number };

const NONE: CanvasInsets = { top: 0, width: 0, height: 0 };

export function useCanvasInsets(pane: HTMLElement | null): CanvasInsets {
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
      pane.style.setProperty("--notice-stack-h", `${notice}px`);
      const next = { top: notice, width: p.width, height: p.height };
      setInsets((prev) =>
        prev.top === next.top && prev.width === next.width && prev.height === next.height ? prev : next,
      );
    };
    const ro = new ResizeObserver(read);
    ro.observe(pane);
    if (banners) ro.observe(banners);
    read();
    return () => ro.disconnect();
  }, [pane]);

  return insets;
}
