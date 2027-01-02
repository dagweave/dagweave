"use client";

import { useState } from "react";
import { downloadYaml, yamlFilename } from "./yamlActions";
import type { WorkflowKind } from "./types";

type Props = {
  name: string;
  kind: WorkflowKind;
  // The canvas compiled as a Workflow, the only Argo kind dagweave run takes.
  compile: () => Promise<string>;
  ready: boolean;
  // Why the file would not match what is on screen, when it wouldn't.
  blocked?: string;
};

export function RunDownload({ name, kind, compile, ready, blocked }: Props) {
  const [saved, setSaved] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  if (kind === "Workflow" || !ready) return null;
  const file = yamlFilename(name).replace(/\.yaml$/, "-run.yaml");

  async function download() {
    if (blocked) return;
    setError(null);
    try {
      downloadYaml(await compile(), file);
      setSaved(file);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }

  return (
    <div className="run-download">
      <p>
        This is a {kind}, which <code>dagweave run</code> can&apos;t run. To run it on your machine, use Download to run.
      </p>
      <button onClick={() => void download()} aria-disabled={blocked ? true : undefined}>
        Download to run
      </button>
      {blocked && <p>{blocked}</p>}
      {saved && !blocked && (
        <p role="status">
          Run it with: <code>dagweave run {saved}</code>
        </p>
      )}
      {error && <p className="modal-error">{error}</p>}
    </div>
  );
}
