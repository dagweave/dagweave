"use client";

import type { WidgetProps } from "@rjsf/utils";
import { CodeEditor } from "./CodeEditor";

// rjsf widget adapter: renders the shared CodeEditor for long text fields
// (schemas marked "format": "textarea"). Wires rjsf's WidgetProps to the
// editor's value/onChange/readOnly. The `dark` prop is passed through the
// form's formContext so the editor matches the app theme.
export function CodeEditorWidget({
  value,
  onChange,
  readonly,
  formContext,
}: WidgetProps) {
  const dark = (formContext as { dark?: boolean } | undefined)?.dark;
  return (
    <div className="config-code">
      <CodeEditor
        value={value ?? ""}
        onChange={onChange}
        readOnly={readonly}
        dark={dark}
      />
    </div>
  );
}
