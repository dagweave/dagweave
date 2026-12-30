"use client";

import { useMemo } from "react";
import { lineDiff } from "./lineDiff";

// A line diff of two YAML documents, drawn like the WorkflowTemplate view's Changes from Git.
export function YamlDiff({ before, after, legend }: { before: string; after: string; legend: string }) {
  const rows = useMemo(() => lineDiff(before, after), [before, after]);
  return (
    <div className="wft-diff" role="region" aria-label="Changes from Git" tabIndex={0}>
      <p className="wft-diff-key">{legend}</p>
      {rows.map((r, i) =>
        "skipped" in r ? (
          <div key={i} className="wft-diff-skip">
            {r.skipped} unchanged lines
          </div>
        ) : (
          <div key={i} className={`wft-diff-line${r.op === "+" ? " wft-diff-add" : r.op === "-" ? " wft-diff-del" : ""}`}>
            <span className="wft-diff-op" aria-hidden={r.op === " "}>
              {r.op}
            </span>
            {r.text}
          </div>
        ),
      )}
    </div>
  );
}
