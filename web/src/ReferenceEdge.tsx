"use client";

import { BaseEdge, getBezierPath, type EdgeProps } from "@xyflow/react";
import type { RFEdge } from "./graph";

// Beside an edge that already joins the same two steps, so both stay visible.
const BESIDE = 10;

// A dotted line for a step reading another step's output in an expression.
export function ReferenceEdge({
  sourceX,
  sourceY,
  targetX,
  targetY,
  sourcePosition,
  targetPosition,
  data,
  markerEnd,
}: EdgeProps<RFEdge>) {
  const dx = data?.beside ? BESIDE : 0;
  const [path] = getBezierPath({
    sourceX: sourceX + dx,
    sourceY,
    targetX: targetX + dx,
    targetY,
    sourcePosition,
    targetPosition,
  });
  return (
    <>
      <title>{data?.title}</title>
      <BaseEdge path={path} markerEnd={markerEnd} interactionWidth={14} />
    </>
  );
}
