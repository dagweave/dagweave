"use client";

import { useMemo, useState } from "react";
import type { WorkflowParam } from "./types";
import { SourcePicker } from "./SourcePicker";
import {
  parseSampleObject,
  prefillTestParams,
  unusedSampleKeys,
} from "./testRunPrefill";

// Where the sample record comes from: a pasted JSON blob (the v1 core) or an item
// picked from a connected data source. Both feed the same
// name-match prefill path, so "source" is just a different way to fill the sample.
type SampleMode = "paste" | "source";

type Props = {
  // The workflow's declared parameters, the only things a test run can vary.
  params: WorkflowParam[];
  // The files it takes, which Run test asks for before it starts.
  files?: string[];
  // The sample text to seed the textarea with, so "edit sample & re-test" reopens
  // the panel on the last sample and not a blank box.
  initialSample: string;
  // Launch a real test run with the resolved name->value params, and remember the
  // sample text for the next iteration. The parent handles connector selection,
  // dispatch (source "test") and opening the live overlay. It returns a promise that
  // rejects when the dispatch is rejected, so the panel can surface why inline
  // instead of the run silently failing.
  onRun: (
    paramMap: Record<string, string>,
    sampleText: string,
  ) => void | Promise<void>;
  // The cluster and namespace the test goes to, as a phrase; null when none is online.
  target: string | null;
  onChangeTarget: () => void;
  // Offered in place of Change when no cluster is connected at all.
  onConnect?: () => void;
  onClose: () => void;
  onOpenParameters: () => void;
  onAddSource?: () => void;
};

