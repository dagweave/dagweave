// The control that puts a file on a run. It only offers the artifact
// arguments the workflow already declares, because the server refuses any other
// name the way Argo refuses a submit-time override that matched no artifact.
// Leaving a row empty is a real choice: that artifact keeps whatever source the
// workflow itself declares.
"use client";

import { useState } from "react";
import { useDialog } from "./useDialog";
import { LaunchFieldList } from "./LaunchFieldList";
import { launchDefaults, launchError, launchValues, type LaunchField } from "./launchParams";
import type { RunInputArtifact } from "./types";

// api/run_input_artifacts.go holds the real limit (maxUploadArtifactBytes); this
// copy exists so a 4 GB video is refused in the browser instead of on the wire.
// Keep them equal.
const MAX_UPLOAD_ARTIFACT_BYTES = 512 * 1024;

// api/run_input_handles.go's maxHandleUploadBytes, which is itself the connector's
// own MaxUploadBytes restated. It is per file, and it is what a file may weigh once
// there is a route that does not make it ride the run request. Keep equal.
const MAX_HANDLE_UPLOAD_BYTES = 3 * 1024 * 1024;

// api/run_input_artifacts.go's maxInputArtifactBytes, the fork and not the cap:
// a run heavier than this leaves the manifest for the cluster's store. Keep equal.
const MANIFEST_BYTES = 128 * 1024;

// One chosen file: what to show, what to send, and which way it will travel. The
// File itself is kept because a file bound for the store goes up as itself on its
// own route and not as base64 inside the run request.
type Attached = {
  file: File;
  fileName: string;
  bytes: number;
  base64: string;
  utf8: boolean;
};

// btoa wants a binary string, and String.fromCharCode(...bytes) on a 128 KiB
// array overflows the argument stack, so it goes in chunks. The decode is
// splitRunFiles' utf8.Valid read the same way: fatal throws on what Go rejects.
async function readFile(file: File): Promise<{ base64: string; utf8: boolean }> {
  const bytes = new Uint8Array(await file.arrayBuffer());
  let binary = "";
  for (let i = 0; i < bytes.length; i += 8192) {
    binary += String.fromCharCode(...bytes.subarray(i, i + 8192));
  }
  let utf8 = true;
  try {
    new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    utf8 = false;
  }
  return { base64: btoa(binary), utf8 };
}

