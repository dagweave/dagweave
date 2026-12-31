import type { RunOutputParam, RunOutputs as Outputs } from "./types";

export function RunOutputs({ outputs }: { outputs?: Outputs }) {
  const rows: { step?: string; p: RunOutputParam }[] = [
    ...(outputs?.parameters ?? []).map((p) => ({ p })),
    ...(outputs?.nodes ?? []).flatMap((n) =>
      n.parameters.map((p) => ({ step: n.nodeName || n.nodeId, p })),
    ),
  ];
  if (rows.length === 0) return null;
  const perStep = rows.some((r) => r.step);
  return (
    <>
      <h3 className="run-section">Outputs</h3>
      <table className="run-artifact-table run-outputs-table">
        <thead>
          <tr>
            {perStep && <th>Step</th>}
            <th>Name</th>
            <th>Value</th>
          </tr>
        </thead>
        <tbody>
          {rows.map(({ step, p }, i) => (
            <tr key={`${step ?? ""}-${p.name}-${i}`}>
              {perStep && <td>{step ?? "Whole run"}</td>}
              <td className="run-mono">{p.name}</td>
              <td className="run-mono">
                {p.redacted ? (
                  <span className="connector-meta">hidden, it looked like a secret</span>
                ) : (
                  <>
                    {p.value}
                    {p.truncated && <span className="connector-meta"> (cut short)</span>}
                  </>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </>
  );
}
