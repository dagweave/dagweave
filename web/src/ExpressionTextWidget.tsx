"use client";

import type { WidgetProps } from "@rjsf/utils";
import { ExpressionField, type ExpressionFieldContext } from "./ExpressionField";

// rjsf's text widget for a step's string settings: the plain box with the expression
// builder beside it. The step's names come through the form's formContext. A field
// the builder can't judge (a number, a read-only form, no context) keeps rjsf's box.
export function ExpressionTextWidget(props: WidgetProps) {
  const { id, schema, value, onChange, readonly, disabled, label, placeholder, options, registry } = props;
  const expr = (registry.formContext as { expr?: ExpressionFieldContext } | undefined)?.expr;
  if (!expr || readonly || disabled || schema.type !== "string") {
    const Base = registry.templates.BaseInputTemplate;
    return <Base {...props} />;
  }
  return (
    <ExpressionField
      kind="value"
      inputId={id}
      label={label}
      value={typeof value === "string" ? value : ""}
      placeholder={placeholder}
      onChange={(v) => onChange(v === "" ? options.emptyValue : v)}
      {...expr}
    />
  );
}
