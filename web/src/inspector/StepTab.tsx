"use client";

import { useState, type ReactNode } from "react";
import Form from "@rjsf/core";
import type { IChangeEvent } from "@rjsf/core";
import { validator } from "../rjsfValidator";
import { CATALOG_REF_TYPE, SUBFLOW_TYPE, stepDisplayName } from "../graph";
import { patchChild } from "../subflow";
import type { NodeAdvanced, NodeLoop, ResourceClaim } from "../types";
import { podResourcesVerdict, resourceClaimsVerdict } from "../clusterCapability";
import { unusedNodeClaims } from "../resourceClaimUse";
import { CodeEditor } from "../CodeEditor";
import { parse as parseYaml, stringify as stringifyYaml } from "yaml";
import { ExpressionField } from "../ExpressionField";
import { type DependsChoice, dependsChoice, dependsFor } from "../dependsChoice";
import {
  argoArgs,
  mapFromParams,
  paramsFromMap,
  StepArguments,
  type ArgoParam,
} from "../StepArguments";
import { Section } from "../sectionTemplate";
import { type LoopType, widgets, configWidgets, fields, templates, ADVANCED_UI } from "./shared";
import { inputNameUi, ClusterNote, OrphanClaimNote } from "./configSchema";
import {
  rawUncoveredCount,
  rawCoverage,
  rawIsPodBased,
  rawContainer,
  rawScript,
  rawResource,
  rawSuspend,
  rawNodeSelector,
  rawPodMeta,
  rawExec,
  rawPodSpecPatch,
  rawSyncMutexes,
  rawMemoize,
  rawMetrics,
  rawDaemon,
  rawRetry,
  rawHttp,
  rawInputParams,
  rawOutputParams,
  rawDataExpressions,
  rawContainerList,
  rawContainerSet,
  rawChildren,
  rawEnvLiterals,
  mergeRawEnv,
  patchBlockRes,
  patchPodRes,
} from "./rawReaders";
import { ResourcesGrid, ResourceClaimRows, MapRows, StringList } from "./fields";
import { refLine } from "./InfoTab";
import {
  DECLARABLE_OUTPUT_TYPES,
  insertToken,
  StepOutputPicker,
  type DeclaredOutputs,
  DeclaredOutputsEditor,
} from "./outputs";
import { type InspectorEnv } from "./useInspectorEnv";

function DependsSection({
  depends,
  wired,
  onChange,
  exprProps,
}: {
  depends: string;
  wired: string[];
  onChange: (v: string) => void;
  exprProps: InspectorEnv["exprProps"];
}) {
  // Stays open once picked, so typing text that matches a choice does not close the box.
  const [custom, setCustom] = useState(() => dependsChoice(depends) === "custom");
  const choice = custom ? "custom" : dependsChoice(depends);
  return (
    <>
      <label className="foreach-field-label" htmlFor="depends-choice">
        Run this step after
      </label>
      <select
        id="depends-choice"
        className="foreach-select"
        value={choice}
        onChange={(e) => {
          const next = e.target.value as DependsChoice;
          setCustom(next === "custom");
          if (next !== "custom") onChange(dependsFor(next, wired));
        }}
      >
        <option value="success">Every connected step succeeded or was skipped</option>
        <option value="failed">{wired.length > 1 ? "Any connected step failed" : "A connected step failed"}</option>
        <option value="finished">Every connected step finished, whatever the result</option>
        <option value="custom">Something else (write an expression)</option>
      </select>
      {choice === "custom" && (
        <>
          <ExpressionField
            kind="depends"
            label="Run this step after"
            value={depends}
            placeholder={wired.join(" && ")}
            onChange={(v) => {
              setCustom(true);
              onChange(v);
            }}
            {...exprProps}
          />
          <p className="foreach-hint">
            Leave it blank to wait until every connected step has succeeded or been skipped. Name a result to run on something else, for example{" "}
            <code>{`${wired[0] ?? "fetch"}.Failed`}</code>.
          </p>
        </>
      )}
    </>
  );
}

