"use client";

import { useEffect, useState } from "react";
import { api } from "./api";
import { fmtDuration } from "./runOverlay";
import { timeAgo } from "./timeAgo";
import type { Analysis, AnalysisCell, AnalysisStep, AnalysisTemplate } from "./types";

type Props = {
  onClose: () => void;
  // Opens a run, whose viewer shows what changed since the run before it.
  onOpenRun: (runId: string) => void;
};

const WINDOWS = [7, 14, 30];

// A p95 over a handful of runs is the slowest run under another name, so it waits for these.
const P95_MIN_SAMPLES = 5;

const CELL_GLYPH: Record<AnalysisCell, string> = {
  succeeded: "\u2713",
  failed: "\u2715",
  running: "\u2026",
  skipped: "\u2013",
  "": "",
};

function pct(rate: number): string {
  const p = rate * 100;
  // A rounded rate must not read 100% while a failure exists.
  return `${rate < 1 && p >= 99.5 ? 99 : Math.round(p)}%`;
}

function p95Text(t: { p95Sec: number; samples: number }): string {
  return t.samples >= P95_MIN_SAMPLES ? fmtDuration(t.p95Sec) : "\u2014";
}

function changeText(t: AnalysisTemplate): string {
  if (t.samples < P95_MIN_SAMPLES || t.baselineSamples < P95_MIN_SAMPLES || t.baselineP95Sec <= 0) return "\u2014";
  const d = Math.round((t.p95Sec / t.baselineP95Sec - 1) * 100);
  return `${d > 0 ? "+" : ""}${d}%`;
}

// The p95 of each slice of the window, as a line. Slices with too few timed runs leave a gap.
function P95Line({ t }: { t: AnalysisTemplate }) {
  const w = 120;
  const h = 28;
  const pts = t.series.map((p, i) => ({ i, v: p.samples > 0 ? p.p95Sec : null }));
  const vals = pts.flatMap((p) => (p.v == null ? [] : [p.v]));
  if (vals.length === 0) return <span className="an-muted">no timed runs</span>;
  const max = Math.max(...vals) || 1;
  const x = (i: number) => (pts.length > 1 ? (i / (pts.length - 1)) * (w - 4) + 2 : w / 2);
  const y = (v: number) => h - 3 - (v / max) * (h - 6);
  let d = "";
  let pen = false;
  for (const p of pts) {
    if (p.v == null) {
      pen = false;
      continue;
    }
    d += `${pen ? "L" : "M"}${x(p.i).toFixed(1)} ${y(p.v).toFixed(1)}`;
    pen = true;
  }
  return (
    <svg
      className={`an-line${t.regression ? " an-line-bad" : ""}`}
      width={w}
      height={h}
      viewBox={`0 0 ${w} ${h}`}
      role="img"
      aria-label={`p95 over time for ${t.workflowName}, peaking at ${fmtDuration(max)}`}
    >
      <path d={d} fill="none" stroke="currentColor" strokeWidth="1.5" />
      {pts.map((p) =>
        p.v == null ? null : <circle key={p.i} cx={x(p.i)} cy={y(p.v)} r="1.8" fill="currentColor" />,
      )}
    </svg>
  );
}

