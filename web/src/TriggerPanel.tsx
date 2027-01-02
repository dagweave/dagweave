"use client";

import { useEffect, useState } from "react";
import { api } from "./api";
import type { Connector, CronConfig, Trigger, TriggerKind } from "./types";
import { SchedulePreview } from "./SchedulePreview";
import type { RFNode } from "./graph";
import { TRIGGER_TYPES } from "./triggerMeta";

type Props = {
  node: RFNode;
  hasSteps: boolean;
  cron: CronConfig;
  onChangeTriggerKind: (nodeId: string, kind: TriggerKind) => void;
  onCronChange: (cron: CronConfig) => void;
  readOnly?: boolean;
  // Context the webhook option needs to actually create a record.
  workflowId: string;
  connectors: Connector[];
  onOpenTriggers: () => void;
};

// The friendly config panel for the selected entry trigger node. It shows the
// three trigger types and, for a schedule, the cron fields. Webhook creation
// needs a saved workflow + an enrolled connector, so it defers to the full
// Triggers manager and does not half-build the record here.
export function TriggerPanel({
  node,
  hasSteps,
  cron,
  onChangeTriggerKind,
  onCronChange,
  readOnly,
  workflowId,
  connectors,
  onOpenTriggers,
}: Props) {
  const kind = node.data.triggerKind ?? "manual";
  const patchCron = (p: Partial<CronConfig>) => onCronChange({ ...cron, ...p });
  const online = connectors.filter((c) => c.status === "online");
  // Records in the Triggers manager fire from Dagweave, not from what this card compiles.
  const [managed, setManaged] = useState<Trigger[]>([]);
  useEffect(() => {
    if (!workflowId) return;
    let alive = true;
    api
      .listWorkflowTriggers(workflowId)
      .then((t) => alive && setManaged(t))
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [workflowId]);
  const managedSchedule = managed.some((t) => t.type === "cron" && t.enabled);
  const managedWebhooks = managed.filter((t) => t.type === "webhook");

  return (
    <aside className="trigger-panel">
      <div className="trigger-panel-head">
        <h2>Trigger</h2>
        <p className="trigger-panel-hint">
          Choose how this workflow starts.
        </p>
      </div>

      <div className="trigger-type-choices" role="radiogroup" aria-label="Trigger type">
        {TRIGGER_TYPES.map((t) => (
          <button
            key={t.kind}
            type="button"
            role="radio"
            aria-checked={kind === t.kind}
            disabled={readOnly}
            className={`trigger-type-choice${kind === t.kind ? " active" : ""}`}
            onClick={() => onChangeTriggerKind(node.id, t.kind)}
          >
            <span className="trigger-type-label">{t.label}</span>
            <span className="trigger-type-hint">{t.hint}</span>
          </button>
        ))}
      </div>

      <div className="trigger-panel-config">
        {kind === "schedule" && (
          <>
            <label className="settings-field">
              <span>Schedule</span>
              <input
                className="trigger-cron-input"
                readOnly={readOnly}
                value={cron.schedule ?? ""}
                placeholder="e.g. 0 9 * * 1-5"
                onChange={(e) => patchCron({ schedule: e.target.value })}
              />
              <SchedulePreview
                spec={cron.schedule ?? ""}
                timezone={cron.timezone ?? ""}
                className="trigger-panel-note"
                off={cron.suspend ? "Suspended: no runs until you make it active." : undefined}
              />
            </label>
            <label className="settings-field">
              <span>Timezone</span>
              <input
                readOnly={readOnly}
                value={cron.timezone ?? ""}
                placeholder="e.g. America/Los_Angeles"
                onChange={(e) => patchCron({ timezone: e.target.value })}
              />
            </label>
            <p className="trigger-panel-note">
              Runs on your cluster as an Argo <code>CronWorkflow</code> once you
              click <strong>Deploy schedule</strong>. The fields are minute, hour,
              day of month, month and day of week, so <code>0 9 * * 1-5</code>{" "}
              runs at 09:00 on weekdays.
            </p>
            {managedSchedule && (
              <p className="trigger-panel-note trigger-panel-warn">
                This workflow also has a schedule under Triggers. With both, each
                scheduled time starts two runs.
              </p>
            )}
          </>
        )}

        {kind === "webhook" && (
          <>
            <p className="trigger-panel-note">
              Another service starts this workflow by POSTing to the webhook&apos;s
              URL. Create the webhook under Triggers.
            </p>
            {managedWebhooks.length > 0 ? (
              <p className="trigger-panel-note">
                {managedWebhooks.length === 1
                  ? "This workflow has a webhook under Triggers."
                  : `This workflow has ${managedWebhooks.length} webhooks under Triggers.`}
              </p>
            ) : !workflowId ? (
              <p className="trigger-panel-note trigger-panel-warn">
                Save the workflow first, then create the webhook under Triggers.
              </p>
            ) : online.length === 0 ? (
              <p className="trigger-panel-note trigger-panel-warn">
                Connect a cluster in Settings, then create the webhook under
                Triggers.
              </p>
            ) : (
              <p className="trigger-panel-note">
                Create the webhook under Triggers to get its URL and secret.
              </p>
            )}
            <button className="trigger-open-manager" onClick={onOpenTriggers}>
              Open Triggers
            </button>
          </>
        )}

        {kind === "manual" && (
          <p className="trigger-panel-note">
            Nothing to set up. Start it from the Run button, the API or
            Triggers.
          </p>
        )}
      </div>

      {!hasSteps && (
        <p className="trigger-panel-note trigger-panel-foot">
          Add the first step with the <strong>+</strong> on the trigger.
        </p>
      )}
    </aside>
  );
}