function human(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KiB`;
  return `${Math.round((bytes / (1024 * 1024)) * 10) / 10} MiB`;
}

export function AttachInputsDialog({
  names,
  fields = [],
  where,
  note,
  onChangeWhere,
  onConnect,
  uploadsRefused,
  uploadRoute,
  onClose,
  onRun,
}: {
  names: string[];
  // The workflow's parameters, when the run is asked about them in the same dialog.
  fields?: LaunchField[];
  // Where the run goes, with a way to change it, when this dialog is the run's one stop.
  // null: no cluster is connected at all, and the dialog offers to connect one.
  where?: string | null;
  // Said above the buttons when that cluster has stopped answering.
  note?: string;
  onChangeWhere?: () => void;
  onConnect?: () => void;
  uploadsRefused: boolean;
  // Whether this install has the route that lets a file weigh itself; without it
  // everything still rides the run request and the 512 KiB is still the ceiling.
  uploadRoute: boolean;
  onClose: () => void;
  onRun: (
    inputArtifacts: Record<string, RunInputArtifact>,
    storeFiles: Record<string, File>,
    params?: Record<string, string>,
  ) => Promise<void>;
}) {
  const [values, setValues] = useState(() => launchDefaults(fields));
  const [touched, setTouched] = useState(false);
  const badField = fields.find((f) => launchError(f, values[f.param.name] ?? "") !== null);
  const badParam = badField !== undefined;
  const [attached, setAttached] = useState<Record<string, Attached>>({});
  const [error, setError] = useState<string | null>(null);
  const [running, setRunning] = useState(false);
  const dialog = useDialog(onClose);

  const chosen = Object.values(attached);
  const total = chosen.reduce((n, a) => n + a.bytes, 0);
  // splitRunFiles' fork, which both notes below hang on: smaller text stays on the manifest.
  const toStore =
    chosen.length > 0 && (chosen.some((a) => !a.utf8) || total > MANIFEST_BYTES);
  // Off the run request a file is bounded on its own and never weighs against the body.
  const byRoute = uploadRoute && toStore;
  const oversized = chosen.find((a) => a.bytes > MAX_HANDLE_UPLOAD_BYTES);
  const overCap = byRoute ? oversized !== undefined : total > MAX_UPLOAD_ARTIFACT_BYTES;

  async function choose(name: string, file: File | undefined) {
    setError(null);
    if (!file) {
      setAttached((prev) => {
        const next = { ...prev };
        delete next[name];
        return next;
      });
      return;
    }
    const { base64, utf8 } = await readFile(file);
    setAttached((prev) => ({
      ...prev,
      [name]: { file, fileName: file.name, bytes: file.size, base64, utf8 },
    }));
  }

  // A File always has a name here, and a browser that hands over an empty one
  // sends no filename and not a made-up one: the server then names the object
  // after the artifact argument.
  async function go() {
    setError(null);
    setRunning(true);
    const uploads: Record<string, RunInputArtifact> = {};
    const storeFiles: Record<string, File> = {};
    for (const [name, a] of Object.entries(attached)) {
      // Bound for the store on an install that has the route: the File goes, not its base64.
      if (byRoute) {
        storeFiles[name] = a.file;
        continue;
      }
      uploads[name] = a.fileName
        ? { filename: a.fileName, content: a.base64 }
        : { content: a.base64 };
    }
    try {
      await onRun(uploads, storeFiles, fields.length > 0 ? launchValues(fields, values) : undefined);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setRunning(false);
    }
  }

  return (
    <div
      className="confirm-overlay"
      onPointerDown={dialog.backdrop.onPointerDown}
      onClick={(e) => {
        e.stopPropagation();
        dialog.backdrop.onClick(e);
      }}
    >
      <div
        className="confirm-dialog attach-dialog"
        role="dialog"
        aria-modal="true"
        aria-label={names.length > 0 ? "Attach input files" : "Run parameters"}
        ref={dialog.panel}
        tabIndex={-1}
      >
        {where === null && onConnect && (
          <p className="attach-where">
            <span>No cluster connected yet</span>
            <button type="button" className="primary" onClick={onConnect}>
              Connect a cluster
            </button>
          </p>
        )}
        {where && onChangeWhere && (
          <p className="attach-where">
            <span>
              Runs on <strong>{where}</strong>
            </span>
            <button type="button" className="link-button" onClick={onChangeWhere}>
              Change
            </button>
          </p>
        )}
        {fields.length > 0 && (
          <>
            <h3 className="confirm-title">{names.length > 0 ? "Run settings" : "Run parameters"}</h3>
            <p className="confirm-body">Each parameter starts at the workflow's default. Change any for this run.</p>
            <div className="launch-fields">
              <LaunchFieldList
                fields={fields}
                values={values}
                touched={touched}
                onChange={(name, next) => {
                  setTouched(true);
                  setValues((v) => ({ ...v, [name]: next }));
                }}
              />
            </div>
          </>
        )}
        {names.length > 0 && (
          <h3 className="confirm-title">Attach input files</h3>
        )}
        {names.length > 0 && (
        <p className="confirm-body">
          This workflow takes {names.length === 1 ? "an input file" : "input files"}. Attach up to{" "}
          {uploadRoute ? `${human(MAX_HANDLE_UPLOAD_BYTES)} each` : `${human(MAX_UPLOAD_ARTIFACT_BYTES)} in total`},
          or leave one empty to use the source the workflow already sets.
        </p>
        )}
        {names.length > 0 && (
        <div className="attach-rows">
          {names.map((name) => (
            <label className="attach-row" key={name}>
              <span className="attach-name">{name}</span>
              <input
                type="file"
                onChange={(e) => void choose(name, e.target.files?.[0])}
              />
              {attached[name] && (
                <span className="attach-size">{human(attached[name].bytes)}</span>
              )}
            </label>
          ))}
        </div>
        )}
        {toStore && uploadsRefused && (
          <p className="attach-note attach-note-warn" id="attach-blocked">
            None of your clusters accept file uploads yet, so this run would fail. Ask
            whoever runs your cluster to turn on artifact uploads (
            <a
              href="https://docs.dagweave.com/connector/#connect-an-argo-workflows-instance"
              target="_blank"
              rel="noreferrer"
            >
              setup guide
            </a>
            ).
          </p>
        )}
        {toStore && !uploadsRefused && !uploadRoute && (
          <p className="attach-note">
            Files you attach are saved in this cluster&apos;s artifact store, and Dagweave
            never deletes them. Set lifecycle rules on the bucket to clear them out.
          </p>
        )}
        {toStore && !uploadsRefused && uploadRoute && (
          <p className="attach-note">
            Files you attach go straight to this cluster&apos;s artifact store, and Dagweave
            keeps no copy. This run goes to this cluster only, and you&apos;ll attach the{" "}
            {names.length === 1 ? "file" : "files"} again to re-run it.
          </p>
        )}
        {overCap && byRoute && oversized && (
          <p className="attach-error" id="attach-blocked">
            {oversized.fileName} is {human(oversized.bytes)}, over the{" "}
            {human(MAX_HANDLE_UPLOAD_BYTES)} limit for one file.
          </p>
        )}
        {overCap && !byRoute && (
          <p className="attach-error" id="attach-blocked">
            {human(total)} attached, over the {human(MAX_UPLOAD_ARTIFACT_BYTES)} limit for a run.
          </p>
        )}
        {error && <p className="attach-error">{error}</p>}
        {badField && !overCap && !(toStore && uploadsRefused) && (
          <p className="attach-note" id="attach-blocked">
            {(values[badField.param.name] ?? "").trim() === "" ? "Fill in" : "Fix"} {badField.param.name} first.
          </p>
        )}
        {note && (
          <p className="cluster-note" role="status">
            {note}
          </p>
        )}
        <div className="confirm-actions">
          <button type="button" onClick={onClose} disabled={running}>
            Cancel
          </button>
          <button
            className="primary"
            type="button"
            onClick={() => void go()}
            disabled={running || overCap || badParam || (toStore && uploadsRefused)}
            aria-describedby={overCap || badParam || (toStore && uploadsRefused) ? "attach-blocked" : undefined}
          >
            Run
          </button>
        </div>
      </div>
    </div>
  );
}
