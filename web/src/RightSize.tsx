// One click from the run view to a step that asks for what it uses: the
// recommendation the run detail carries, the button that applies it where the
// template lives, and YAML to paste where Dagweave can't edit it.
import { useState } from "react";
import { api } from "./api";
import { copyText } from "./yamlActions";
import type { RightsizeResult, RunNode, RunRecommendation } from "./types";

// The first connector release that reports a step's peak. Set at release.
export const PEAK_CONNECTOR_VERSION = "0.14.0";

type Change = { field: "requests" | "limits"; key: "cpu" | "memory"; to: string };

const RESOURCE = { cpu: "CPU", memory: "memory" } as const;
const FIELD = { requests: "request", limits: "limit" } as const;

function changesOf(rec: RunRecommendation): Change[] {
  const out: Change[] = [];
  for (const field of ["requests", "limits"] as const) {
    for (const key of ["memory", "cpu"] as const) {
      const to = rec[field]?.[key];
      if (to) out.push({ field, key, to });
    }
  }
  return out;
}

function and(items: string[]): string {
  return items.length < 2
    ? (items[0] ?? "")
    : `${items.slice(0, -1).join(", ")} and ${items[items.length - 1]}`;
}

function actionLabel(changes: Change[]): string {
  return `Set ${and(changes.map((c) => `${RESOURCE[c.key]} ${FIELD[c.field]} to ${c.to}`))}`;
}

function nextRun(changes: Change[]): string {
  const amount = (c: Change) => `${c.to} of ${RESOURCE[c.key]}`;
  const asks = changes.filter((c) => c.field === "requests").map(amount);
  const caps = changes.filter((c) => c.field === "limits").map(amount);
  const parts = [asks.length ? `asks for ${and(asks)}` : "", caps.length ? `can use up to ${and(caps)}` : ""];
  return `the next run ${parts.filter(Boolean).join(" and ")}`;
}

function snippet(rec: RunRecommendation, changes: Change[]): string {
  const lines = [
    rec.templateRef
      ? `# WorkflowTemplate ${rec.templateRef.name}, template ${rec.template}`
      : `# template ${rec.template}`,
    "resources:",
  ];
  for (const field of ["requests", "limits"] as const) {
    const set = changes.filter((c) => c.field === field);
    if (set.length === 0) continue;
    lines.push(`  ${field}:`);
    for (const c of set) lines.push(`    ${c.key}: ${c.to}`);
  }
  return lines.join("\n");
}

function where(rec: RunRecommendation): string {
  const t = rec.target;
  if (!t) return "";
  if (t.git) return `Opens a pull request on ${t.git.repo} for ${t.git.path}.`;
  if (rec.templateRef) {
    return `Saves a new version of WorkflowTemplate ${t.name}. Every workflow that calls it gets the change.`;
  }
  return `Saves a new version of ${t.name}.`;
}

function Done({ rec, res, changes }: { rec: RunRecommendation; res: RightsizeResult; changes: Change[] }) {
  const name = rec.target?.name ?? "";
  if (res.outcome === "pull-request") {
    return (
      <span className="rightsize-done" role="status">
        Pull request opened:{" "}
        <a href={res.url} target="_blank" rel="noreferrer">
          {res.url}
        </a>
        . Once it&apos;s merged, {nextRun(changes)}.
      </span>
    );
  }
  if (res.outcome === "unchanged") {
    return (
      <span className="rightsize-done" role="status">
        {name} already asks for this, so nothing changed.
      </span>
    );
  }
  const next = nextRun(changes);
  return (
    <span className="rightsize-done" role="status">
      Saved a new version of {name}. {next[0].toUpperCase() + next.slice(1)}.
    </span>
  );
}

function Recommendation({ rec }: { rec: RunRecommendation }) {
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState<RightsizeResult | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [copied, setCopied] = useState<boolean | null>(null);
  const changes = changesOf(rec);
  const t = rec.target;
  if (changes.length === 0) return null;

  const apply = async () => {
    if (!t) return;
    setBusy(true);
    setError(null);
    try {
      setDone(
        await api.rightsize(t.workflowId, {
          template: t.template,
          requests: rec.requests,
          limits: rec.limits,
          baseVersion: t.version,
        }),
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const yaml = snippet(rec, changes);
  const copy = async () => {
    try {
      await copyText(yaml);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };

  return (
    <div className="rightsize" data-testid="rightsize">
      {t && done && <Done rec={rec} res={done} changes={changes} />}
      {t && !done && (
        <button
          type="button"
          className="primary rightsize-btn"
          onClick={() => void apply()}
          disabled={busy || !t.canApply}
          title={t.canApply ? where(rec) : t.reason}
        >
          {busy ? "Applying…" : actionLabel(changes)}
        </button>
      )}
      {!t && <span className="rightsize-lead">{actionLabel(changes)}</span>}
      {changes.map((c) => (
        <span key={`${c.field}-${c.key}`} className="connector-meta rightsize-basis">
          Peak {rec.basis.peak[c.key]} over the last {rec.basis.runs} runs, plus{" "}
          {rec.basis.headroomPct[c.key]}% headroom
        </span>
      ))}
      {t && !done && (
        <span className={`connector-meta rightsize-where${t.canApply ? "" : " rightsize-denied"}`}>
          {t.canApply ? where(rec) : t.reason}
        </span>
      )}
      {!t && (
        <>
          <span className="connector-meta rightsize-where">
            {rec.templateRef
              ? `Dagweave has no copy of WorkflowTemplate ${rec.templateRef.name} to edit, so set this where it's defined, under the template's container or script.`
              : "Dagweave can't edit where this template is defined, so set this there, under the template's container or script."}
          </span>
          <pre className="rightsize-snippet">{yaml}</pre>
          <button type="button" className="run-log-toggle" onClick={() => void copy()}>
            {copied ? "Copied" : "Copy YAML"}
          </button>
          {copied === false && (
            <span className="modal-error">
              Couldn&apos;t copy to the clipboard. Select the YAML and copy it yourself.
            </span>
          )}
        </>
      )}
      {error && <span className="modal-error">Couldn&apos;t apply it: {error}</span>}
    </div>
  );
}

// RightSize is what a step's resource line offers: the recommendation when the
// run detail carries one or, from a connector that sends only its last sample,
// why Dagweave can't say whether the step asks for too much.
export function RightSize({ node }: { node: RunNode }) {
  const r = node.resources;
  if (node.recommendation) return <Recommendation rec={node.recommendation} />;
  if (r?.usage && !r.peak && r.requests) {
    return (
      <span className="connector-meta rightsize-where" data-testid="rightsize-last-seen">
        Last seen is one sample, not the peak, so Dagweave can&apos;t tell whether this step asks
        for too much. Connector {PEAK_CONNECTOR_VERSION} and later report the peak.
      </span>
    );
  }
  return null;
}