export function buildNodeSections(env: InspectorEnv): ReactNode[] {
  const { selectedNode, selectedType, selectedSchema, advancedSchema, onConfigChange, stepOutputs, onWhenChange, exprScope, onDependsChange, onNodeLoopChange, onNodeNameChange, onNodeAdvancedChange, onNodeRawChange, onNodeArgumentsChange, onOpenSubflow, onOpenWorkflowSettings, settings, dark, cluster, configUi, advancedCtx, jumpTo, forEach, withItems, withSequence, when, depends, exprProps, configFormCtx, loopType, loopActive, isRawNode, rawText, navItem, show, isWftRefNode } = env;
  const nodeSections: ReactNode[] = [];
  // Only a step that runs before this one has an output to offer.
  const earlier = stepOutputs.filter((o) => exprScope.steps.some((s) => s.name === o.stepName));
  if (selectedNode && isWftRefNode) {
    const ref = settings.workflowTemplateRef;
    nodeSections.push(
      <Section key="wftref" title="WorkflowTemplate" anchorId={navItem("sec-wftref", "WorkflowTemplate")}>
        <p className="insp-ref-line">
          This workflow runs the {ref?.clusterScope ? "ClusterWorkflowTemplate" : "WorkflowTemplate"}{" "}
          <code>{ref?.name || "(none set)"}</code>. Its name, entrypoint and arguments are workflow
          settings.
        </p>
        {onOpenWorkflowSettings && (
          <button
            className="insp-add-param"
            onClick={() => {
              jumpTo.current = "sec-wf-advanced";
              onOpenWorkflowSettings();
            }}
          >
            Edit in Workflow settings
          </button>
        )}
      </Section>,
    );
  }
  if (selectedNode && !isWftRefNode) {
    // Name (always).
    if (show("name", "step name")) {
      nodeSections.push(
        <Section
          key="name"
          title="Identity"
          anchorId={navItem("sec-identity", "Identity")}
        >
          <label className="node-name-field">
            <span>Name</span>
            <input
              value={stepDisplayName(selectedNode.id, selectedNode.data, "")}
              placeholder="Step name"
              onChange={(e) => onNodeNameChange(selectedNode.id, e.target.value)}
            />
            <p className="node-name-hint">
              Shown on the canvas and used as the step name in the generated
              YAML.
            </p>
          </label>
        </Section>,
      );
    }

    // A reference step Dagweave has no schema for: say what it calls, since there is no form.
    const refNoSchema = selectedNode.data.typeId === CATALOG_REF_TYPE && !selectedSchema;
    if (refNoSchema && show("calls", "reference", "workflowtemplate")) {
      nodeSections.push(
        <Section key="reference" title="Calls" anchorId={navItem("sec-reference", "Calls")}>
          <p className="insp-ref-line">{refLine(selectedNode)}</p>
          <p className="foreach-hint">
            Dagweave doesn&apos;t have this WorkflowTemplate, so it can&apos;t show its settings or the
            inputs it takes. It has to exist on the cluster the workflow runs on.
          </p>
        </Section>,
      );
    }

    // What a raw, subflow or schemaless reference step passes to its template. A
    // typed step's form is its arguments, so it has no such section.
    const isSubflowNode = selectedNode.data.typeId === SUBFLOW_TYPE;
    if ((isRawNode || isSubflowNode || refNoSchema) && show("arguments", "argument", "passes", "value")) {
      const node = selectedNode;
      const cfg = (node.data.config ?? {}) as Record<string, unknown>;
      const args = argoArgs(node.data.arguments);
      const argParams = refNoSchema ? paramsFromMap(cfg.params) : (args.parameters ?? []);
      const onArgs = refNoSchema
        ? (next: ArgoParam[]) => {
            const { params: _old, ...rest } = cfg;
            onConfigChange(node.id, next.length ? { ...rest, params: mapFromParams(next) } : rest);
          }
        : onNodeArgumentsChange &&
          ((next: ArgoParam[]) => {
            const { parameters: _old, ...rest } = args;
            const updated = next.length ? { ...rest, parameters: next } : rest;
            onNodeArgumentsChange(node.id, Object.keys(updated).length ? updated : undefined);
          });
      nodeSections.push(
        <Section
          key="arguments"
          title="Arguments"
          active={argParams.length > 0 || !!args.artifacts?.length}
          anchorId={navItem("sec-arguments", "Arguments")}
        >
          <p className="foreach-hint">
            {refNoSchema
              ? "What this step passes to the WorkflowTemplate it calls."
              : isSubflowNode
                ? "What this step passes to the subflow's inputs. A value here wins over the input's default."
                : "What this step passes to its template's inputs. A value here wins over the input's default."}
          </p>
          <StepArguments
            params={argParams}
            artifacts={refNoSchema ? undefined : args.artifacts}
            onChange={onArgs}
            exprProps={exprProps}
          />
        </Section>,
      );
    }

    // Typed config (rjsf, sectioned by its own ObjectFieldTemplate). A catalog-ref
    // node's schema is the catalog item's (resolved by App from config.itemId), and its
    // editable values live under config.params; config's top level also holds
    // itemId/semver (and the server-filled wftName/template). So bind the form to
    // config.params and splice edits back, leaving the authored identity untouched.
    if (!isRawNode && selectedSchema) {
      const isCatalog = selectedNode.data.typeId === CATALOG_REF_TYPE;
      const cfg = (selectedNode.data.config ?? {}) as Record<string, unknown>;
      // noFiles is not a setting, so the form, which refuses a key its schema lacks, never sees it.
      const { noFiles, ...shown } = cfg;
      const formData = isCatalog
        ? ((cfg.params as Record<string, unknown> | undefined) ?? {})
        : shown;
      nodeSections.push(
        <div
          key="config"
          id={navItem("sec-config", "Config")}
          className="insp-form-wrap"
        >
          {isCatalog && selectedType && (
            <div className="insp-catalog-meta">
              {selectedType.description && (
                <p className="foreach-hint">{selectedType.description}</p>
              )}
              {selectedType.version && (
                <span className="node-picker-badge">v{selectedType.version}</span>
              )}
            </div>
          )}
          <Form
            key={selectedNode.id}
            schema={selectedSchema}
            validator={validator}
            uiSchema={
              !isCatalog && selectedSchema.properties?.params
                ? { ...configUi, params: { items: inputNameUi(cfg.params, exprScope.ports) } }
                : configUi
            }
            widgets={configWidgets}
            templates={templates}
            formContext={configFormCtx}
            formData={formData}
            liveValidate
            onChange={(e: IChangeEvent) => {
              const fd = (e.formData ?? {}) as Record<string, unknown>;
              onConfigChange(
                selectedNode.id,
                isCatalog ? { ...cfg, params: fd } : noFiles === undefined ? fd : { ...fd, noFiles },
              );
            }}
          />
        </div>,
      );
    }

    // Declared outputs: leaf types (container/script/resource/http/data) that
    // carry their template I/O in config. Declaring an output here makes it a
    // wireable output port so a later step can consume it without hand-editing YAML.
    // Raw passthrough and other node types are unaffected.
    if (
      !isRawNode &&
      DECLARABLE_OUTPUT_TYPES.has(selectedNode.data.typeId) &&
      show("output", "outputs", "produces")
    ) {
      const cfg = (selectedNode.data.config ?? {}) as Record<string, unknown>;
      const outs = (cfg.outputs ?? {}) as DeclaredOutputs;
      const hasOutputs =
        (outs.parameters?.length ?? 0) > 0 || (outs.artifacts?.length ?? 0) > 0;
      nodeSections.push(
        <Section
          key="outputs"
          title="Outputs this step produces"
          defaultOpen={false}
          active={hasOutputs}
          anchorId={navItem("sec-outputs", "Outputs")}
        >
          <p className="foreach-hint">
            Add a value or file this step produces so a later step can use it. Drag from its port on the canvas, or pick it in another step's fields.
          </p>
          <DeclaredOutputsEditor
            config={cfg}
            onChange={(c) => onConfigChange(selectedNode.id, c)}
          />
        </Section>,
      );
    }

    // When guard.
    if (show("when", "condition")) {
      nodeSections.push(
        <Section
          key="when"
          title="Only run this when…"
          active={!!when}
          defaultOpen={!!when}
          anchorId={navItem("sec-when", "Condition")}
        >
          <label className="foreach-field-label">This step runs only if…</label>
          <ExpressionField
            kind="when"
            label="This step runs only if"
            value={when}
            placeholder="{{tasks.flip.outputs.result}} == heads"
            onChange={(v) => onWhenChange(selectedNode.id, v)}
            {...exprProps}
          >
            <StepOutputPicker
              outputs={earlier}
              noneBefore={exprScope.steps.length === 0}
              onPick={(t) => onWhenChange(selectedNode.id, insertToken(when, t))}
            />
          </ExpressionField>
          <p className="foreach-hint">
            Leave it blank to always run. Compare a workflow parameter or an earlier step's output, for example{" "}
            <code>{"{{tasks.flip.outputs.result}} == heads"}</code>.
          </p>
        </Section>,
      );
    }

    // The lines drawn into a step say what it waits for. This says on what outcome.
    if ((exprScope.wired.length > 0 || depends) && show("wait", "depends", "after", "condition")) {
      nodeSections.push(
        <Section
          key="depends"
          title="Wait for…"
          active={!!depends}
          anchorId={navItem("sec-depends", "Wait for")}
        >
          <DependsSection
            key={selectedNode.id}
            depends={depends}
            wired={exprScope.wired}
            onChange={(v) => onDependsChange(selectedNode.id, v)}
            exprProps={exprProps}
          />
        </Section>,
      );
    }

    // Loop control.
    if (show("repeat", "loop", "foreach", "withItems", "withSequence")) {
      nodeSections.push(
        <Section
          key="loop"
          title="Run this once per item…"
          active={loopActive}
          defaultOpen={loopActive}
          anchorId={navItem("sec-loop", "Repeat")}
        >
          <label className="foreach-field-label">Repeat this step</label>
          <select
            className="foreach-select"
            value={loopType}
            onChange={(e) => {
              const next = e.target.value as LoopType;
              const loop: NodeLoop =
                next === "withParam"
                  ? { forEach: { items: forEach?.items ?? "" } }
                  : next === "withItems"
                    ? { withItems: withItems ?? [""] }
                    : next === "withSequence"
                      ? { withSequence: withSequence ?? { count: "" } }
                      : {};
              onNodeLoopChange(selectedNode.id, loop);
            }}
          >
            <option value="none">Just once</option>
            <option value="withParam">Once per item in a list</option>
            <option value="withItems">Once per item I type here</option>
            <option value="withSequence">Once per number in a range</option>
          </select>

          {loopType === "withParam" && (
            <>
              <label className="foreach-field-label">List to repeat over</label>
              <ExpressionField
                kind="withParam"
                label="List to repeat over"
                value={forEach?.items ?? ""}
                placeholder='e.g. ["dev", "staging", "prod"]'
                onChange={(v) =>
                  onNodeLoopChange(selectedNode.id, {
                    forEach: { items: v },
                  })
                }
                {...exprProps}
              >
                <StepOutputPicker
                  outputs={earlier}
                  noneBefore={exprScope.steps.length === 0}
                  onPick={(t) =>
                    onNodeLoopChange(selectedNode.id, {
                      forEach: { items: insertToken(forEach?.items, t) },
                    })
                  }
                />
              </ExpressionField>
              <p className="foreach-hint">
                A JSON list, a workflow parameter, or a list from an earlier step. Each item gets its own run, and you can use it as{" "}
                <code>{"{{item}}"}</code>.
              </p>
            </>
          )}

          {loopType === "withItems" && (
            <>
              <label className="foreach-field-label">Items (one per line)</label>
              <ExpressionField
                kind="value"
                label="Items"
                multiline
                argoKey="withItems"
                value={(withItems ?? []).join("\n")}
                placeholder={"dev\nstaging\nprod"}
                onChange={(v) =>
                  onNodeLoopChange(selectedNode.id, {
                    withItems: v.split("\n"),
                  })
                }
                {...exprProps}
              />
              <p className="foreach-hint">
                Each line gets its own run, and you can use it as <code>{"{{item}}"}</code>.
              </p>
            </>
          )}

          {loopType === "withSequence" && (
            <>
              <label className="foreach-field-label">Count</label>
              <ExpressionField
                kind="value"
                label="Count"
                argoKey="count"
                value={withSequence?.count ?? ""}
                placeholder="e.g. 5"
                onChange={(v) =>
                  onNodeLoopChange(selectedNode.id, {
                    withSequence: { ...withSequence, count: v },
                  })
                }
                {...exprProps}
              />
              <label className="foreach-field-label">
                Start / End (optional, instead of count)
              </label>
              <div className="foreach-seq-row">
                <ExpressionField
                  kind="value"
                  label="Start"
                  argoKey="start"
                  value={withSequence?.start ?? ""}
                  placeholder="start"
                  onChange={(v) =>
                    onNodeLoopChange(selectedNode.id, {
                      withSequence: { ...withSequence, start: v },
                    })
                  }
                  {...exprProps}
                />
                <ExpressionField
                  kind="value"
                  label="End"
                  argoKey="end"
                  value={withSequence?.end ?? ""}
                  placeholder="end"
                  onChange={(v) =>
                    onNodeLoopChange(selectedNode.id, {
                      withSequence: { ...withSequence, end: v },
                    })
                  }
                  {...exprProps}
                />
              </div>
              <label className="foreach-field-label">Format (optional)</label>
              <input
                className="foreach-items"
                value={withSequence?.format ?? ""}
                placeholder="e.g. testuser%02d"
                onChange={(e) =>
                  onNodeLoopChange(selectedNode.id, {
                    withSequence: { ...withSequence, format: e.target.value },
                  })
                }
              />
              <p className="foreach-hint">
                Runs once per number in the range. Use the number as{" "}
                <code>{"{{item}}"}</code>.
              </p>
            </>
          )}
        </Section>,
      );
    }

    // Advanced (pod/template knobs), typed nodes only. Needs the served schema.
    // podBased is registry-derived, so imported types classify like palette ones.
    if (!isRawNode && advancedSchema && selectedType?.podBased) {
      nodeSections.push(
        <Section
          key="advanced"
          title="Advanced"
          defaultOpen={false}
          active={!!selectedNode.data.advanced}
          anchorId={navItem("sec-advanced", "Advanced")}
        >
          <p className="foreach-hint">
            Resources, environment, retries and placement. Most steps don't need any of this.
          </p>
          <div className="insp-form-wrap insp-advanced">
            <Form
              key={selectedNode.id}
              schema={advancedSchema}
              validator={validator}
              uiSchema={ADVANCED_UI}
              widgets={widgets}
              fields={fields}
              templates={templates}
              formContext={advancedCtx}
              formData={selectedNode.data.advanced}
              onChange={(e: IChangeEvent) =>
                onNodeAdvancedChange(
                  selectedNode.id,
                  (e.formData ?? undefined) as NodeAdvanced | undefined,
                )
              }
            />
          </div>
        </Section>,
      );
    }

    // Advanced (raw) goes last. For a raw node, edit the verbatim template.
    if (show("advanced", "raw")) {
      const inParams = isRawNode ? rawInputParams(selectedNode.data.raw) : null;
      if (inParams) {
        const node = selectedNode;
        const patchDefault = (idx: number, value: string) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const params = (raw.inputs as Record<string, unknown>)
            .parameters as Record<string, unknown>[];
          if (value) params[idx].default = value;
          else delete params[idx].default;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-inputs"
            title="Inputs"
          defaultOpen={false}
            active
            anchorId={navItem("sec-raw-inputs", "Inputs")}
          >
            <p className="foreach-hint">
              Set each input's default here. A value under Arguments wins over it. The rest of the imported YAML stays as it was.
            </p>
            <div className="params-rows">
              {inParams.map((p, i) => (
                <div className="raw-child-row raw-input-row" key={i}>
                  <span className="raw-child-name" title={p.name}>
                    {p.name || "(param)"}
                  </span>
                  <input
                    className="raw-child-when"
                    value={p.default}
                    placeholder="default (none)"
                    onChange={(e) => patchDefault(i, e.target.value)}
                  />
                </div>
              ))}
            </div>
          </Section>,
        );
      }

      const podMeta = isRawNode ? rawPodMeta(selectedNode.data.raw) : null;
      if (podMeta) {
        const node = selectedNode;
        const patchMeta = (
          field: "labels" | "annotations",
          map: Record<string, string> | undefined,
        ) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const meta = { ...(raw.metadata as Record<string, unknown>) };
          if (map && Object.keys(map).length) meta[field] = map;
          else delete meta[field];
          if (Object.keys(meta).length) raw.metadata = meta;
          else delete raw.metadata;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-podmeta"
            title="Pod metadata"
          defaultOpen={false}
            active
            anchorId={navItem("sec-raw-podmeta", "Pod metadata")}
          >
            <p className="foreach-hint">
              Labels and annotations on this step's pod. The rest of the imported YAML stays as it was.
            </p>
            <div className="settings-field">
              <span>Labels</span>
              <MapRows
                value={podMeta.labels}
                onChange={(m) => patchMeta("labels", m)}
              />
            </div>
            <div className="settings-field">
              <span>Annotations</span>
              <MapRows
                value={podMeta.annotations}
                onChange={(m) => patchMeta("annotations", m)}
              />
            </div>
          </Section>,
        );
      }

      const podPatch = isRawNode
        ? rawPodSpecPatch(selectedNode.data.raw)
        : null;
      if (podPatch !== null) {
        const node = selectedNode;
        nodeSections.push(
          <Section
            key="raw-podspecpatch"
            title="Pod spec patch"
          defaultOpen={false}
            active
            anchorId={navItem("sec-raw-podspecpatch", "Pod spec patch")}
          >
            <p className="foreach-hint">
              A strategic-merge patch for this step's pod spec. The rest of the imported YAML stays as it was.
            </p>
            <div className="settings-field">
              <CodeEditor
                value={podPatch}
                dark={dark}
                onChange={(v) => {
                  const raw = { ...(node.data.raw as Record<string, unknown>) };
                  if (v) raw.podSpecPatch = v;
                  else delete raw.podSpecPatch;
                  onNodeRawChange(node.id, raw);
                }}
              />
            </div>
          </Section>,
        );
      }

      // A second container is exactly what costs an imported step the typed budget form.
      if (
        isRawNode &&
        (rawIsPodBased(selectedNode.data.raw) ||
          "podResources" in (selectedNode.data.raw as Record<string, unknown>))
      ) {
        const node = selectedNode;
        const raw0 = node.data.raw as Record<string, unknown>;
        const budget =
          raw0.podResources && typeof raw0.podResources === "object"
            ? (raw0.podResources as Record<string, unknown>)
            : {};
        nodeSections.push(
          <Section
            key="raw-podresources"
            title="Pod resources"
            defaultOpen={false}
            active={Object.keys(budget).length > 0}
            anchorId={navItem("sec-raw-podresources", "Pod resources")}
          >
            <p className="foreach-hint">
              One budget for the whole pod, shared by every container in it. The rest of the imported YAML stays as it was.
            </p>
            <ClusterNote verdict={podResourcesVerdict(cluster)} />
            <div className="settings-field">
              <span>Whole pod</span>
              <ResourcesGrid
                resources={budget}
                onPatch={(bucket, key, value) =>
                  onNodeRawChange(
                    node.id,
                    patchPodRes(
                      node.data.raw as Record<string, unknown>,
                      bucket,
                      key,
                      value,
                    ),
                  )
                }
              />
            </div>
          </Section>,
        );
      }

      // A sidecar is what holds this step raw, not the device it reserves.
      if (
        isRawNode &&
        (rawIsPodBased(selectedNode.data.raw) ||
          "resourceClaims" in (selectedNode.data.raw as Record<string, unknown>))
      ) {
        const node = selectedNode;
        const raw0 = node.data.raw as Record<string, unknown>;
        const claims = Array.isArray(raw0.resourceClaims)
          ? (raw0.resourceClaims as ResourceClaim[])
          : [];
        nodeSections.push(
          <Section
            key="raw-resourceclaims"
            title="Resource claims"
            defaultOpen={false}
            active={claims.length > 0}
            anchorId={navItem("sec-raw-resourceclaims", "Resource claims")}
          >
            <p className="foreach-hint">
              Devices this step's pod reserves through Kubernetes Dynamic Resource Allocation. A container only gets the claims it lists under <code>resources.claims</code> in the YAML.
            </p>
            <ClusterNote verdict={resourceClaimsVerdict(cluster)} />
            <OrphanClaimNote names={unusedNodeClaims(node)} subject="step" />
            <ResourceClaimRows
              claims={claims}
              onChange={(next) => {
                const raw = { ...(node.data.raw as Record<string, unknown>) };
                if (next.length) raw.resourceClaims = next;
                else delete raw.resourceClaims;
                onNodeRawChange(node.id, raw);
              }}
            />
          </Section>,
        );
      }

      if (isRawNode && rawIsPodBased(selectedNode.data.raw)) {
        const node = selectedNode;
        const raw0 = node.data.raw as Record<string, unknown>;
        const sa =
          typeof raw0.serviceAccountName === "string"
            ? raw0.serviceAccountName
            : "";
        const tolText =
          raw0.tolerations != null ? stringifyYaml(raw0.tolerations) : "";
        const affText =
          raw0.affinity != null ? stringifyYaml(raw0.affinity) : "";
        const patchSched = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          if (value === undefined || value === "") delete raw[field];
          else raw[field] = value;
          onNodeRawChange(node.id, raw);
        };
        // A YAML overlay writes a parsed structure (a tolerations array or an affinity
        // object) back to the template. While the text doesn't parse we keep the last
        // valid value, as the full raw editor does, so a mid-edit typo never wipes the
        // manifest.
        const patchYaml = (field: string, text: string) => {
          if (!text.trim()) {
            patchSched(field, undefined);
            return;
          }
          try {
            patchSched(field, parseYaml(text));
          } catch {
            /* keep the last valid value until the YAML parses */
          }
        };
        nodeSections.push(
          <Section
            key="raw-scheduling"
            title="Pod scheduling"
            defaultOpen={false}
            active={!!sa || !!tolText || !!affText}
            anchorId={navItem("sec-raw-scheduling", "Pod scheduling")}
          >
            <p className="foreach-hint">
              Service account, tolerations and affinity for this step's pod. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Service account</span>
              <input
                value={sa}
                placeholder="e.g. default"
                onChange={(e) =>
                  patchSched("serviceAccountName", e.target.value || undefined)
                }
              />
            </label>
            <div className="settings-field">
              <span>Tolerations</span>
              <CodeEditor
                value={tolText}
                dark={dark}
                onChange={(v) => patchYaml("tolerations", v)}
              />
            </div>
            <div className="settings-field">
              <span>Affinity</span>
              <CodeEditor
                value={affText}
                dark={dark}
                onChange={(v) => patchYaml("affinity", v)}
              />
            </div>
          </Section>,
        );
      }

      const nodeSel = isRawNode ? rawNodeSelector(selectedNode.data.raw) : null;
      if (nodeSel) {
        const node = selectedNode;
        const patchNodeSel = (m: Record<string, string> | undefined) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          if (m && Object.keys(m).length) raw.nodeSelector = m;
          else delete raw.nodeSelector;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-nodeselector"
            title="Node placement"
          defaultOpen={false}
            active
            anchorId={navItem("sec-raw-nodeselector", "Node placement")}
          >
            <p className="foreach-hint">
              This step runs on Kubernetes nodes with these labels. The rest of the imported YAML stays as it was.
            </p>
            <div className="settings-field">
              <span>Node selector</span>
              <MapRows value={nodeSel} onChange={patchNodeSel} />
            </div>
          </Section>,
        );
      }

      // Template-level volumes (Argo Template.volumes): a verbatim list of pod
      // volume definitions this imported step can mount. A YAML overlay writes the
      // parsed list back to the template (like the tolerations/affinity overlay),
      // keeping the last valid value while the text doesn't parse. Rendered for any
      // pod-based node so volumes can be added, and whenever a volumes key exists so
      // it stays editable (and counts as covered in OVERLAY_KEYS).
      if (
        isRawNode &&
        (rawIsPodBased(selectedNode.data.raw) ||
          "volumes" in (selectedNode.data.raw as Record<string, unknown>))
      ) {
        const node = selectedNode;
        const raw0 = node.data.raw as Record<string, unknown>;
        const volsText = raw0.volumes != null ? stringifyYaml(raw0.volumes) : "";
        const patchVols = (text: string) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          if (!text.trim()) {
            delete raw.volumes;
            onNodeRawChange(node.id, raw);
            return;
          }
          try {
            raw.volumes = parseYaml(text);
            onNodeRawChange(node.id, raw);
          } catch {
            /* keep the last valid value until the YAML parses */
          }
        };
        nodeSections.push(
          <Section
            key="raw-volumes"
            title="Volumes"
            defaultOpen={false}
            active={!!volsText}
            anchorId={navItem("sec-raw-volumes", "Volumes")}
          >
            <p className="foreach-hint">
              Volumes this step's pod can mount. The rest of the imported YAML stays as it was.
            </p>
            <div className="settings-field">
              <span>Volumes</span>
              <CodeEditor
                value={volsText}
                dark={dark}
                onChange={patchVols}
              />
            </div>
          </Section>,
        );
      }

      const outParams = isRawNode
        ? rawOutputParams(selectedNode.data.raw)
        : null;
      if (outParams) {
        const node = selectedNode;
        const patchOutPath = (idx: number, value: string) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const params = (raw.outputs as Record<string, unknown>)
            .parameters as Record<string, unknown>[];
          const vf = { ...(params[idx].valueFrom as Record<string, unknown>) };
          if (value) vf.path = value;
          else delete vf.path;
          if (Object.keys(vf).length) params[idx].valueFrom = vf;
          else delete params[idx].valueFrom;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-outputs"
            title="Outputs"
          defaultOpen={false}
            active
            anchorId={navItem("sec-raw-outputs", "Outputs")}
          >
            <p className="foreach-hint">
              Set the file each output is read from. Outputs worked out another way are read-only.
            </p>
            <div className="params-rows">
              {outParams.map((p, i) => (
                <div className="raw-child-row" key={i}>
                  <span className="raw-child-name" title={p.name}>
                    {p.name || "(param)"}
                  </span>
                  {p.path === null ? (
                    <span className="raw-child-dep">computed</span>
                  ) : (
                    <input
                      className="raw-child-when"
                      value={p.path}
                      placeholder="e.g. /tmp/out.txt"
                      onChange={(e) => patchOutPath(i, e.target.value)}
                    />
                  )}
                </div>
              ))}
            </div>
          </Section>,
        );
      }

      const metrics = isRawNode ? rawMetrics(selectedNode.data.raw) : null;
      if (metrics) {
        const node = selectedNode;
        const patchMetric = (
          idx: number,
          field: "name" | "help",
          value: string,
        ) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const prom = (raw.metrics as Record<string, unknown>)
            .prometheus as Record<string, unknown>[];
          if (value) prom[idx][field] = value;
          else delete prom[idx][field];
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-metrics"
            title="Metrics"
          defaultOpen={false}
            active
            anchorId={navItem("sec-raw-metrics", "Metrics")}
          >
            <p className="foreach-hint">
              Prometheus metrics this step emits. Edit the name and help text here, and the kind and buckets in the YAML.
            </p>
            {metrics.map((mt, i) => (
              <div className="insp-substore" key={i}>
                <label className="settings-field">
                  <span>Name</span>
                  <input
                    value={mt.name}
                    placeholder="e.g. duration_gauge"
                    onChange={(e) => patchMetric(i, "name", e.target.value)}
                  />
                </label>
                <label className="settings-field">
                  <span>Help</span>
                  <input
                    value={mt.help}
                    placeholder="what this metric measures"
                    onChange={(e) => patchMetric(i, "help", e.target.value)}
                  />
                </label>
              </div>
            ))}
          </Section>,
        );
      }

      const daemon = isRawNode ? rawDaemon(selectedNode.data.raw) : null;
      if (daemon !== null) {
        const node = selectedNode;
        nodeSections.push(
          <Section
            key="raw-daemon"
            title="Daemon"
          defaultOpen={false}
            active
            anchorId={navItem("sec-raw-daemon", "Daemon")}
          >
            <label className="settings-field settings-check">
              <input
                type="checkbox"
                checked={daemon}
                onChange={(e) => {
                  const raw = { ...(node.data.raw as Record<string, unknown>) };
                  if (e.target.checked) raw.daemon = true;
                  else delete raw.daemon;
                  onNodeRawChange(node.id, raw);
                }}
              />
              <span>Keep running as a daemon for later steps to use</span>
            </label>
          </Section>,
        );
      }

      const syncMutexes = isRawNode
        ? rawSyncMutexes(selectedNode.data.raw)
        : null;
      if (syncMutexes) {
        const node = selectedNode;
        const patchMutex = (idx: number, name: string) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const mutexes = (raw.synchronization as Record<string, unknown>)
            .mutexes as Record<string, unknown>[];
          mutexes[idx].name = name;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-sync"
            title="Synchronization"
          defaultOpen={false}
            active
            anchorId={navItem("sec-raw-sync", "Synchronization")}
          >
            <p className="foreach-hint">
              This step holds a mutex while it runs. The rest of the imported YAML stays as it was.
            </p>
            {syncMutexes.map((name, i) => (
              <label className="settings-field" key={i}>
                <span>Mutex</span>
                <input
                  value={name}
                  placeholder="mutex name"
                  onChange={(e) => patchMutex(i, e.target.value)}
                />
              </label>
            ))}
          </Section>,
        );
      }

      const memoize = isRawNode ? rawMemoize(selectedNode.data.raw) : null;
      if (memoize) {
        const node = selectedNode;
        const patchMemo = (field: "key" | "maxAge", value: string) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const m = { ...(raw.memoize as Record<string, unknown>) };
          if (value) m[field] = value;
          else delete m[field];
          raw.memoize = m;
          onNodeRawChange(node.id, raw);
        };
        const patchCacheName = (value: string) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const m = (raw.memoize as Record<string, unknown>) ?? {};
          const cache = (m.cache as Record<string, unknown>) ?? {};
          const cm = (cache.configMap as Record<string, unknown>) ?? {};
          cm.name = value;
          cache.configMap = cm;
          m.cache = cache;
          raw.memoize = m;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-memoize"
            title="Memoize"
          defaultOpen={false}
            active
            anchorId={navItem("sec-raw-memoize", "Memoize")}
          >
            <p className="foreach-hint">
              This step caches its result. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Key</span>
              <input
                value={memoize.key}
                placeholder="e.g. cache-key"
                onChange={(e) => patchMemo("key", e.target.value)}
              />
            </label>
            <label className="settings-field">
              <span>Max age</span>
              <input
                value={memoize.maxAge}
                placeholder="e.g. 10s or 1h"
                onChange={(e) => patchMemo("maxAge", e.target.value)}
              />
            </label>
            <label className="settings-field">
              <span>Cache ConfigMap</span>
              <input
                value={memoize.cacheName}
                placeholder="configMap name"
                onChange={(e) => patchCacheName(e.target.value)}
              />
            </label>
          </Section>,
        );
      }

      const retry = isRawNode ? rawRetry(selectedNode.data.raw) : null;
      if (retry) {
        const node = selectedNode;
        const patchRetry = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.retryStrategy as Record<string, unknown>) };
          if (value === undefined) delete next[field];
          else next[field] = value;
          raw.retryStrategy = next;
          onNodeRawChange(node.id, raw);
        };
        // patchBackoff sets retryStrategy.backoff.<field> (duration/factor/
        // maxDuration), pruning the backoff block when it empties so an untouched
        // retry never gains a stray backoff: {}.
        const patchBackoff = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.retryStrategy as Record<string, unknown>) };
          const bo = { ...((next.backoff as Record<string, unknown>) ?? {}) };
          if (value === undefined || value === "") delete bo[field];
          else bo[field] = value;
          if (Object.keys(bo).length) next.backoff = bo;
          else delete next.backoff;
          raw.retryStrategy = next;
          onNodeRawChange(node.id, raw);
        };
        const backoff =
          retry.backoff &&
          typeof retry.backoff === "object" &&
          !Array.isArray(retry.backoff)
            ? (retry.backoff as Record<string, unknown>)
            : {};
        const boStr = (k: string) => {
          const v = backoff[k];
          return typeof v === "string" || typeof v === "number" ? String(v) : "";
        };
        const expr = typeof retry.expression === "string" ? retry.expression : "";
        nodeSections.push(
          <Section
            key="raw-retry"
            title="Retry"
          defaultOpen={false}
            active
            anchorId={navItem("sec-raw-retry", "Retry")}
          >
            <p className="foreach-hint">
              This step retries when it fails. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Limit</span>
              <input
                value={
                  typeof retry.limit === "string" ||
                  typeof retry.limit === "number"
                    ? String(retry.limit)
                    : ""
                }
                placeholder="e.g. 3"
                onChange={(e) => patchRetry("limit", e.target.value || undefined)}
              />
            </label>
            <label className="settings-field">
              <span>Policy</span>
              <select
                value={
                  typeof retry.retryPolicy === "string" ? retry.retryPolicy : ""
                }
                onChange={(e) =>
                  patchRetry("retryPolicy", e.target.value || undefined)
                }
              >
                <option value="">(default: OnFailure)</option>
                <option value="Always">Always</option>
                <option value="OnFailure">OnFailure</option>
                <option value="OnError">OnError</option>
                <option value="OnTransientError">OnTransientError</option>
              </select>
            </label>
            <label className="settings-field">
              <span>Backoff duration</span>
              <input
                value={boStr("duration")}
                placeholder="e.g. 10s or 1m"
                onChange={(e) =>
                  patchBackoff("duration", e.target.value || undefined)
                }
              />
            </label>
            <label className="settings-field">
              <span>Backoff factor</span>
              <input
                type="number"
                min="1"
                value={boStr("factor")}
                placeholder="e.g. 2"
                onChange={(e) => {
                  const n = Number(e.target.value);
                  patchBackoff(
                    "factor",
                    e.target.value && Number.isFinite(n) ? n : undefined,
                  );
                }}
              />
            </label>
            <label className="settings-field">
              <span>Backoff max duration</span>
              <input
                value={boStr("maxDuration")}
                placeholder="e.g. 1h"
                onChange={(e) =>
                  patchBackoff("maxDuration", e.target.value || undefined)
                }
              />
            </label>
            <label className="settings-field">
              <span>Expression</span>
              <input
                value={expr}
                placeholder="e.g. lastRetry.status == 'Failed'"
                onChange={(e) =>
                  patchRetry("expression", e.target.value || undefined)
                }
              />
            </label>
          </Section>,
        );
      }

      const exec = isRawNode ? rawExec(selectedNode.data.raw) : null;
      if (exec) {
        const node = selectedNode;
        const patchExec = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          if (value === undefined) delete raw[field];
          else raw[field] = value;
          onNodeRawChange(node.id, raw);
        };
        const numVal = (v: unknown) =>
          typeof v === "number" || typeof v === "string" ? String(v) : "";
        nodeSections.push(
          <Section
            key="raw-exec"
            title="Execution limits"
          defaultOpen={false}
            active
            anchorId={navItem("sec-raw-exec", "Execution limits")}
          >
            <p className="foreach-hint">
              Limits on this step. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Active deadline (seconds)</span>
              <input
                type="number"
                min="0"
                value={numVal(exec.activeDeadlineSeconds)}
                placeholder="e.g. 30"
                onChange={(e) => {
                  const n = Number(e.target.value);
                  patchExec(
                    "activeDeadlineSeconds",
                    e.target.value && Number.isFinite(n) ? n : undefined,
                  );
                }}
              />
            </label>
            <label className="settings-field">
              <span>Parallelism</span>
              <input
                type="number"
                min="1"
                value={numVal(exec.parallelism)}
                placeholder="max concurrent children"
                onChange={(e) => {
                  const n = Number(e.target.value);
                  patchExec(
                    "parallelism",
                    e.target.value && Number.isFinite(n) ? n : undefined,
                  );
                }}
              />
            </label>
            <label className="settings-field">
              <span>Timeout</span>
              <input
                value={typeof exec.timeout === "string" ? exec.timeout : ""}
                placeholder="e.g. 30s or 2m"
                onChange={(e) => patchExec("timeout", e.target.value || undefined)}
              />
            </label>
          </Section>,
        );
      }

      const ctr = isRawNode ? rawContainer(selectedNode.data.raw) : null;
      if (ctr) {
        const node = selectedNode;
        const patchCtr = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.container as Record<string, unknown>) };
          if (value === undefined) delete next[field];
          else next[field] = value;
          raw.container = next;
          onNodeRawChange(node.id, raw);
        };
        const cmd = Array.isArray(ctr.command)
          ? (ctr.command as string[]).join(" ")
          : "";
        const ctrResources = (ctr.resources as Record<string, unknown>) ?? {};
        nodeSections.push(
          <Section
            key="raw-container"
            title="Container"
            active
            anchorId={navItem("sec-raw-container", "Container")}
          >
            <p className="foreach-hint">
              This step's container. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Image</span>
              <input
                value={typeof ctr.image === "string" ? ctr.image : ""}
                placeholder="e.g. alpine:3.20"
                onChange={(e) => patchCtr("image", e.target.value || undefined)}
              />
            </label>
            <label className="settings-field">
              <span>Image pull policy</span>
              <select
                value={
                  typeof ctr.imagePullPolicy === "string"
                    ? ctr.imagePullPolicy
                    : ""
                }
                onChange={(e) =>
                  patchCtr("imagePullPolicy", e.target.value || undefined)
                }
              >
                <option value="">(default)</option>
                <option value="Always">Always</option>
                <option value="IfNotPresent">IfNotPresent</option>
                <option value="Never">Never</option>
              </select>
            </label>
            <label className="settings-field">
              <span>Working dir</span>
              <input
                value={typeof ctr.workingDir === "string" ? ctr.workingDir : ""}
                placeholder="e.g. /work"
                onChange={(e) =>
                  patchCtr("workingDir", e.target.value || undefined)
                }
              />
            </label>
            <label className="settings-field">
              <span>Command</span>
              <input
                value={cmd}
                placeholder="e.g. sh -c"
                onChange={(e) => {
                  const parts = e.target.value.split(" ").filter(Boolean);
                  patchCtr("command", parts.length ? parts : undefined);
                }}
              />
            </label>
            <div className="settings-field">
              <span>Args</span>
              <StringList
                value={Array.isArray(ctr.args) ? (ctr.args as string[]) : []}
                placeholder="one arg per row"
                onChange={(v) => patchCtr("args", v)}
              />
            </div>
            <div className="settings-field">
              <span>Environment</span>
              <MapRows
                value={rawEnvLiterals(ctr.env)}
                onChange={(m) => patchCtr("env", mergeRawEnv(ctr.env, m))}
              />
            </div>
            <div className="settings-field">
              <span>Resources</span>
              <ResourcesGrid
                resources={ctrResources}
                onPatch={(bucket, key, value) =>
                  onNodeRawChange(
                    node.id,
                    patchBlockRes(
                      node.data.raw as Record<string, unknown>,
                      "container",
                      bucket,
                      key,
                      value,
                    ),
                  )
                }
              />
            </div>
            <div className="settings-field">
              <span>Volume mounts</span>
              <CodeEditor
                value={
                  ctr.volumeMounts != null ? stringifyYaml(ctr.volumeMounts) : ""
                }
                dark={dark}
                onChange={(v) => {
                  if (!v.trim()) {
                    patchCtr("volumeMounts", undefined);
                    return;
                  }
                  try {
                    patchCtr("volumeMounts", parseYaml(v));
                  } catch {
                    /* keep the last valid value until the YAML parses */
                  }
                }}
              />
            </div>
          </Section>,
        );
      }

      // Sidecars and initContainers are both top-level container lists; render a
      // per-container image row for each, mirroring the containerSet overlay.
      const pushContainerList = (
        rawKey: string,
        title: string,
        sectionKey: string,
        hint: string,
      ) => {
        const list = isRawNode
          ? rawContainerList(selectedNode.data.raw, rawKey)
          : null;
        if (!list) return;
        const node = selectedNode;
        const patchImage = (idx: number, image: string) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const arr = raw[rawKey] as Record<string, unknown>[];
          if (image) arr[idx].image = image;
          else delete arr[idx].image;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key={sectionKey}
            title={title}
            active
            anchorId={navItem(`sec-${sectionKey}`, title)}
          >
            <p className="foreach-hint">{hint}</p>
            <div className="params-rows">
              {list.map((c, i) => (
                <div className="raw-child-row" key={i}>
                  <span className="raw-child-name" title={c.name}>
                    {c.name || "(container)"}
                  </span>
                  <input
                    className="raw-child-when"
                    value={c.image}
                    placeholder="image"
                    onChange={(e) => patchImage(i, e.target.value)}
                  />
                </div>
              ))}
            </div>
          </Section>,
        );
      };
      pushContainerList(
        "sidecars",
        "Sidecars",
        "raw-sidecars",
        "Containers that run alongside this step's main container. You can change each image here.",
      );
      pushContainerList(
        "initContainers",
        "Init containers",
        "raw-initcontainers",
        "Containers that run before this step's main container. You can change each image here.",
      );

      const scr = isRawNode ? rawScript(selectedNode.data.raw) : null;
      if (scr) {
        const node = selectedNode;
        const patchScr = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.script as Record<string, unknown>) };
          if (value === undefined) delete next[field];
          else next[field] = value;
          raw.script = next;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-script"
            title="Script"
            active
            anchorId={navItem("sec-raw-script", "Script")}
          >
            <p className="foreach-hint">
              This step's script. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Image</span>
              <input
                value={typeof scr.image === "string" ? scr.image : ""}
                placeholder="e.g. python:alpine3.6"
                onChange={(e) => patchScr("image", e.target.value || undefined)}
              />
            </label>
            <label className="settings-field">
              <span>Image pull policy</span>
              <select
                value={
                  typeof scr.imagePullPolicy === "string"
                    ? scr.imagePullPolicy
                    : ""
                }
                onChange={(e) =>
                  patchScr("imagePullPolicy", e.target.value || undefined)
                }
              >
                <option value="">(default)</option>
                <option value="Always">Always</option>
                <option value="IfNotPresent">IfNotPresent</option>
                <option value="Never">Never</option>
              </select>
            </label>
            <label className="settings-field">
              <span>Working dir</span>
              <input
                value={typeof scr.workingDir === "string" ? scr.workingDir : ""}
                placeholder="e.g. /work"
                onChange={(e) =>
                  patchScr("workingDir", e.target.value || undefined)
                }
              />
            </label>
            <div className="settings-field">
              <span>Source</span>
              <CodeEditor
                value={typeof scr.source === "string" ? scr.source : ""}
                dark={dark}
                onChange={(v) => patchScr("source", v || undefined)}
              />
            </div>
            <div className="settings-field">
              <span>Environment</span>
              <MapRows
                value={rawEnvLiterals(scr.env)}
                onChange={(m) => patchScr("env", mergeRawEnv(scr.env, m))}
              />
            </div>
            <div className="settings-field">
              <span>Resources</span>
              <ResourcesGrid
                resources={(scr.resources as Record<string, unknown>) ?? {}}
                onPatch={(bucket, key, value) =>
                  onNodeRawChange(
                    node.id,
                    patchBlockRes(
                      node.data.raw as Record<string, unknown>,
                      "script",
                      bucket,
                      key,
                      value,
                    ),
                  )
                }
              />
            </div>
            <div className="settings-field">
              <span>Volume mounts</span>
              <CodeEditor
                value={
                  scr.volumeMounts != null ? stringifyYaml(scr.volumeMounts) : ""
                }
                dark={dark}
                onChange={(v) => {
                  if (!v.trim()) {
                    patchScr("volumeMounts", undefined);
                    return;
                  }
                  try {
                    patchScr("volumeMounts", parseYaml(v));
                  } catch {
                    /* keep the last valid value until the YAML parses */
                  }
                }}
              />
            </div>
          </Section>,
        );
      }

      const res = isRawNode ? rawResource(selectedNode.data.raw) : null;
      if (res) {
        const node = selectedNode;
        const patchRes = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.resource as Record<string, unknown>) };
          if (value === undefined) delete next[field];
          else next[field] = value;
          raw.resource = next;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-resource"
            title="Resource"
            active
            anchorId={navItem("sec-raw-resource", "Resource")}
          >
            <p className="foreach-hint">
              Edit this imported Kubernetes resource. Changes patch the original manifest and
              leave the rest of it alone.
            </p>
            <label className="settings-field">
              <span>Action</span>
              <select
                value={typeof res.action === "string" ? res.action : ""}
                onChange={(e) => patchRes("action", e.target.value || undefined)}
              >
                <option value="">(unset)</option>
                <option value="create">create</option>
                <option value="apply">apply</option>
                <option value="patch">patch</option>
                <option value="delete">delete</option>
                <option value="get">get</option>
              </select>
            </label>
            <div className="settings-field">
              <span>Flags</span>
              <StringList
                value={Array.isArray(res.flags) ? (res.flags as string[]) : []}
                placeholder="e.g. --validate=false"
                onChange={(v) => patchRes("flags", v && v.length ? v : undefined)}
              />
            </div>
            <div className="settings-field">
              <span>Manifest (YAML)</span>
              <CodeEditor
                value={typeof res.manifest === "string" ? res.manifest : ""}
                dark={dark}
                onChange={(v) => patchRes("manifest", v || undefined)}
              />
            </div>
            <label className="settings-field">
              <span>Success condition</span>
              <input
                value={
                  typeof res.successCondition === "string"
                    ? res.successCondition
                    : ""
                }
                placeholder="e.g. status.succeeded &gt; 0"
                onChange={(e) =>
                  patchRes("successCondition", e.target.value || undefined)
                }
              />
            </label>
            <label className="settings-field">
              <span>Failure condition</span>
              <input
                value={
                  typeof res.failureCondition === "string"
                    ? res.failureCondition
                    : ""
                }
                placeholder="e.g. status.failed &gt; 0"
                onChange={(e) =>
                  patchRes("failureCondition", e.target.value || undefined)
                }
              />
            </label>
            <label className="settings-field settings-check">
              <input
                type="checkbox"
                checked={res.setOwnerReference === true}
                onChange={(e) =>
                  patchRes("setOwnerReference", e.target.checked || undefined)
                }
              />
              <span>Set owner reference</span>
            </label>
          </Section>,
        );
      }

      const susp = isRawNode ? rawSuspend(selectedNode.data.raw) : null;
      if (susp) {
        const node = selectedNode;
        const patchDuration = (duration: string) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.suspend as Record<string, unknown>) };
          if (duration) next.duration = duration;
          else delete next.duration;
          raw.suspend = next;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-suspend"
            title="Suspend"
            active
            anchorId={navItem("sec-raw-suspend", "Suspend")}
          >
            <p className="foreach-hint">
              This step pauses the workflow. Set a duration to resume on its own, or leave it blank to wait until someone resumes it.
            </p>
            <label className="settings-field">
              <span>Duration</span>
              <input
                value={typeof susp.duration === "string" ? susp.duration : ""}
                placeholder="e.g. 20 or 1m or 2h"
                onChange={(e) => patchDuration(e.target.value)}
              />
            </label>
          </Section>,
        );
      }

      const http = isRawNode ? rawHttp(selectedNode.data.raw) : null;
      if (http) {
        const node = selectedNode;
        const patchHttp = (field: string, value: unknown) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const next = { ...(raw.http as Record<string, unknown>) };
          if (value === undefined) delete next[field];
          else next[field] = value;
          raw.http = next;
          onNodeRawChange(node.id, raw);
        };
        // http.headers is a [{name, value}] list; present it as a simple map.
        const headerRows: Record<string, string> = {};
        if (Array.isArray(http.headers)) {
          for (const h of http.headers) {
            const o = (h ?? {}) as Record<string, unknown>;
            if (typeof o.name === "string" && typeof o.value === "string")
              headerRows[o.name] = o.value;
          }
        }
        const mergeHeaders = (m: Record<string, string> | undefined) => {
          const entries = Object.entries(m ?? {}).map(([name, value]) => ({
            name,
            value,
          }));
          return entries.length ? entries : undefined;
        };
        nodeSections.push(
          <Section
            key="raw-http"
            title="HTTP"
            active
            anchorId={navItem("sec-raw-http", "HTTP")}
          >
            <p className="foreach-hint">
              This step makes an HTTP request. The rest of the imported YAML stays as it was.
            </p>
            <label className="settings-field">
              <span>Method</span>
              <select
                value={typeof http.method === "string" ? http.method : ""}
                onChange={(e) => patchHttp("method", e.target.value || undefined)}
              >
                <option value="">(default: GET)</option>
                <option value="GET">GET</option>
                <option value="POST">POST</option>
                <option value="PUT">PUT</option>
                <option value="PATCH">PATCH</option>
                <option value="DELETE">DELETE</option>
              </select>
            </label>
            <label className="settings-field">
              <span>URL</span>
              <input
                value={typeof http.url === "string" ? http.url : ""}
                onChange={(e) => patchHttp("url", e.target.value || undefined)}
              />
            </label>
            <div className="settings-field">
              <span>Headers</span>
              <MapRows
                value={headerRows}
                onChange={(m) => patchHttp("headers", mergeHeaders(m))}
              />
            </div>
            <label className="settings-field">
              <span>Timeout (seconds)</span>
              <input
                type="number"
                min="0"
                value={
                  typeof http.timeoutSeconds === "number"
                    ? http.timeoutSeconds
                    : ""
                }
                placeholder="e.g. 30"
                onChange={(e) => {
                  const n = Number(e.target.value);
                  patchHttp(
                    "timeoutSeconds",
                    e.target.value && Number.isFinite(n) ? n : undefined,
                  );
                }}
              />
            </label>
            <label className="settings-field">
              <span>Success condition</span>
              <input
                value={
                  typeof http.successCondition === "string"
                    ? http.successCondition
                    : ""
                }
                placeholder="e.g. response.statusCode == 200"
                onChange={(e) =>
                  patchHttp("successCondition", e.target.value || undefined)
                }
              />
            </label>
            <div className="settings-field">
              <span>Body</span>
              <CodeEditor
                value={typeof http.body === "string" ? http.body : ""}
                dark={dark}
                onChange={(v) => patchHttp("body", v || undefined)}
              />
            </div>
          </Section>,
        );
      }

      const cset = isRawNode ? rawContainerSet(selectedNode.data.raw) : null;
      if (cset && cset.length > 0) {
        const node = selectedNode;
        const patchImage = (idx: number, image: string) => {
          const raw = structuredClone(node.data.raw) as Record<string, unknown>;
          const containers = (raw.containerSet as Record<string, unknown>)
            .containers as Record<string, unknown>[];
          if (image) containers[idx].image = image;
          else delete containers[idx].image;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-containerset"
            title="Container set"
            active
            anchorId={navItem("sec-raw-containerset", "Container set")}
          >
            <p className="foreach-hint">
              This step runs several containers in one pod. You can change each image here.
            </p>
            <div className="params-rows">
              {cset.map((c, i) => (
                <div className="raw-child-row" key={i}>
                  <span className="raw-child-name" title={c.name}>
                    {c.name || "(container)"}
                  </span>
                  <input
                    className="raw-child-when"
                    value={c.image}
                    placeholder="image"
                    onChange={(e) => patchImage(i, e.target.value)}
                  />
                </div>
              ))}
            </div>
          </Section>,
        );
      }

      const dataExprs = isRawNode
        ? rawDataExpressions(selectedNode.data.raw)
        : null;
      if (dataExprs) {
        const node = selectedNode;
        const patchExprs = (exprs: string[] | undefined) => {
          const raw = { ...(node.data.raw as Record<string, unknown>) };
          const data = { ...(raw.data as Record<string, unknown>) };
          if (exprs && exprs.length)
            data.transformation = exprs.map((expression) => ({ expression }));
          else delete data.transformation;
          raw.data = data;
          onNodeRawChange(node.id, raw);
        };
        nodeSections.push(
          <Section
            key="raw-data"
            title="Data"
            active
            anchorId={navItem("sec-raw-data", "Data")}
          >
            <p className="foreach-hint">
              This step reads data and transforms it. Edit the transformations here, and the source query in the YAML.
            </p>
            <div className="settings-field">
              <span>Transformation</span>
              <StringList
                value={dataExprs}
                placeholder="one expression per row"
                onChange={patchExprs}
              />
            </div>
          </Section>,
        );
      }

      const children = isRawNode ? rawChildren(selectedNode.data.raw) : null;
      if (children && children.items.length > 0) {
        const node = selectedNode;
        // Shared with the drill-in canvas (subflow.ts) so both edit the manifest
        // the same way.
        const patchWhen = (path: number[], when: string) => {
          onNodeRawChange(
            node.id,
            patchChild(node.data.raw, children.kind, path, (child) => {
              if (when) child.when = when;
              else delete child.when;
            }),
          );
        };
        const patchContinueOn = (path: number[], failed: boolean) => {
          onNodeRawChange(
            node.id,
            patchChild(node.data.raw, children.kind, path, (child) => {
              const c = { ...(child.continueOn as Record<string, unknown>) };
              if (failed) c.failed = true;
              else delete c.failed;
              if (Object.keys(c).length) child.continueOn = c;
              else delete child.continueOn;
            }),
          );
        };
        nodeSections.push(
          <Section
            key="raw-children"
            title={children.kind === "steps" ? "Steps" : "Tasks"}
            active
            anchorId={navItem("sec-raw-children", "Steps")}
          >
            <p className="foreach-hint">
              This step runs a sub-workflow, one template per row. Set each row's <code>when</code> condition and whether the workflow carries on if it fails.
            </p>
            {onOpenSubflow && (
              <button
                type="button"
                className="subflow-open"
                onClick={() => onOpenSubflow(selectedNode)}
              >
                Open as canvas →
              </button>
            )}
            <div className="params-rows">
              {children.items.map((c, i) => (
                <div className="raw-child-row" key={i}>
                  <span className="raw-child-name" title={c.template}>
                    {c.name || "(step)"}
                    <span className="raw-child-tmpl"> → {c.template}</span>
                    {c.depends && (
                      <span className="raw-child-dep"> after {c.depends}</span>
                    )}
                  </span>
                  {/* The sibling steps aren't on the canvas, so a reference can't be judged here. */}
                  <ExpressionField
                    kind="when"
                    label={`When ${c.name || "this step"} runs`}
                    check={false}
                    inputClass="raw-child-when"
                    value={c.when}
                    placeholder="when: (always)"
                    onChange={(v) => patchWhen(c.path, v)}
                    {...exprProps}
                  />
                  <label
                    className="raw-child-continue"
                    title="Continue the workflow even if this step fails"
                  >
                    <input
                      type="checkbox"
                      checked={c.continueOnFailed}
                      onChange={(e) =>
                        patchContinueOn(c.path, e.target.checked)
                      }
                    />
                    <span>continue on fail</span>
                  </label>
                </div>
              ))}
            </div>
          </Section>,
        );
      }

      const rawKeys = rawUncoveredCount(selectedNode.data.raw);
      const cov = rawCoverage(selectedNode.data.raw);
      // A typed step's hint points at Advanced, so it only shows where Advanced does.
      if (isRawNode || (advancedSchema && selectedType?.podBased)) nodeSections.push(
        <Section
          key="raw"
          title="Advanced (raw)"
          defaultOpen={false}
          anchorId={navItem("sec-raw", "Advanced (raw)")}
          badge={
            isRawNode && cov.total > 0 ? (
              cov.uncovered === 0 ? (
                <span className="insp-raw-badge">· all typed</span>
              ) : (
                <span
                  className="insp-raw-meter"
                  title={`${cov.covered} of ${cov.total} fields have a control here. The other ${cov.uncovered} are YAML only.`}
                >
                  <span className="insp-raw-meter-track">
                    <span
                      className="insp-raw-meter-fill"
                      style={{ width: `${(cov.covered / cov.total) * 100}%` }}
                    />
                  </span>
                  {`${cov.covered}/${cov.total} visual · ${cov.uncovered} raw`}
                </span>
              )
            ) : (
              <span className="insp-raw-badge">{`· ${rawKeys} raw`}</span>
            )
          }
        >
          {isRawNode ? (
            <>
              <p className="foreach-hint">
                This step is an Argo template imported as it was. Edit its YAML below.
              </p>
              <div className="insp-raw-editor">
                <CodeEditor
                  value={rawText}
                  dark={dark}
                  onChange={(text) => {
                    try {
                      onNodeRawChange(selectedNode.id, parseYaml(text));
                    } catch {
                      /* keep the last valid value until the YAML parses */
                    }
                  }}
                />
              </div>
            </>
          ) : (
            <p className="foreach-hint">
              Every field on this step has a control. For anything else, use <code>Pod spec patch</code> under Advanced.
            </p>
          )}
        </Section>,
      );
    }
  }
  return nodeSections;
}