// TestRunPanel is the one-click "test with sample data" drawer:
// it opens ready to run. The workflow's declared parameters are pre-filled from their
// declared defaults, and a paramless workflow runs as-is. "Run test" launches a
// real run, labelled a test, reusing the existing run plumbing (the parent feeds the
// returned run id into the same canvas overlay a manual run uses). Pasting a sample
// record is an optional override tucked behind a disclosure: valid JSON prefills the
// matching params by name; an empty box never blocks the run.
export function TestRunPanel({
  params,
  files = [],
  initialSample,
  onRun,
  target,
  onChangeTarget,
  onConnect,
  onClose,
  onOpenParameters,
  onAddSource,
}: Props) {
  const [sample, setSample] = useState(initialSample);
  // Whether the optional "paste a sample record" disclosure is expanded. Auto-open
  // when the panel reopens on a remembered sample, so "edit sample & re-test" lands
  // straight on it and does not hide the sample the user just tweaked.
  const [showSample, setShowSample] = useState(initialSample.trim() !== "");
  // Which sample-source tab is active inside the disclosure: paste JSON, or pick
  // from a connected source. Defaults to paste (the always-available path).
  const [mode, setMode] = useState<SampleMode>("paste");
  // Inline value edits, keyed by param name. Cleared when the sample text changes so
  // the table re-derives cleanly from the new sample.
  const [overrides, setOverrides] = useState<Record<string, string>>({});
  // A rejected dispatch: the server's message for why
  // the test run didn't start, shown inline so the panel never sits silent. Cleared
  // on the next attempt and whenever the sample changes.
  const [runError, setRunError] = useState<string | null>(null);
  // In-flight dispatch, so Run test shows progress and can't be double-fired.
  const [dispatching, setDispatching] = useState(false);

  const parsed = useMemo(() => parseSampleObject(sample), [sample]);
  const sampleObj = parsed.obj ?? {};
  const rows = useMemo(
    () => prefillTestParams(params, parsed.obj ?? {}),
    [params, parsed],
  );
  const unused = useMemo(
    () => unusedSampleKeys(params, parsed.obj ?? {}),
    [params, parsed],
  );

  const fieldCount = Object.keys(sampleObj).length;
  // An empty sample box is valid (every param falls back to its default), so only a
  // genuinely-typed, malformed sample blocks the run.
  const jsonValid = parsed.error === null;

  const resolvedValue = (name: string, base: string) =>
    overrides[name] !== undefined ? overrides[name] : base;

  const onChangeSample = (text: string) => {
    setSample(text);
    setOverrides({});
    setRunError(null);
  };

  // A picked source item drops the user into the paste/map state: its
  // fields become the sample record, so the param table pre-fills through the exact
  // same name-match path a pasted sample uses. Switch back to the paste tab so the
  // filled sample is visible and editable, identical from there on.
  const onPickSourceItem = (fields: Record<string, unknown>) => {
    setSample(JSON.stringify(fields, null, 2));
    setOverrides({});
    setRunError(null);
    setMode("paste");
  };

  const run = async () => {
    if (!jsonValid || dispatching) return;
    const paramMap: Record<string, string> = {};
    for (const r of rows) paramMap[r.name] = resolvedValue(r.name, r.value);
    setRunError(null);
    setDispatching(true);
    try {
      await onRun(paramMap, sample);
    } catch (e) {
      // The dispatch was rejected (e.g. HTTP 400 "step needs a source connected…").
      // Surface the server's reason right here: the run never started.
      setRunError(e instanceof Error ? e.message : String(e));
    } finally {
      setDispatching(false);
    }
  };

  return (
    <aside className="test-run-panel" aria-label="Test with sample data">
      <div className="trp-head">
        <span className="trp-title">Test with sample data</span>
        <button className="trp-close" aria-label="Close test panel" onClick={onClose}>
          ✕
        </button>
      </div>

      <div className="trp-body">
        <p className="trp-note">
          <strong>Heads up.</strong> A test run is a real run on{" "}
          {target ? "the cluster below" : "your cluster"}, so it can change real data. It doesn&apos;t count toward this workflow&apos;s
          health.
        </p>

        {files.length > 0 && (
          <p className="trp-files">
            It also takes {files.length === 1 ? "a file" : `${files.length} files`}:{" "}
            {files.join(", ")}. Run test asks you to attach{" "}
            {files.length === 1 ? "it" : "them"}.
          </p>
        )}

        {params.length === 0 ? (
          <div className="trp-empty">
            <p>
              This workflow has no parameters, so the test runs it as it is.
              Click <strong>Run test</strong> below.
            </p>
            <p>
              To vary a run, add a parameter and reference it with{" "}
              <code>{"{{workflow.parameters.<name>}}"}</code>.
            </p>
            <button className="trp-link" onClick={onOpenParameters}>
              Add a parameter
            </button>
          </div>
        ) : (
          <>
            <div className="trp-params-head">
              Values for this test
            </div>
            <div className="trp-rows">
              {rows.map((r) => {
                const value = resolvedValue(r.name, r.value);
                return (
                <div
                  className={`trp-row${r.source === "sample" && value === r.value ? " trp-row-filled" : ""}`}
                  key={r.name}
                >
                  <span className="trp-row-name" title={r.name}>
                    {r.name}
                  </span>
                  <input
                    className="trp-row-value"
                    aria-label={r.name}
                    aria-describedby={`trp-src-${r.name}`}
                    value={value}
                    onChange={(e) =>
                      setOverrides((o) => ({ ...o, [r.name]: e.target.value }))
                    }
                  />
                  <span
                    id={`trp-src-${r.name}`}
                    className={`trp-row-src trp-src-${value !== "" && value === r.value ? r.source : "other"}`}
                  >
                    {value === ""
                      ? "empty"
                      : value !== r.value
                        ? "typed"
                        : r.source === "sample"
                          ? "from sample"
                          : "default"}
                  </span>
                </div>
                );
              })}
            </div>

            <div className="trp-advanced">
              <button
                type="button"
                className="trp-advanced-toggle"
                aria-expanded={showSample}
                onClick={() => setShowSample((s) => !s)}
              >
                {showSample ? "▾" : "▸"} Advanced: use a sample record
              </button>
              {showSample && (
                <div className="trp-advanced-body">
                  <div className="trp-source-tabs" role="tablist">
                    <button
                      type="button"
                      role="tab"
                      aria-selected={mode === "paste"}
                      className={`trp-tab${mode === "paste" ? " active" : ""}`}
                      onClick={() => setMode("paste")}
                    >
                      Paste a sample
                    </button>
                    <button
                      type="button"
                      role="tab"
                      aria-selected={mode === "source"}
                      className={`trp-tab${mode === "source" ? " active" : ""}`}
                      onClick={() => setMode("source")}
                    >
                      From a connected source
                    </button>
                  </div>
                  {mode === "paste" ? (
                    <>
                      <label className="trp-label" htmlFor="trp-sample">
                        Paste a sample record, like a database row or an event.
                        Fields that match a parameter name fill it in.
                      </label>
                      <textarea
                        id="trp-sample"
                        className="trp-sample"
                        spellCheck={false}
                        value={sample}
                        placeholder={'{\n  "region": "eu-west"\n}'}
                        onChange={(e) => onChangeSample(e.target.value)}
                      />
                      {sample.trim() !== "" && (
                        <div
                          className={`trp-json-status${jsonValid ? "" : " trp-json-bad"}`}
                        >
                          {jsonValid
                            ? `✓ Valid JSON · ${fieldCount} field${fieldCount === 1 ? "" : "s"}`
                            : `✗ ${parsed.error}`}
                        </div>
                      )}
                      {unused.length > 0 && (
                        <div className="trp-unused">
                          ⚠ This workflow doesn&apos;t use these fields:{" "}
                          {unused.join(", ")}
                        </div>
                      )}
                    </>
                  ) : (
                    <SourcePicker onPick={onPickSourceItem} onAddSource={onAddSource} />
                  )}
                </div>
              )}
            </div>
          </>
        )}
      </div>

      {runError && (
        <div className="trp-run-error" role="alert">
          <span className="run-error-mark" aria-hidden="true">
            ✗
          </span>
          <div className="run-error-body">
            <strong>Test run didn't start</strong>
            <div className="run-error-msg">{runError}</div>
          </div>
          <button
            className="run-error-dismiss"
            onClick={() => setRunError(null)}
            aria-label="Dismiss"
            title="Dismiss"
          >
            ×
          </button>
        </div>
      )}

      <div className="trp-target">
        {target ? (
          <>
            Runs on <strong>{target}</strong>, the same place Run uses.{" "}
          </>
        ) : onConnect ? (
          "Connect a cluster to run this. "
        ) : (
          "No cluster is online. Run test will ask you to connect one. "
        )}
        {!target && onConnect ? (
          <button type="button" className="primary" onClick={onConnect}>
            Connect a cluster
          </button>
        ) : (
          <button type="button" className="trp-link" onClick={onChangeTarget}>
            Change
          </button>
        )}
      </div>

      <div className="trp-foot">
        <button className="trp-cancel" onClick={onClose}>
          Cancel
        </button>
        <button
          className="primary trp-run"
          onClick={() => void run()}
          disabled={!jsonValid || dispatching || (!target && !!onConnect)}
          title={
            jsonValid
              ? target
                ? `Run a real test run on ${target}`
                : "Run a real test run"
              : "Fix the sample JSON first"
          }
        >
          {dispatching ? (
            <>
              <span className="trp-spinner" aria-hidden="true" /> Running…
            </>
          ) : (
            "Run test"
          )}
        </button>
      </div>
    </aside>
  );
}
