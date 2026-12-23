import { BackgroundVariant } from "@xyflow/react";

// Shared by the main canvas and the subflow drill-in so the two render alike.
// The colours are theme tokens from index.css, which cover light and dark;
// React Flow's own minimap defaults are fixed greys that ignore them.

export const canvasBackgroundProps = {
  variant: BackgroundVariant.Dots,
  gap: 20,
  size: 1.4,
};

export const canvasMiniMapProps = {
  pannable: true,
  zoomable: true,
  // Not --border-strong: that is the colour of a card's outline, 1.5:1 against the map's
  // surface in light and 1.7:1 in dark, so the map read as a washed-out blank. --text-faint
  // is the quietest token that still clears the 3:1 a graphic needs.
  nodeColor: "var(--text-faint)",
  nodeStrokeColor: "transparent",
  maskColor: "var(--minimap-mask)",
};