function StepTable({
  rows,
  empty,
  metric,
  onOpenRun,
  testId,
}: {
  rows: AnalysisStep[];
  empty: string;
  metric: (s: AnalysisStep) => string;
  onOpenRun: (id: string) => void;
  testId: string;
}) {
  if (rows.length === 0) return <p className="an-empty">{empty}</p>;
  return (
    <table className="an-table" data-testid={testId}>
      <thead>
        <tr>
          <th>Step</th>
          <th>Workflow</th>
          <th className="an-num">Runs</th>
          <th className="an-num">p50</th>
          <th className="an-num">p95</th>
          <th className="an-num">Failed</th>
          <th className="an-num">{testId === "an-flaky" ? "Flip rate" : "Samples"}</th>
          <th />
        </tr>
      </thead>
      <tbody>
        {rows.map((s) => (
          <tr key={s.workflowId + s.step} className="an-step-row">
            <td className="an-mono an-step">{s.step}</td>
            <td>{s.workflowName}</td>
            <td className="an-num">{s.runs}</td>
            <td className="an-num">{s.samples > 0 ? fmtDuration(s.p50Sec) : "\u2014"}</td>
            <td className="an-num">{s.samples > 0 ? fmtDuration(s.p95Sec) : "\u2014"}</td>
            <td className="an-num">{s.failures}</td>
            <td className="an-num">{metric(s)}</td>
            <td className="an-num">
              {s.latestRunId && (
                <button className="link-btn" onClick={() => onOpenRun(s.latestRunId!)}>
                  Latest run
                </button>
              )}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

export function AnalysisPage({ onClose, onOpenRun }: Props) {
  const [days, setDays] = useState(14);
  const [gridFor, setGridFor] = useState<string | undefined>(undefined);
  const [data, setData] = useState<Analysis | null>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let live = true;
    setFailed(false);
    api
      .analysis(days, gridFor)
      .then((a) => {
        if (live) setData(a);
      })
      .catch(() => {
        if (live) setFailed(true);
      });
    return () => {
      live = false;
    };
  }, [days, gridFor]);

  return (
    <div className="exec-fullscreen code an-page">
      <div className="code-header">
        <h2>Analysis</h2>
        <div className="code-actions">
          <div className="an-window" role="group" aria-label="Window">
            {WINDOWS.map((d) => (
              <button key={d} className={d === days ? "active" : ""} aria-pressed={d === days} onClick={() => setDays(d)}>
                {d} days
              </button>
            ))}
          </div>
          <button className="exec-back" onClick={onClose}>
            Back to editor
          </button>
        </div>
      </div>

      <div className="an-body">
        {failed && <p className="an-empty">The analysis could not be loaded.</p>}
        {!data && !failed && <p className="an-empty">Loading</p>}
        {data && (
          <>
            {data.truncated && (
              <p className="an-note">
                This window holds more runs than one read covers, so the oldest are left out of every figure below.
              </p>
            )}

            <section className="an-section" aria-labelledby="an-h-templates">
              <h3 id="an-h-templates">Templates</h3>
              <p className="an-hint">
                p95 over the last {data.days} days against the {data.days} before them. A p95 needs {P95_MIN_SAMPLES} timed
                runs in each window to be compared.
              </p>
              {data.templates.length === 0 ? (
                <p className="an-empty">No runs in this window.</p>
              ) : (
                <table className="an-table" data-testid="an-templates">
                  <thead>
                    <tr>
                      <th>Template</th>
                      <th className="an-num">Runs</th>
                      <th className="an-num">Success</th>
                      <th className="an-num">p95</th>
                      <th className="an-num">Before</th>
                      <th className="an-num">Change</th>
                      <th>p95 over time</th>
                      <th />
                    </tr>
                  </thead>
                  <tbody>
                    {data.templates.map((t) => (
                      <tr key={t.workflowId} className="an-template-row">
                        <td>
                          <span className="an-name">{t.workflowName}</span>
                          {t.regression && (
                            <span className="an-badge an-badge-bad" title="p95 rose against the window before">
                              Regression
                            </span>
                          )}
                        </td>
                        <td className="an-num">{t.runs}</td>
                        <td className="an-num">{t.runs - 0 > 0 ? pct(t.successRate) : "\u2014"}</td>
                        <td className="an-num an-p95">{p95Text({ p95Sec: t.p95Sec, samples: t.samples })}</td>
                        <td className="an-num">{p95Text({ p95Sec: t.baselineP95Sec, samples: t.baselineSamples })}</td>
                        <td className={`an-num${t.regression ? " an-bad" : ""}`}>{changeText(t)}</td>
                        <td>
                          <P95Line t={t} />
                        </td>
                        <td className="an-num">
                          {t.latestRunId && (
                            <button className="link-btn" onClick={() => onOpenRun(t.latestRunId!)}>
                              Latest run
                            </button>
                          )}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            </section>

            <section className="an-section" aria-labelledby="an-h-slow">
              <h3 id="an-h-slow">Slowest steps</h3>
              <p className="an-hint">Ranked by p95 over successful runs, ten at most.</p>
              <StepTable
                rows={data.slowestSteps}
                empty="No step has enough timed runs yet."
                metric={(s) => String(s.samples)}
                onOpenRun={onOpenRun}
                testId="an-slowest"
              />
            </section>

            <section className="an-section" aria-labelledby="an-h-flaky">
              <h3 id="an-h-flaky">Flaky steps</h3>
              <p className="an-hint">
                Steps whose outcome changed from the run before in at least {Math.round(data.flipThreshold * 100)}% of
                runs.
              </p>
              <StepTable
                rows={data.flakySteps}
                empty="No step is flipping between pass and fail."
                metric={(s) => pct(s.flipRate)}
                onOpenRun={onOpenRun}
                testId="an-flaky"
              />
            </section>

            <section className="an-section" aria-labelledby="an-h-clusters">
              <h3 id="an-h-clusters">Failures by error</h3>
              <p className="an-hint">Failed runs grouped by message, with numbers and ids set aside.</p>
              {data.failureClusters.length === 0 ? (
                <p className="an-empty">No failed runs in this window.</p>
              ) : (
                <ul className="an-clusters" data-testid="an-clusters">
                  {data.failureClusters.map((c) => (
                    <li key={c.message} className="an-cluster">
                      <span className="an-count">{c.count}</span>
                      <div>
                        <div className="an-mono an-msg">{c.message}</div>
                        <div className="an-muted">
                          {c.workflows.join(", ")}
                          {c.steps.length > 0 && ` \u00b7 ${c.steps.join(", ")}`} {"\u00b7"} last {timeAgo(c.lastSeen)}
                        </div>
                        <div className="an-runs">
                          {c.runIds.map((id) => (
                            <button key={id} className="link-btn" onClick={() => onOpenRun(id)}>
                              Open run {id.slice(0, 6)}
                            </button>
                          ))}
                        </div>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </section>

            <section className="an-section" aria-labelledby="an-h-grid">
              <div className="an-grid-head">
                <h3 id="an-h-grid">Runs by steps</h3>
                {data.templates.length > 0 && (
                  <label className="an-pick">
                    <span>Template</span>
                    <select
                      value={data.grid.workflowId}
                      onChange={(e) => setGridFor(e.target.value)}
                      aria-label="Template for the grid"
                    >
                      {data.templates.map((t) => (
                        <option key={t.workflowId} value={t.workflowId}>
                          {t.workflowName}
                        </option>
                      ))}
                    </select>
                  </label>
                )}
              </div>
              <p className="an-hint">One row per run, newest first. Open a run to see what changed since the one before.</p>
              {data.grid.runs.length === 0 ? (
                <p className="an-empty">No runs to lay out.</p>
              ) : (
                <div className="an-grid-scroll">
                  <table className="an-grid" data-testid="an-grid">
                    <thead>
                      <tr>
                        <th>Run</th>
                        {data.grid.steps.map((s) => (
                          <th key={s} className="an-grid-step" title={s}>
                            <span>{s}</span>
                          </th>
                        ))}
                      </tr>
                    </thead>
                    <tbody>
                      {data.grid.runs.map((r) => (
                        <tr key={r.id} className="an-grid-row">
                          <th scope="row">
                            <button className="link-btn" onClick={() => onOpenRun(r.id)} title={r.phase}>
                              {timeAgo(r.createdAt)}
                            </button>
                          </th>
                          {r.cells.map((c, i) => (
                            <td
                              key={i}
                              className={`an-cell an-cell-${c || "none"}`}
                              title={`${data.grid.steps[i]}: ${c || "not in this run"}`}
                              data-cell={c || "none"}
                            >
                              {CELL_GLYPH[c]}
                            </td>
                          ))}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>
          </>
        )}
      </div>
    </div>
  );
}
