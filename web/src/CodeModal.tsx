"use client";

import { useEffect, useRef, useState } from "react";
import { RunDownload } from "./RunDownload";
import { ApiError } from "./api";
import type { WorkflowKind } from "./types";
import { copyText, downloadYaml, yamlFilename } from "./yamlActions";
import { useDialog } from "./useDialog";
import { CodeEditor } from "./CodeEditor";

type Props = {
  name: string;
  yaml: string;
  yamlError: string | null;
  compiling: boolean;
  compileBusy: string | null;
  dark: boolean;
  // Answers with the keys the workflow didn't keep, or null when that can't be told.
  onApply: (yaml: string) => Promise<string[] | null>;
  // Someone who may read the YAML but not change the workflow.
  readOnly?: boolean;
  kind: WorkflowKind;
  onCompileToRun: () => Promise<string>;
  // Fetches the versioned-WorkflowTemplate export bundle (mode=registry). It
  // writes vN rows server-side, so it is only called on demand: when this modal opens
  // in the default "versioned" view or the user toggles back to it, never on the
  // live compile loop.
  onDecompose: () => Promise<string>;
  onClose: () => void;
};

// The "resulting code" view: the generated Argo YAML in a full code editor.
//
// Two views, toggled in the header:
//   - Single file (default): the single-doc form. Two-way: editing it decompiles
//     back onto the canvas. While the user is editing (dirty), we stop mirroring
//     the live-compiled output so it doesn't fight their cursor; "Discard my YAML
//     edits" restores the workflow as it was before the first edit.
//   - Split into templates: the export bundle, with each reusable step split into a
//     standalone vN WorkflowTemplate the root references. Read-only: you export
//     it and cannot edit the bundle back onto the canvas.
export function CodeModal({
  name,
  yaml,
  yamlError,
  compiling,
  compileBusy,
  dark,
  onApply,
  readOnly,
  kind,
  onCompileToRun,
  onDecompose,
  onClose,
}: Props) {
  const dialog = useDialog(onClose);
  const [view, setView] = useState<"versioned" | "megaworkflow">("megaworkflow");
  const [text, setText] = useState(yaml);
  const [dirty, setDirty] = useState(false);
  const [copied, setCopied] = useState(false);
  const [applyError, setApplyError] = useState<string | null>(null);
  const [applyDetail, setApplyDetail] = useState<string | null>(null);
  // True from a keystroke until the canvas holds it.
  const [unapplied, setUnapplied] = useState(false);
  const edits = useRef(0);
  const [dropped, setDropped] = useState<string[] | null>([]);
  const timer = useRef<number | undefined>(undefined);
  // The YAML before the first edit, and whether any edit has been sent to the canvas.
  const baseline = useRef<string | null>(null);
  const applied = useRef(false);

  // The versioned bundle, fetched on demand.
  const [bundle, setBundle] = useState("");
  const [decomposing, setDecomposing] = useState(false);
  const [decomposeError, setDecomposeError] = useState<string | null>(null);

  // Mirror the live-compiled megaworkflow YAML until the user starts editing.
  useEffect(() => {
    if (!dirty) setText(yaml);
  }, [yaml, dirty]);

  // Fetch the versioned bundle when this view is active. Keyed on the view only
  // (plus a fetch when the workflow first compiles cleanly) and not on every `yaml`
  // change, so leaving the modal open while editing doesn't spam the registry.
  // Re-open or toggle to refresh.
  useEffect(() => {
    if (view !== "versioned") return;
    if (yamlError) {
      setBundle("");
      return;
    }
    let alive = true;
    setDecomposing(true);
    onDecompose()
      .then((y) => {
        if (!alive) return;
        setBundle(y);
        setDecomposeError(null);
      })
      .catch((e) => {
        if (!alive) return;
        setDecomposeError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => {
        if (alive) setDecomposing(false);
      });
    return () => {
      alive = false;
    };
    // onDecompose is a fresh closure each render; we intentionally fetch on view
    // change / error-clear only, not on its identity.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, yamlError]);

  function failed(e: unknown) {
    setApplyError(e === null ? null : e instanceof Error ? e.message : String(e));
    setApplyDetail(e instanceof ApiError ? (e.detail ?? null) : null);
  }

  function onEdit(v: string) {
    if (!dirty) baseline.current = yaml;
    setText(v);
    setDirty(true);
    setUnapplied(true);
    const edit = ++edits.current;
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => {
      applied.current = true;
      onApply(v)
        .then((keys) => {
          failed(null);
          setDropped(keys);
          if (edit === edits.current) setUnapplied(false);
        })
        .catch(failed);
    }, 600);
  }

  // Edits apply to the canvas as they are typed, so discarding them has to put
  // the pre-edit workflow back on the canvas too, not just reset this text.
  function revert() {
    window.clearTimeout(timer.current);
    const before = baseline.current ?? yaml;
    edits.current++;
    setUnapplied(false);
    failed(null);
    setDropped([]);
    setText(before);
    setDirty(false);
    if (!applied.current) return;
    applied.current = false;
    onApply(before).catch(failed);
  }

  const versioned = view === "versioned";
  const shown = versioned ? bundle : text;

  async function copy() {
    await copyText(shown);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1500);
  }

  // The megaworkflow view is two-way editable, but only when it compiles: while
  // the workflow has an error the shown YAML is the last valid version, so
  // editing it back would apply stale content. The versioned bundle is always
  // read-only (export target, not an edit surface).
  const editable = !versioned && !yamlError && !readOnly;

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div className="modal code" ref={dialog.panel} tabIndex={-1} role="dialog" aria-modal="true" aria-label="Workflow YAML" onClick={(e) => e.stopPropagation()}>
        <div className="code-header">
          <h2>Workflow YAML</h2>
          <div className="code-view-toggle" role="group" aria-label="YAML form">
            <button
              className={!versioned ? "active" : ""}
              onClick={() => setView("megaworkflow")}
            >
              Single file (editable)
            </button>
            <button
              className={versioned ? "active" : ""}
              onClick={() => setView("versioned")}
            >
              Split into WorkflowTemplates (read-only)
            </button>
          </div>
          <div className="code-actions">
            {dirty && !versioned && (
              <button onClick={revert}>Discard my YAML edits</button>
            )}
            <button onClick={copy} disabled={!shown}>
              {copied ? "Copied" : "Copy"}
            </button>
            <button
              onClick={() => downloadYaml(shown, yamlFilename(name))}
              disabled={!shown}
            >
              Download
            </button>
            <button onClick={onClose}>Close</button>
          </div>
        </div>

        <RunDownload
          name={name}
          kind={kind}
          compile={onCompileToRun}
          ready={!!yaml && !yamlError}
          blocked={unapplied ? "Apply your changes first." : undefined}
        />

        {versioned ? (
          decomposeError ? (
            <p className="modal-error">
              Can't split this workflow into WorkflowTemplates: {decomposeError}
            </p>
          ) : yamlError ? (
            <p className="modal-error">
              Fix the error on the canvas to split this workflow into WorkflowTemplates. (
              {yamlError})
            </p>
          ) : (
            <p className="code-hint">
              Each reusable step becomes its own versioned WorkflowTemplate. Commit
              these if you push one file per WorkflowTemplate.
              {decomposing ? " Building…" : ""}
            </p>
          )
        ) : applyError ? (
          <div className="modal-error">
            <p>Can't apply edits: {applyError}</p>
            {applyDetail && (
              <details className="raw-detail">
                <summary>Details</summary>
                <pre>{applyDetail}</pre>
              </details>
            )}
          </div>
        ) : yamlError ? (
          <p className="modal-error">
            This is the last valid YAML. Fix the error on the canvas to edit it
            here. ({yamlError})
          </p>
        ) : (
          <p className="code-hint">
            Edits apply to the canvas as you type. Ctrl-F to search.
            {compiling ? " Compiling…" : ""}
          </p>
        )}

        {!versioned && !applyError && (dropped === null || dropped.length > 0) && (
          <p className="modal-notice" role="status">
            {dropped === null
              ? "Applied, but it doesn't compile yet, so Dagweave couldn't check that every key was kept."
              : `Applied, but Dagweave doesn't keep these keys, so they're gone from the workflow: ${dropped.join(", ")}`}
          </p>
        )}

        {compileBusy && <p className="modal-notice">{compileBusy}</p>}

        <CodeEditor
          value={shown}
          onChange={editable ? onEdit : undefined}
          readOnly={!editable}
          dark={dark}
        />
      </div>
    </div>
  );
}
