"use client";

import { useState } from "react";
import Form from "@rjsf/core";
import type { IChangeEvent } from "@rjsf/core";
import type { RJSFSchema, UiSchema } from "@rjsf/utils";
import { validator, withoutBlankItems } from "./rjsfValidator";
import { rjsfTemplates } from "./rjsfTemplateSet";
import type { NodeType } from "./types";
import { useDialog } from "./useDialog";

const uiSchema: UiSchema = {
  "ui:submitButtonOptions": { norender: true },
};

type Props = {
  type: NodeType;
  onCancel: () => void;
  // The step's name starts as this, a name no other step on the canvas has.
  defaultName: string;
  onConfirm: (config: Record<string, unknown>, name: string) => void;
};

// Shown when a node with required config is dropped: the user fills in the
// required fields before the node is committed to the canvas, so a workflow
// never contains an unconfigured node that breaks compilation.
export function NodeConfigDialog({ type, defaultName, onCancel, onConfirm }: Props) {
  const dialog = useDialog(onCancel);
  const schema = type.configSchema as RJSFSchema;
  const [formData, setFormData] = useState<Record<string, unknown>>({});
  const [name, setName] = useState(defaultName);
  const valid = validator.validateFormData(formData, schema).errors.length === 0;

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div className="modal node-config" ref={dialog.panel} tabIndex={-1} role="dialog" aria-modal="true">
        <h2>Configure {type.label}</h2>
        <p className="params-hint">
          Fill in the required fields to add this step.
        </p>
        <label className="node-config-name">
          Step name
          <input
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            aria-label="Step name"
          />
        </label>
        <div className="config-form node-config-form">
          <Form
            schema={schema}
            validator={validator}
            uiSchema={uiSchema}
            templates={rjsfTemplates}
            formData={formData}
            liveValidate
            onChange={(e: IChangeEvent) =>
              setFormData((e.formData ?? {}) as Record<string, unknown>)
            }
          />
        </div>
        <div className="modal-actions">
          <button onClick={onCancel}>Cancel</button>
          <span className="topbar-spacer" />
          <button
            className="primary"
            disabled={!valid || name.trim() === ""}
            onClick={() => onConfirm(withoutBlankItems(formData), name.trim())}
          >
            Add step
          </button>
        </div>
      </div>
    </div>
  );
}
