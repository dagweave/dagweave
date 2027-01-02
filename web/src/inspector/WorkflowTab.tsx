"use client";

import { focusNewRow } from "../focusNewRow";
import { type ReactNode } from "react";
import type {
  CronConfig,
  PodResources,
  ResourceClaim,
  WorkflowKind,
  WorkflowSettings,
  Volume,
  VolumeClaimTemplate,
} from "../types";
import { podResourcesVerdict, resourceClaimsVerdict } from "../clusterCapability";
import { CodeEditor } from "../CodeEditor";
import { Section } from "../sectionTemplate";
import { DESCRIPTION_ANNOTATION, KIND_OPTIONS } from "./shared";
import { ClusterNote, OrphanClaimNote } from "./configSchema";
import {
  ResourceClaimRows,
  MapRows,
  StringList,
} from "./fields";
import { type VolKind, VOLUME_KINDS, volKind, volRef, buildVolumeSource, PVC_ACCESS_MODES, pvcSize, pvcAccessMode, pvcClass, buildPvcSpec, num } from "./volumes";
import { TemplatePick, TemplateBody } from "./outputs";
import { type InspectorEnv } from "./useInspectorEnv";

export function buildWorkflowSections(env: InspectorEnv): ReactNode[] {
  const { settings, onSettingsChange, params, onParamsChange, kind, onKindChange, cron, onCronChange, dark, cluster, unusedClaims, subflow, templateNames, lifecycleYaml, navItem, q, show, readOnly, onOpenNotifications, mayManage } = env;
  const s = settings;
  const patch = (p: Partial<WorkflowSettings>) =>
    onSettingsChange({ ...s, ...p });
  const patchCron = (p: Partial<CronConfig>) => onCronChange({ ...cron, ...p });

  const wfSettingsActive = Object.values(s).some(
    (v) => v !== undefined && v !== "" && v !== null,
  );

  const workflowSections: ReactNode[] = [];
  const { [DESCRIPTION_ANNOTATION]: description, ...otherAnnotations } = s.annotations ?? {};
  const setAnnotations = (others: Record<string, string>, text: string | undefined) => {
    const next = { ...others, ...(text ? { [DESCRIPTION_ANNOTATION]: text } : {}) };
    patch({ annotations: Object.keys(next).length ? next : undefined });
  };
  if (show("description") && !(readOnly && !description)) {
    workflowSections.push(
      <div key="description" className="settings-field">
        <span>Description</span>
        {readOnly ? (
          <p className="description-text">{description}</p>
        ) : (
          <textarea
            aria-label="Description"
            rows={3}
            value={description ?? ""}
            placeholder="What this workflow does, in plain words"
            onChange={(e) => setAnnotations(otherAnnotations, e.target.value)}
          />
        )}
      </div>,
    );
  }
  if (subflow && show("inputs", "subflow")) {
    workflowSections.push(
      <Section
        key="subflow-inputs"
        title={`Inputs of ${subflow.name}`}
        active={subflow.inputs.length > 0}
        anchorId={navItem("sec-subflow-inputs", "Subflow inputs")}
      >
        <p className="foreach-hint">
          The step that runs this subflow passes these in. A step in here reads one as{" "}
          <code>{"{{inputs.parameters.<name>}}"}</code>.
        </p>
        {subflow.inputs.length === 0 ? (
          <p className="empty">This subflow takes no inputs.</p>
        ) : (
          <div className="params-rows">
            {subflow.inputs.map((p) => (
              <div className="raw-child-row raw-input-row" key={p.name}>
                <span className="raw-child-name" title={p.description || p.name}>
                  {p.name}
                </span>
                <input
                  className="raw-child-when"
                  aria-label={`Default of ${p.name}`}
                  value={p.value ?? ""}
                  placeholder="no default"
                  readOnly
                />
              </div>
            ))}
          </div>
        )}
      </Section>,
    );
  }
  {
    if (show("output", "kind", "schedule", "cron", "timezone")) {
      workflowSections.push(
        <Section
          key="output"
          title="Output"
          active={kind !== "WorkflowTemplate" || !!cron.schedule}
          anchorId={navItem("sec-output", "Output")}
        >
          <label className="settings-field">
            <span>Output kind</span>
            <select
              value={kind}
              onChange={(e) => onKindChange(e.target.value as WorkflowKind)}
            >
              {KIND_OPTIONS.map((k) => (
                <option key={k} value={k}>
                  {k}
                </option>
              ))}
            </select>
          </label>
          {kind === "CronWorkflow" && (
            <>
              <label className="settings-field">
                <span>Schedule</span>
                <input
                  value={cron.schedule ?? ""}
                  placeholder="cron expression, e.g. * * * * *"
                  onChange={(e) => patchCron({ schedule: e.target.value })}
                />
              </label>
              <p className="foreach-hint">
                Argo runs this schedule after you click Deploy schedule. Schedules you add in Triggers are separate, and Dagweave runs those itself.
              </p>
              <label className="settings-field">
                <span>Timezone</span>
                <input
                  value={cron.timezone ?? ""}
                  placeholder="e.g. America/Los_Angeles"
                  onChange={(e) => patchCron({ timezone: e.target.value })}
                />
              </label>
              <label className="settings-field">
                <span>Concurrency policy</span>
                <select
                  value={cron.concurrencyPolicy ?? ""}
                  onChange={(e) =>
                    patchCron({ concurrencyPolicy: e.target.value || undefined })
                  }
                >
                  <option value="">Default (Allow: runs may overlap)</option>
                  <option value="Allow">Allow: start even if the last run is going</option>
                  <option value="Forbid">Forbid: skip if the last run is still going</option>
                  <option value="Replace">Replace: cancel the running one, start fresh</option>
                </select>
              </label>
              <label className="settings-field">
                <span>Starting deadline (seconds)</span>
                <input
                  type="number"
                  min={0}
                  value={cron.startingDeadlineSeconds ?? ""}
                  placeholder="skip a run missed by more than this"
                  onChange={(e) =>
                    patchCron({ startingDeadlineSeconds: num(e.target.value) })
                  }
                />
              </label>
              <label className="settings-field">
                <span>Keep successful runs</span>
                <input
                  type="number"
                  min={0}
                  value={cron.successfulJobsHistoryLimit ?? ""}
                  placeholder="history limit"
                  onChange={(e) =>
                    patchCron({ successfulJobsHistoryLimit: num(e.target.value) })
                  }
                />
              </label>
              <label className="settings-field">
                <span>Keep failed runs</span>
                <input
                  type="number"
                  min={0}
                  value={cron.failedJobsHistoryLimit ?? ""}
                  placeholder="history limit"
                  onChange={(e) =>
                    patchCron({ failedJobsHistoryLimit: num(e.target.value) })
                  }
                />
              </label>
              <label className="settings-field">
                <span>Schedule state</span>
                {/* Argo's CronWorkflowSpec.Suspend is a bool with omitempty, so
                    "active" has no manifest spelling of its own: false and absent
                    are the same value. Two options, not three. */}
                <select
                  value={cron.suspend ? "true" : ""}
                  onChange={(e) =>
                    patchCron({
                      suspend: e.target.value === "true" ? true : undefined,
                    })
                  }
                >
                  <option value="">Active: fires on schedule</option>
                  <option value="true">Suspended: paused, no runs</option>
                </select>
              </label>
            </>
          )}
        </Section>,
      );
    }

    if (show("parameters", "param")) {
      workflowSections.push(
        <Section
          key="params"
          title="Parameters"
          active={params.length > 0}
          anchorId={navItem("sec-params", "Parameters")}
        >
          <p className="foreach-hint">
            Reference a parameter anywhere with{" "}
            <code>{"{{workflow.parameters.<name>}}"}</code>.
          </p>
          {params.length === 0 ? (
            <p className="empty">No parameters yet.</p>
          ) : (
            <div className="params-rows">
              {params.map((p, i) => (
                <div className="params-row params-row--param" key={i}>
                  <input
                    className="params-name params-name-wide"
                    value={p.name}
                    placeholder="name"
                    onChange={(e) =>
                      onParamsChange(
                        params.map((x, idx) =>
                          idx === i ? { ...x, name: e.target.value } : x,
                        ),
                      )
                    }
                  />
                  <button
                    className="params-remove"
                    title="Remove parameter"
                    aria-label="Remove parameter"
                    onClick={(e) => {
                      // The button unmounts with its row, so focus goes to the row
                      // that takes its place, or to Add parameter after the last.
                      const section = e.currentTarget.closest(".params-rows")?.parentElement;
                      onParamsChange(params.filter((_, idx) => idx !== i));
                      requestAnimationFrame(() => {
                        const next = section?.querySelectorAll<HTMLElement>(".params-row--param .params-name")[i];
                        (next ?? section?.querySelector<HTMLElement>(".insp-add-param"))?.focus();
                      });
                    }}
                  >
                    ×
                  </button>
                  <input
                    className="params-value"
                    value={p.value ?? ""}
                    disabled={p.value === undefined}
                    placeholder={p.value === undefined ? "required at run time" : "default value"}
                    onChange={(e) =>
                      onParamsChange(
                        params.map((x, idx) =>
                          idx === i ? { ...x, value: e.target.value } : x,
                        ),
                      )
                    }
                  />
                  <label className="params-required" title="No default, so every run has to supply this">
                    <input
                      type="checkbox"
                      checked={p.value === undefined}
                      onChange={(e) =>
                        onParamsChange(
                          params.map((x, idx) =>
                            idx === i
                              ? { ...x, value: e.target.checked ? undefined : "" }
                              : x,
                          ),
                        )
                      }
                    />
                    Required
                  </label>
                  <input
                    className="params-desc"
                    value={p.description ?? ""}
                    placeholder="description (optional)"
                    onChange={(e) =>
                      onParamsChange(
                        params.map((x, idx) =>
                          idx === i ? { ...x, description: e.target.value } : x,
                        ),
                      )
                    }
                  />
</div>
              ))}
            </div>
          )}
          <button
            className="insp-add-param"
            onClickCapture={(e) => focusNewRow(e.currentTarget.parentElement)}
            onClick={() =>
              onParamsChange([
                ...params,
                { name: "", value: "", description: "" },
              ])
            }
          >
            Add parameter
          </button>
        </Section>,
      );
    }

    if (show("placement", "namespace", "service account", "image pull")) {
      const secrets = s.imagePullSecrets ?? [];
      const placementSet =
        !!s.namespace || !!s.serviceAccountName || secrets.length > 0;
      workflowSections.push(
        <Section
          key="placement"
          title="Placement"
          active={placementSet}
          defaultOpen={placementSet}
          forceOpen={!!q}
          anchorId={navItem("sec-placement", "Placement")}
        >
          <label className="settings-field">
            <span>Namespace</span>
            <input
              value={s.namespace ?? ""}
              placeholder="e.g. ci"
              onChange={(e) => patch({ namespace: e.target.value })}
            />
          </label>
          <label className="settings-field">
            <span>Service account</span>
            <input
              value={s.serviceAccountName ?? ""}
              placeholder="e.g. argo-runner"
              onChange={(e) => patch({ serviceAccountName: e.target.value })}
            />
          </label>
          <div className="settings-field">
            <span>Image pull secrets</span>
            <div className="params-rows">
              {secrets.map((name, i) => (
                <div className="params-row" key={i}>
                  <input
                    value={name}
                    placeholder="secret name"
                    onChange={(e) =>
                      patch({
                        imagePullSecrets: secrets.map((x, idx) =>
                          idx === i ? e.target.value : x,
                        ),
                      })
                    }
                  />
                  <button
                    className="params-remove"
                    title="Remove secret"
                    onClick={() =>
                      patch({
                        imagePullSecrets: secrets.filter((_, idx) => idx !== i),
                      })
                    }
                  >
                    ×
                  </button>
                </div>
              ))}
              <button
                className="insp-add-param"
                onClickCapture={(e) => focusNewRow(e.currentTarget.parentElement)}
                onClick={() => patch({ imagePullSecrets: [...secrets, ""] })}
              >
                + Add secret
              </button>
            </div>
          </div>
        </Section>,
      );
    }

    if (show("pod resources", "resources", "cpu", "memory", "requests", "limits")) {
      const pr = s.podResources;
      const setPodRes = (p: Partial<PodResources>) => {
        const next = { ...(pr ?? {}), ...p };
        patch({
          podResources: Object.values(next).some((v) => v) ? next : undefined,
        });
      };
      workflowSections.push(
        <Section
          key="pod-resources"
          title="Pod resources"
          defaultOpen={false}
          active={!!pr}
          anchorId={navItem("sec-pod-resources", "Pod resources")}
        >
          <p className="foreach-hint">
            One budget for each pod as a whole, shared by the main container and
            anything Argo runs alongside it. A step can override this in its own
            Advanced settings.
          </p>
          <ClusterNote verdict={podResourcesVerdict(cluster)} />
          <label className="settings-field">
            <span>Pod CPU request</span>
            <input
              value={pr?.cpuRequest ?? ""}
              placeholder="e.g. 100m"
              onChange={(e) => setPodRes({ cpuRequest: e.target.value })}
            />
          </label>
          <label className="settings-field">
            <span>Pod CPU limit</span>
            <input
              value={pr?.cpuLimit ?? ""}
              placeholder="e.g. 1"
              onChange={(e) => setPodRes({ cpuLimit: e.target.value })}
            />
          </label>
          <label className="settings-field">
            <span>Pod memory request</span>
            <input
              value={pr?.memoryRequest ?? ""}
              placeholder="e.g. 64Mi"
              onChange={(e) => setPodRes({ memoryRequest: e.target.value })}
            />
          </label>
          <label className="settings-field">
            <span>Pod memory limit</span>
            <input
              value={pr?.memoryLimit ?? ""}
              placeholder="e.g. 512Mi"
              onChange={(e) => setPodRes({ memoryLimit: e.target.value })}
            />
          </label>
        </Section>,
      );
    }

    if (show("resource claims", "claims", "device", "gpu", "accelerator", "dra")) {
      const claims = s.resourceClaims ?? [];
      const setClaims = (next: ResourceClaim[]) =>
        patch({ resourceClaims: next.length ? next : undefined });
      workflowSections.push(
        <Section
          key="resource-claims"
          title="Resource claims"
          defaultOpen={false}
          active={claims.length > 0}
          anchorId={navItem("sec-resource-claims", "Resource claims")}
        >
          <p className="foreach-hint">
            Devices every pod reserves through Kubernetes Dynamic Resource Allocation. Each step picks the ones its container gets under{" "}
            <strong>Advanced → Resources</strong>, and can replace this list
            with its own.
          </p>
          <ClusterNote verdict={resourceClaimsVerdict(cluster)} />
          <OrphanClaimNote names={unusedClaims} subject="workflow" />
          <ResourceClaimRows claims={claims} onChange={setClaims} />
        </Section>,
      );
    }

    if (show("artifacts", "artifact repository", "repository", "gc", "garbage")) {
      const r = s.artifactRepositoryRef;
      const patchRef = (
        p: Partial<NonNullable<WorkflowSettings["artifactRepositoryRef"]>>,
      ) => {
        const next = { ...(r ?? {}), ...p };
        patch({
          artifactRepositoryRef:
            next.configMap || next.key ? next : undefined,
        });
      };
      workflowSections.push(
        <Section
          key="artifacts"
          title="Artifacts"
          active={!!r || !!s.artifactGCStrategy}
          defaultOpen={!!r || !!s.artifactGCStrategy}
          forceOpen={!!q}
          anchorId={navItem("sec-artifacts", "Artifacts")}
        >
          <p className="foreach-hint">
            Point the workflow at a ConfigMap-backed artifact repository config.
          </p>
          <label className="settings-field">
            <span>Repository ConfigMap</span>
            <input
              value={r?.configMap ?? ""}
              placeholder="artifact-repositories"
              onChange={(e) => patchRef({ configMap: e.target.value || undefined })}
            />
          </label>
          <label className="settings-field">
            <span>Repository key</span>
            <input
              value={r?.key ?? ""}
              placeholder="e.g. my-key"
              onChange={(e) => patchRef({ key: e.target.value || undefined })}
            />
          </label>
          <label className="settings-field">
            <span>Artifact garbage collection</span>
            <select
              value={s.artifactGCStrategy ?? ""}
              onChange={(e) =>
                patch({ artifactGCStrategy: e.target.value || undefined })
              }
            >
              <option value="">Off (keep artifacts, the Argo default)</option>
              <option value="OnWorkflowCompletion">On workflow completion</option>
              <option value="OnWorkflowDeletion">On workflow deletion</option>
              <option value="Never">Never (same as Off, but written into the YAML)</option>
            </select>
          </label>
        </Section>,
      );
    }

    if (show("metrics", "prometheus")) {
      workflowSections.push(
        <Section
          key="metrics"
          title="Metrics"
          defaultOpen={false}
          active={!!s.metrics || !!s.dagMetrics}
          anchorId={navItem("sec-metrics", "Metrics")}
        >
          <p className="foreach-hint">
            Prometheus metrics for the whole workflow, edited as YAML.
          </p>
          <div className="settings-field">
            <span>Workflow metrics</span>
            <CodeEditor
              value={s.metrics ?? ""}
              dark={dark}
              onChange={(v) => patch({ metrics: v || undefined })}
            />
          </div>
          <div className="settings-field">
            <span>DAG metrics</span>
            <CodeEditor
              value={s.dagMetrics ?? ""}
              dark={dark}
              onChange={(v) => patch({ dagMetrics: v || undefined })}
            />
          </div>
        </Section>,
      );
    }

    if (show("metadata", "labels", "annotations")) {
      const pm = s.podMetadata;
      const wm = s.workflowMetadata;
      const setPodMeta = (
        p: Partial<NonNullable<WorkflowSettings["podMetadata"]>>,
      ) => {
        const next = { ...(pm ?? {}), ...p };
        const has = (o?: Record<string, string>) => !!o && Object.keys(o).length > 0;
        patch({
          podMetadata:
            has(next.labels) || has(next.annotations) ? next : undefined,
        });
      };
      const setWfMeta = (
        p: Partial<NonNullable<WorkflowSettings["workflowMetadata"]>>,
      ) => {
        const next = { ...(wm ?? {}), ...p };
        const has = (o?: Record<string, string>) => !!o && Object.keys(o).length > 0;
        patch({
          workflowMetadata:
            has(next.labels) || has(next.annotations) || has(next.labelsFrom)
              ? next
              : undefined,
        });
      };
      workflowSections.push(
        <Section
          key="metadata"
          title="Metadata"
          active={!!pm || !!wm || !!s.labels || !!s.annotations}
          defaultOpen={!!pm || !!wm || !!s.labels || !!s.annotations}
          forceOpen={!!q}
          anchorId={navItem("sec-metadata", "Metadata")}
        >
          <div className="settings-field">
            <span>Manifest labels</span>
            <MapRows
              value={s.labels}
              onChange={(m) =>
                patch({ labels: Object.keys(m).length ? m : undefined })
              }
            />
          </div>
          <div className="settings-field">
            <span>Manifest annotations</span>
            <MapRows
              value={s.annotations && otherAnnotations}
              onChange={(m) => setAnnotations(m, description)}
            />
          </div>
          <div className="settings-field">
            <span>Pod labels</span>
            <MapRows value={pm?.labels} onChange={(m) => setPodMeta({ labels: m })} />
          </div>
          <div className="settings-field">
            <span>Pod annotations</span>
            <MapRows
              value={pm?.annotations}
              onChange={(m) => setPodMeta({ annotations: m })}
            />
          </div>
          <div className="settings-field">
            <span>Workflow labels</span>
            <MapRows value={wm?.labels} onChange={(m) => setWfMeta({ labels: m })} />
          </div>
          <div className="settings-field">
            <span>Workflow annotations</span>
            <MapRows
              value={wm?.annotations}
              onChange={(m) => setWfMeta({ annotations: m })}
            />
          </div>
          <div className="settings-field">
            <span>Workflow labels from expression</span>
            <MapRows
              value={wm?.labelsFrom}
              keyPlaceholder="label"
              valPlaceholder="expression"
              onChange={(m) => setWfMeta({ labelsFrom: m })}
            />
          </div>
        </Section>,
      );
    }

    if (show("storage", "volume", "volumes", "pvc", "claim")) {
      const vols = s.volumes ?? [];
      const setVols = (next: Volume[]) =>
        patch({ volumes: next.length ? next : undefined });
      const vcts = s.volumeClaimTemplates ?? [];
      const setVcts = (next: VolumeClaimTemplate[]) =>
        patch({ volumeClaimTemplates: next.length ? next : undefined });
      workflowSections.push(
        <Section
          key="storage"
          title="Storage"
          active={vols.length > 0 || vcts.length > 0}
          defaultOpen={vols.length > 0 || vcts.length > 0}
          forceOpen={!!q}
          anchorId={navItem("sec-storage", "Storage")}
        >
          <p className="foreach-hint">
            Add a volume here, then mount it by name from a step's <strong>Advanced → Storage</strong>.
          </p>
          {vols.length === 0 ? (
            <p className="empty">No volumes yet.</p>
          ) : (
            <div className="params-rows">
              {vols.map((v, i) => {
                const kind = volKind(v.source);
                const patchVol = (nv: Partial<Volume>) =>
                  setVols(vols.map((x, idx) => (idx === i ? { ...x, ...nv } : x)));
                return (
                  <div className="params-row" key={i}>
                    <input
                      className="params-name"
                      value={v.name}
                      placeholder="name"
                      onChange={(e) => patchVol({ name: e.target.value })}
                    />
                    <select
                      value={kind}
                      onChange={(e) =>
                        patchVol({
                          source: buildVolumeSource(
                            e.target.value as Exclude<VolKind, "custom">,
                            "",
                          ),
                        })
                      }
                    >
                      {VOLUME_KINDS.map((k) => (
                        <option key={k.id} value={k.id}>
                          {k.label}
                        </option>
                      ))}
                      {kind === "custom" && (
                        <option value="custom">Custom (imported)</option>
                      )}
                    </select>
                    {kind !== "emptyDir" && kind !== "custom" && (
                      <input
                        className="params-value"
                        value={volRef(v.source, kind)}
                        placeholder={
                          kind === "persistentVolumeClaim" ? "claim name" : "name"
                        }
                        onChange={(e) =>
                          patchVol({ source: buildVolumeSource(kind, e.target.value) })
                        }
                      />
                    )}
                    {kind === "custom" && (
                      <span className="foreach-hint">custom source (preserved)</span>
                    )}
                    <button
                      className="params-remove"
                      title="Remove volume"
                      onClick={() => setVols(vols.filter((_, idx) => idx !== i))}
                    >
                      ×
                    </button>
                  </div>
                );
              })}
            </div>
          )}
          <button
            className="insp-add-param"
            onClickCapture={(e) => focusNewRow(e.currentTarget.parentElement)}
            onClick={() =>
              setVols([...vols, { name: "", source: { emptyDir: {} } }])
            }
          >
            Add volume
          </button>

          <p className="foreach-hint insp-substore">
            Each run gets a fresh PVC from these templates, deleted when the workflow ends.
          </p>
          {vcts.length > 0 && (
            <div className="params-rows">
              {vcts.map((v, i) => {
                const patchVct = (spec: Record<string, unknown>) =>
                  setVcts(vcts.map((x, idx) => (idx === i ? { ...x, spec } : x)));
                return (
                  <div className="params-row" key={i}>
                    <input
                      className="params-name"
                      value={v.name}
                      placeholder="name"
                      onChange={(e) =>
                        setVcts(
                          vcts.map((x, idx) =>
                            idx === i ? { ...x, name: e.target.value } : x,
                          ),
                        )
                      }
                    />
                    <input
                      className="params-value"
                      value={pvcSize(v.spec)}
                      placeholder="size, e.g. 1Gi"
                      onChange={(e) =>
                        patchVct(buildPvcSpec(v.spec, { size: e.target.value }))
                      }
                    />
                    <select
                      value={pvcAccessMode(v.spec)}
                      onChange={(e) =>
                        patchVct(buildPvcSpec(v.spec, { mode: e.target.value }))
                      }
                    >
                      {PVC_ACCESS_MODES.map((m) => (
                        <option key={m} value={m}>
                          {m}
                        </option>
                      ))}
                    </select>
                    <input
                      className="params-value"
                      value={pvcClass(v.spec)}
                      placeholder="storage class (optional)"
                      onChange={(e) =>
                        patchVct(buildPvcSpec(v.spec, { cls: e.target.value }))
                      }
                    />
                    <button
                      className="params-remove"
                      title="Remove PVC template"
                      onClick={() => setVcts(vcts.filter((_, idx) => idx !== i))}
                    >
                      ×
                    </button>
                  </div>
                );
              })}
            </div>
          )}
          <button
            className="insp-add-param"
            onClickCapture={(e) => focusNewRow(e.currentTarget.parentElement)}
            onClick={() =>
              setVcts([
                ...vcts,
                { name: "", spec: buildPvcSpec(undefined, { size: "1Gi" }) },
              ])
            }
          >
            Add PVC template
          </button>
        </Section>,
      );
    }

    if (
      show(
        "concurrency",
        "parallelism",
        "semaphore",
        "mutex",
        "fail fast",
        "target",
        "synchronization",
        "priority",
      )
    ) {
      const concurrencySet =
        s.parallelism !== undefined ||
        s.dagParallelism !== undefined ||
        s.dagFailFast !== undefined ||
        s.dagSchedulingFailFast !== undefined ||
        !!s.dagTarget ||
        s.priority !== undefined ||
        !!s.semaphore ||
        !!s.mutex ||
        !!s.synchronization;
      workflowSections.push(
        <Section
          key="concurrency"
          title="Concurrency"
          active={concurrencySet}
          defaultOpen={concurrencySet}
          forceOpen={!!q}
          anchorId={navItem("sec-concurrency", "Concurrency")}
        >
          <label className="settings-field">
            <span>Parallelism (pods)</span>
            <input
              type="number"
              min={1}
              value={s.parallelism ?? ""}
              placeholder="max parallel pods"
              onChange={(e) => patch({ parallelism: num(e.target.value) })}
            />
          </label>
          <label className="settings-field">
            <span>Max concurrent steps</span>
            <input
              type="number"
              min={1}
              value={s.dagParallelism ?? ""}
              placeholder="this workflow's DAG"
              onChange={(e) => patch({ dagParallelism: num(e.target.value) })}
            />
          </label>
          <label className="settings-field">
            <span>Fail fast (DAG scheduling)</span>
            <select
              value={
                s.dagSchedulingFailFast === undefined
                  ? ""
                  : s.dagSchedulingFailFast
                    ? "true"
                    : "false"
              }
              onChange={(e) =>
                patch({
                  dagSchedulingFailFast:
                    e.target.value === ""
                      ? undefined
                      : e.target.value === "true",
                })
              }
            >
              <option value="">Default (stop scheduling on first failure)</option>
              <option value="true">On: stop scheduling on first failure</option>
              <option value="false">Off: run every branch to the end</option>
            </select>
          </label>
          <label className="settings-field">
            <span>Fail fast (expanded children)</span>
            <select
              value={
                s.dagFailFast === undefined ? "" : s.dagFailFast ? "true" : "false"
              }
              onChange={(e) =>
                patch({
                  dagFailFast:
                    e.target.value === ""
                      ? undefined
                      : e.target.value === "true",
                })
              }
            >
              <option value="">Default (off)</option>
              <option value="true">On: fail once a child has failed</option>
              <option value="false">Off</option>
            </select>
          </label>
          <label className="settings-field">
            <span>Target steps</span>
            <input
              value={s.dagTarget ?? ""}
              placeholder="only run up to these steps"
              onChange={(e) => patch({ dagTarget: e.target.value || undefined })}
            />
          </label>
          <label className="settings-field">
            <span>Workflow priority</span>
            <input
              type="number"
              value={s.priority ?? ""}
              placeholder="higher runs first"
              onChange={(e) => patch({ priority: num(e.target.value) })}
            />
          </label>
          <label className="settings-field">
            <span>Semaphore</span>
            <span className="settings-pair">
              <input
                value={s.semaphore?.configMap ?? ""}
                placeholder="configMap name"
                onChange={(e) =>
                  patch({
                    semaphore: {
                      configMap: e.target.value,
                      key: s.semaphore?.key ?? "",
                    },
                  })
                }
              />
              <input
                value={s.semaphore?.key ?? ""}
                placeholder="key"
                onChange={(e) =>
                  patch({
                    semaphore: {
                      configMap: s.semaphore?.configMap ?? "",
                      key: e.target.value,
                    },
                  })
                }
              />
            </span>
          </label>
          <label className="settings-field">
            <span>Mutex</span>
            <input
              value={s.mutex?.name ?? ""}
              placeholder="lock name"
              onChange={(e) => patch({ mutex: { name: e.target.value } })}
            />
          </label>
          <div className="settings-field">
            <span>Synchronization (advanced, YAML)</span>
            <p className="foreach-hint">
              For any other kind of lock, such as a database-backed one.
            </p>
            <CodeEditor
              value={s.synchronization ?? ""}
              dark={dark}
              onChange={(v) => patch({ synchronization: v || undefined })}
            />
          </div>
        </Section>,
      );
    }

    if (
      show("lifecycle", "ttl", "timeout", "gc", "pod gc", "garbage", "exit", "when a run fails")
    ) {
      const pg = s.podGC;
      const patchPodGC = (
        p: Partial<NonNullable<WorkflowSettings["podGC"]>>,
      ) => {
        const next = { ...(pg ?? {}), ...p };
        const empty =
          !next.strategy &&
          !next.deleteDelay &&
          !(next.labelSelector && Object.keys(next.labelSelector).length);
        patch({ podGC: empty ? undefined : next });
      };
      const lifecycleSet =
        s.ttlSecondsAfterCompletion !== undefined ||
        s.ttlSecondsAfterSuccess !== undefined ||
        s.ttlSecondsAfterFailure !== undefined ||
        s.activeDeadlineSeconds !== undefined ||
        !!pg ||
        !!s.onExit ||
        (s.hooks?.length ?? 0) > 0;
      workflowSections.push(
        <Section
          key="lifecycle"
          title="Lifecycle"
          active={lifecycleSet}
          defaultOpen={lifecycleSet}
          forceOpen={!!q}
          anchorId={navItem("sec-lifecycle", "Lifecycle")}
        >
          <p className="foreach-hint" data-testid="run-failed-how">
            {onOpenNotifications ? (
              <>
                To have your team told when a run fails, {mayManage ? "" : "ask an admin to "}turn on "Alert when a
                run fails" in{" "}
                <a
                  href="/settings/notifications"
                  onClick={(e) => {
                    if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
                    e.preventDefault();
                    onOpenNotifications();
                  }}
                >
                  Settings &gt; Notifications
                </a>
                .
              </>
            ) : (
              "This install has no sign-in, so Dagweave sends no alert when a run fails."
            )}
          </p>
          <p className="foreach-hint" data-testid="exit-handler-what">
            An exit handler is a template that runs when the whole run ends, passed or failed. You can't write one
            here: pick one this workflow already has, or import YAML that sets onExit.
          </p>
          <label className="settings-field">
            <span>Exit handler template</span>
            <TemplatePick
              label="Exit handler template"
              value={s.onExit}
              names={templateNames}
              onChange={(v) => patch({ onExit: v })}
            />
          </label>
          <TemplateBody name={s.onExit} names={templateNames} body={lifecycleYaml.onExit} />
          {templateNames?.length === 0 && (
            <p className="foreach-hint">
              This workflow has no other templates to pick from.
            </p>
          )}
          <div className="settings-field">
            <span>Lifecycle hooks</span>
            <div className="params-rows">
              {(s.hooks ?? []).map((h, i) => {
                const hooks = s.hooks ?? [];
                const patchHook = (nh: Partial<(typeof hooks)[number]>) =>
                  patch({
                    hooks: hooks.map((x, idx) =>
                      idx === i ? { ...x, ...nh } : x,
                    ),
                  });
                return (
                  <div className="params-row" key={i}>
                    <input
                      className="params-name"
                      value={h.event}
                      placeholder="event (e.g. exit)"
                      onChange={(e) => patchHook({ event: e.target.value })}
                    />
                    <TemplatePick
                      label={`Template for the ${h.event || "new"} hook`}
                      value={h.template}
                      names={templateNames}
                      onChange={(v) => patchHook({ template: v })}
                    />
                    <input
                      value={h.expression ?? ""}
                      placeholder="expression (optional)"
                      onChange={(e) =>
                        patchHook({ expression: e.target.value || undefined })
                      }
                    />
                    <button
                      className="params-remove"
                      title="Remove hook"
                      onClick={() =>
                        patch({ hooks: hooks.filter((_, idx) => idx !== i) })
                      }
                    >
                      ×
                    </button>
                    <TemplateBody
                      name={h.template}
                      names={templateNames}
                      body={lifecycleYaml[`hook:${h.event}`]}
                    />
                  </div>
                );
              })}
              <button
                className="insp-add-param"
                onClickCapture={(e) => focusNewRow(e.currentTarget.parentElement)}
                onClick={() =>
                  patch({ hooks: [...(s.hooks ?? []), { event: "" }] })
                }
              >
                + Add hook
              </button>
            </div>
          </div>
          <label className="settings-field">
            <span>TTL after completion</span>
            <input
              type="number"
              min={0}
              value={s.ttlSecondsAfterCompletion ?? ""}
              placeholder="seconds"
              onChange={(e) =>
                patch({ ttlSecondsAfterCompletion: num(e.target.value) })
              }
            />
          </label>
          <label className="settings-field">
            <span>TTL after success</span>
            <input
              type="number"
              min={0}
              value={s.ttlSecondsAfterSuccess ?? ""}
              placeholder="seconds (overrides the above)"
              onChange={(e) =>
                patch({ ttlSecondsAfterSuccess: num(e.target.value) })
              }
            />
          </label>
          <label className="settings-field">
            <span>TTL after failure</span>
            <input
              type="number"
              min={0}
              value={s.ttlSecondsAfterFailure ?? ""}
              placeholder="seconds (overrides the above)"
              onChange={(e) =>
                patch({ ttlSecondsAfterFailure: num(e.target.value) })
              }
            />
          </label>
          <label className="settings-field">
            <span>Workflow timeout</span>
            <input
              type="number"
              min={0}
              value={s.activeDeadlineSeconds ?? ""}
              placeholder="seconds"
              onChange={(e) =>
                patch({ activeDeadlineSeconds: num(e.target.value) })
              }
            />
          </label>
          <label className="settings-field">
            <span>Pod garbage collection</span>
            <select
              value={pg?.strategy ?? ""}
              onChange={(e) =>
                patchPodGC({ strategy: e.target.value || undefined })
              }
            >
              <option value="">Off (keep pods)</option>
              <option value="OnPodCompletion">On pod completion</option>
              <option value="OnPodSuccess">On pod success</option>
              <option value="OnWorkflowCompletion">On workflow completion</option>
              <option value="OnWorkflowSuccess">On workflow success</option>
            </select>
          </label>
          {pg?.strategy && (
            <>
              <div className="settings-field">
                <span>GC label selector</span>
                <MapRows
                  value={pg.labelSelector}
                  onChange={(m) => patchPodGC({ labelSelector: m })}
                />
              </div>
              <label className="settings-field">
                <span>GC delete delay</span>
                <input
                  value={pg.deleteDelay ?? ""}
                  placeholder="e.g. 30s"
                  onChange={(e) =>
                    patchPodGC({ deleteDelay: e.target.value || undefined })
                  }
                />
              </label>
            </>
          )}
        </Section>,
      );
    }

    // Advanced: less-common pod-level workflow knobs: DNS, disruption budget,
    // and the pod spec patch escape hatch for fields without their own control.
    if (
      show("advanced", "raw", "pod spec patch", "dns", "disruption", "pdb")
    ) {
      const dns = s.dnsConfig;
      const pdb = s.podDisruptionBudget;
      const setDns = (p: Partial<NonNullable<WorkflowSettings["dnsConfig"]>>) => {
        const next = { ...(dns ?? {}), ...p };
        const empty =
          !next.nameservers?.length &&
          !next.searches?.length &&
          !(next.options && Object.keys(next.options).length);
        patch({ dnsConfig: empty ? undefined : next });
      };
      const setPdb = (
        p: Partial<NonNullable<WorkflowSettings["podDisruptionBudget"]>>,
      ) => {
        const next = { ...(pdb ?? {}), ...p };
        patch({
          podDisruptionBudget:
            next.minAvailable || next.maxUnavailable ? next : undefined,
        });
      };
      workflowSections.push(
        <Section
          key="wf-raw"
          title="Raw settings"
          defaultOpen={!!s.workflowTemplateRef}
          active={
            !!s.podSpecPatch ||
            !!dns ||
            !!pdb ||
            !!s.templateDefaults ||
            !!s.workflowTemplateRef
          }
          anchorId={navItem("sec-wf-raw", "Advanced")}
        >
          <label className="settings-field">
            <span>Run WorkflowTemplate (ref)</span>
            <input
              value={s.workflowTemplateRef?.name ?? ""}
              placeholder="WorkflowTemplate name"
              onChange={(e) =>
                patch({
                  workflowTemplateRef: e.target.value
                    ? {
                        name: e.target.value,
                        clusterScope: s.workflowTemplateRef?.clusterScope,
                      }
                    : undefined,
                })
              }
            />
          </label>
          {s.workflowTemplateRef?.name && (
            <label className="settings-field settings-check">
              <input
                type="checkbox"
                checked={s.workflowTemplateRef?.clusterScope ?? false}
                onChange={(e) =>
                  patch({
                    workflowTemplateRef: {
                      name: s.workflowTemplateRef?.name ?? "",
                      clusterScope: e.target.checked,
                    },
                  })
                }
              />
              <span>Cluster-scoped (ClusterWorkflowTemplate)</span>
            </label>
          )}
          <div className="settings-field">
            <span>DNS nameservers</span>
            <StringList
              value={dns?.nameservers}
              placeholder="e.g. 1.2.3.4"
              onChange={(v) => setDns({ nameservers: v })}
            />
          </div>
          <div className="settings-field">
            <span>DNS search domains</span>
            <StringList
              value={dns?.searches}
              placeholder="e.g. svc.cluster.local"
              onChange={(v) => setDns({ searches: v })}
            />
          </div>
          <div className="settings-field">
            <span>DNS resolver options</span>
            <MapRows
              value={dns?.options}
              keyPlaceholder="option"
              valPlaceholder="value"
              onChange={(m) => setDns({ options: m })}
            />
          </div>
          <label className="settings-field">
            <span>Disruption budget: min available</span>
            <input
              value={pdb?.minAvailable ?? ""}
              placeholder="count or %"
              onChange={(e) =>
                setPdb({ minAvailable: e.target.value || undefined })
              }
            />
          </label>
          <label className="settings-field">
            <span>Disruption budget: max unavailable</span>
            <input
              value={pdb?.maxUnavailable ?? ""}
              placeholder="count or %"
              onChange={(e) =>
                setPdb({ maxUnavailable: e.target.value || undefined })
              }
            />
          </label>
          <div className="settings-field">
            <span>Template defaults (YAML)</span>
            <p className="foreach-hint">
              Default values merged into every template (e.g. a shared timeout or
              retry strategy).
            </p>
            <CodeEditor
              value={s.templateDefaults ?? ""}
              dark={dark}
              onChange={(v) => patch({ templateDefaults: v || undefined })}
            />
          </div>
          <div className="settings-field">
            <span>Pod spec patch (YAML)</span>
            <p className="foreach-hint">
              A strategic-merge patch applied to every pod. Use it for pod fields with no control here.
            </p>
            <CodeEditor
              value={s.podSpecPatch ?? ""}
              dark={dark}
              onChange={(v) => patch({ podSpecPatch: v || undefined })}
            />
          </div>
        </Section>,
      );
    }
    void wfSettingsActive;
  }

  return workflowSections;
}
