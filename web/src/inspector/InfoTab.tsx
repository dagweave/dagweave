"use client";

import { type ReactNode } from "react";
import {
  CATALOG_REF_TYPE,
  stepDisplayName,
  SUBFLOW_TYPE,
  subflowShellName,
  subflowStepCount,
  WORKFLOW_TEMPLATE_REF_TYPE,
  type RFNode,
} from "../graph";
import { stringify as stringifyYaml } from "yaml";
import { argoArgs, paramsFromMap, type ArgoArgs, type ArgoParam } from "../StepArguments";
import { type InspectorEnv } from "./useInspectorEnv";

// Minimal markdown-ish changelog renderer (ported from the old ConfigPanel).
export function Changelog({ text }: { text: string }) {
  const lines = text.replace(/\r\n/g, "\n").split("\n");
  return (
    <div className="changelog">
      {lines.map((raw, i) => {
        const line = raw.trimEnd();
        if (!line.trim()) return <div key={i} className="changelog-gap" />;
        const heading = line.match(/^#{1,6}\s+(.*)$/);
        if (heading)
          return (
            <div key={i} className="changelog-h">
              {heading[1]}
            </div>
          );
        const bullet = line.match(/^\s*[-*]\s+(.*)$/);
        if (bullet)
          return (
            <div key={i} className="changelog-li">
              {bullet[1]}
            </div>
          );
        return (
          <p key={i} className="changelog-p">
            {line}
          </p>
        );
      })}
    </div>
  );
}

// What a reference step calls, read off its config.
export function refLine(node: RFNode): ReactNode {
  const cfg = (node.data.config ?? {}) as {
    wftName?: string;
    itemId?: string;
    template?: string;
    clusterScope?: boolean;
  };
  return (
    <>
      Runs <code>{cfg.template || "its entrypoint"}</code> in the{" "}
      {cfg.clusterScope ? "ClusterWorkflowTemplate" : "WorkflowTemplate"}{" "}
      <code>{cfg.wftName || cfg.itemId}</code>.
    </>
  );
}

// The Info tab for a step with no step type behind it: what it runs and what it passes.
export function UntypedInfo({ node }: { node: RFNode }) {
  const d = node.data;
  const raw = d.raw as { name?: unknown } | undefined;
  const what =
    d.typeId === CATALOG_REF_TYPE ? (
      refLine(node)
    ) : d.typeId === WORKFLOW_TEMPLATE_REF_TYPE ? (
      <>
        This workflow runs the WorkflowTemplate{" "}
        <code>{(d.config as { name?: string } | undefined)?.name}</code>. Its name, entrypoint and arguments are workflow settings.
      </>
    ) : d.typeId === SUBFLOW_TYPE ? (
      <>
        Runs the nested template <code>{subflowShellName(d.config)}</code>, which has{" "}
        {subflowStepCount(d.config)} step{subflowStepCount(d.config) === 1 ? "" : "s"} inside.
      </>
    ) : raw && typeof raw.name === "string" ? (
      <>
        Runs the template <code>{raw.name}</code> as it was imported.
      </>
    ) : (
      <>
        A <code>{d.typeId}</code> step.
      </>
    );
  const args: ArgoArgs =
    d.typeId === CATALOG_REF_TYPE
      ? { parameters: paramsFromMap((d.config as { params?: unknown } | undefined)?.params) }
      : d.typeId === WORKFLOW_TEMPLATE_REF_TYPE
        ? { parameters: (d.config as { parameters?: ArgoParam[] } | undefined)?.parameters }
        : argoArgs(d.arguments);
  const passes = (args.parameters?.length ?? 0) > 0 || (args.artifacts?.length ?? 0) > 0;
  return (
    <div className="node-info">
      <div className="node-info-head">
        <h3>{stepDisplayName(node.id, d, d.typeId)}</h3>
      </div>
      <p className="node-info-desc">{what}</p>
      <h4 className="node-info-sub">Arguments</h4>
      {passes ? (
        <pre className="node-info-args">{stringifyYaml(args)}</pre>
      ) : (
        <p className="node-info-hint">This step passes no arguments.</p>
      )}
    </div>
  );
}


export function InfoTab({ env }: { env: InspectorEnv }) {
  const { selectedNode, selectedType, wftVersion, nodeTypeVersion, templateVersions, pinnedVersion } = env;
  return (
            (selectedNode && selectedType ? (
              <div className="node-info">
                <div className="node-info-head">
                  <h3>{selectedType.label}</h3>
                </div>
                {selectedType.description && (
                  <p className="node-info-desc">{selectedType.description}</p>
                )}
                {wftVersion && (
                  <div className="node-info-version" data-testid="wft-version">
                    <span className="node-info-label">WorkflowTemplate version</span>
                    <span className="node-info-value">
                      v{wftVersion.current}
                      {wftVersion.latest ? ` · v${wftVersion.latest} is the latest` : " · the latest"}
                    </span>
                    {wftVersion.latest && wftVersion.onUse && (
                      <button className="node-info-use" onClick={wftVersion.onUse}>
                        Use v{wftVersion.latest}
                      </button>
                    )}
                    {wftVersion.latest && (
                      <p className="node-info-hint">
                        This step keeps calling v{wftVersion.current} until you move it.
                      </p>
                    )}
                  </div>
                )}
                {nodeTypeVersion && (
                  <div className="node-info-version">
                    <span className="node-info-label">Step type version</span>
                    <span className="node-info-value">v{nodeTypeVersion}</span>
                    <p className="node-info-hint">
                      {pinnedVersion
                        ? `This step is pinned to v${pinnedVersion} of this step type.`
                        : "This is the only version of this step type."}
                    </p>
                  </div>
                )}
                {templateVersions.length > 0 && (
                  <div className="node-info-published">
                    <span className="node-info-label">
                      Published WorkflowTemplate versions
                    </span>
                    <span className="node-info-value">
                      {templateVersions.map((v) => `v${v}`).join(", ")}
                    </span>
                    <p className="node-info-hint">
                      WorkflowTemplates your registry has published from this step type, newest last. A step can't be pinned to one of these.
                    </p>
                  </div>
                )}
                {selectedType.changelog && (
                  <>
                    <h4 className="node-info-sub">Changelog</h4>
                    <Changelog text={selectedType.changelog} />
                  </>
                )}
              </div>
            ) : selectedNode ? (
              <UntypedInfo node={selectedNode} />
            ) : (
              <p className="empty">Select a step to see its details.</p>
            ))
  );
}
