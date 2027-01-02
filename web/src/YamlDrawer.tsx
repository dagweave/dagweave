"use client";

import { useEffect, useRef, useState } from "react";
import { CodeEditor } from "./CodeEditor";
import { RunDownload } from "./RunDownload";
import type { WorkflowKind } from "./types";
import { copyText, downloadYaml, yamlFilename } from "./yamlActions";

type Props = {
  name: string;
  yaml: string;
  yamlError: string | null;
  yamlErrorDetail?: string | null;
  compiling: boolean;
  compileBusy: string | null;
  dark: boolean;
  // Opens the full YAML editor (versioned bundle + two-way edit) for power users.
  onOpenEditor: () => void;
  onClose: () => void;
  kind: WorkflowKind;
  onCompileToRun: () => Promise<string>;
};

// A read-only, right-side slide-out that answers "see the YAML this produces".
// It shows the live-compiled manifest on demand; the full editor (versioning,
// two-way edits) is one click away for those who need it.
export function YamlDrawer({
  name,
  yaml,
  yamlError,
  yamlErrorDetail,
  compiling,
  compileBusy,
  dark,
  onOpenEditor,
  onClose,
  kind,
  onCompileToRun,
}: Props) {
  const [copied, setCopied] = useState(false);
  const panelRef = useRef<HTMLElement>(null);

  // Focus moves into the drawer on open and goes back to what opened it on close.
  useEffect(() => {
    const opener = document.activeElement as HTMLElement | null;
    panelRef.current?.focus();
    return () => {
      if (opener?.isConnected) opener.focus();
    };
  }, []);

  // Close on Escape, matching the rest of the overlay surfaces.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [onClose]);

  async function copy() {
    await copyText(yaml);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1500);
  }

  return (
    <div className="yaml-drawer-wrap">
      <div className="yaml-drawer-scrim" onClick={onClose} />
      <aside className="yaml-drawer" role="dialog" aria-label="Workflow YAML" tabIndex={-1} ref={panelRef}>
        <div className="yaml-drawer-head">
          <div className="yaml-drawer-title">
            <h2>Your Argo YAML</h2>
            {yaml && !yamlError && (
              <p className="yaml-drawer-hint">
                Copy it or download it.
                {compiling ? " Compiling…" : ""}
              </p>
            )}
            {compileBusy && <p className="modal-notice">{compileBusy}</p>}
          </div>
          <button
            className="yaml-drawer-close"
            onClick={onClose}
            aria-label="Close"
          >
            ✕
          </button>
        </div>

        {yamlError ? (
          <div className="modal-error">
            <p>Fix the error on the canvas to see the YAML. {yamlError}</p>
            {yamlErrorDetail && (
              <details className="raw-detail">
                <summary>Details</summary>
                <pre>{yamlErrorDetail}</pre>
              </details>
            )}
          </div>
        ) : !yaml ? (
          <p className="yaml-drawer-empty">
            Add a step to see the YAML this workflow produces.
          </p>
        ) : (
          <CodeEditor value={yaml} readOnly dark={dark} />
        )}

        <RunDownload name={name} kind={kind} compile={onCompileToRun} ready={!!yaml && !yamlError} />

        <div className="yaml-drawer-actions">
          <button onClick={copy} disabled={!yaml || !!yamlError}>
            {copied ? "Copied" : "Copy"}
          </button>
          <button
            onClick={() => downloadYaml(yaml, yamlFilename(name))}
            disabled={!yaml || !!yamlError}
          >
            Download
          </button>
          <button className="yaml-drawer-editor" onClick={onOpenEditor}>
            Open full editor
          </button>
        </div>

      </aside>
    </div>
  );
}
