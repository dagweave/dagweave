// The template bundle every rjsf <Form> in the app passes as `templates`.
// Kept out of rjsfTemplates.tsx so that file exports components only.
// The Inspector layers its sectioning ObjectFieldTemplate on top of this.

import {
  AddButton,
  ArrayFieldItemButtonsTemplate,
  ArrayFieldItemTemplate,
  ArrayFieldTemplate,
  CopyButton,
  ErrorListTemplate,
  MoveDownButton,
  MoveUpButton,
  OptionalDataControlsTemplate,
  RemoveButton,
  TitleFieldTemplate,
  WrapIfAdditionalTemplate,
} from "./rjsfTemplates";

export const rjsfTemplates = {
  ArrayFieldTemplate,
  ArrayFieldItemTemplate,
  ArrayFieldItemButtonsTemplate,
  TitleFieldTemplate,
  OptionalDataControlsTemplate,
  ErrorListTemplate,
  WrapIfAdditionalTemplate,
  ButtonTemplates: {
    AddButton,
    CopyButton,
    MoveDownButton,
    MoveUpButton,
    RemoveButton,
  },
};
