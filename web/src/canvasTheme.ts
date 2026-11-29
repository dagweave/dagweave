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
  nodeColor: "var(--border-strong)",
  nodeStrokeColor: "transparent",
  maskColor: "var(--minimap-mask)",
};
