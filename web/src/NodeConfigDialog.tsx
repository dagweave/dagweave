"use client";

import { useState } from "react";
import Form from "@rjsf/core";
import type { IChangeEvent } from "@rjsf/core";
import type { RJSFSchema, UiSchema } from "@rjsf/utils";
import { validator } from "./rjsfValidator";
import { rjsfTemplates } from "./rjsfTemplateSet";
import type { NodeType } from "./types";
import { useDialog } from "./useDialog";

const uiSchema: UiSchema = {
  "ui:submitButtonOptions": { norender: true },
};

type Props = {
  type: NodeType;
  onCancel: () => void;
  onConfirm: (config: Record<string, unknown>) => void;
};

// Shown when a node with required config is dropped: the user fills in the
// required fields before the node is committed to the canvas, so a workflow
// never contains an unconfigured node that breaks compilation.
export function NodeConfigDialog({ type, onCancel, onConfirm }: Props) {
  const dialog = useDialog(onCancel);
  const schema = type.configSchema as RJSFSchema;
  const [formData, setFormData] = useState<Record<string, unknown>>({});
  const valid = validator.validateFormData(formData, schema).errors.length === 0;

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div className="modal node-config" ref={dialog.panel} tabIndex={-1} role="dialog" aria-modal="true">
        <h2>Configure {type.label}</h2>
        <p className="params-hint">
          Fill in the required fields to add this step.
        </p>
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
            disabled={!valid}
            onClick={() => onConfirm(formData)}
          >
            Add step
          </button>
        </div>
      </div>
    </div>
  );
}
