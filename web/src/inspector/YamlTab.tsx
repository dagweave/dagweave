"use client";

import { stepDisplayName } from "../graph";
import { CodeEditor } from "../CodeEditor";
import { downloadYaml, yamlFilename } from "../yamlActions";
import { type InspectorEnv } from "./useInspectorEnv";

export function YamlTab({ env }: { env: InspectorEnv }) {
  const { selectedNode, name, yaml, yamlError, nodeYaml, nodeYamlError, compiling, compileBusy, dark, copied, copyYaml, isWftRefNode } = env;
  return (
            (() => {
              // The ref step stands for the whole workflow, so it shows the whole YAML.
              const scoped = !!selectedNode && !isWftRefNode;
              const shownYaml = scoped ? nodeYaml : yaml;
              const shownError = scoped ? nodeYamlError : yamlError;
              const busy = compiling && !scoped;
              // A recompile dims the manifest already on screen and does not tear the editor down; only a first compile, with nothing to keep, gets the placeholder.
              const placeholder = busy && !shownYaml && !shownError;
              return (
                <div
                  className={`yaml-preview${busy ? " is-compiling" : ""}`}
                  aria-busy={busy}
                >
                  {scoped && (
                    <p className="yaml-scope-note">
                      Showing YAML for the selected step. Deselect to see the
                      whole workflow.
                    </p>
                  )}
                  {shownYaml && !shownError && (
                    <div className="yaml-actions">
                      <button onClick={() => copyYaml(shownYaml)}>
                        {copied ? "Copied" : "Copy"}
                      </button>
                      <button
                        onClick={() =>
                          downloadYaml(
                            shownYaml,
                            yamlFilename(
                              selectedNode
                                ? `${name} ${stepDisplayName(selectedNode.id, selectedNode.data, "step")}`
                                : name,
                            ),
                          )
                        }
                      >
                        {scoped ? "Download step YAML" : "Download"}
                      </button>
                    </div>
                  )}
                  {compileBusy && <p className="yaml-notice">{compileBusy}</p>}
                  {placeholder && <p className="empty">Compiling…</p>}
                  {shownError && <pre className="yaml-error">{shownError}</pre>}
                  {!shownError && !placeholder && (
                    <CodeEditor
                      value={shownYaml || "# empty workflow"}
                      readOnly
                      dark={dark}
                    />
                  )}
                </div>
              );
            })()
  );
}
