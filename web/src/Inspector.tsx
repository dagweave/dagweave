"use client";

import { ReadOnlyContext } from "./readOnly";
import { type Props } from "./inspector/shared";
import { useInspectorEnv } from "./inspector/useInspectorEnv";
import { buildNodeSections } from "./inspector/StepTab";
import { buildWorkflowSections } from "./inspector/WorkflowTab";
import { InfoTab } from "./inspector/InfoTab";
import { YamlTab } from "./inspector/YamlTab";

export function Inspector(props: Props) {
  const env = useInspectorEnv(props);
  const { selectedNode, readOnly, tab, setTab, filter, setFilter, maximized, setMaximized, width, bodyRef, panelRef, onResizeStart, scrollTo, navRef } = env;
  const nodeSections = buildNodeSections(env);
  const workflowSections = buildWorkflowSections(env);

  const configBody = selectedNode ? nodeSections : workflowSections;
  const nav = navRef.current;

  const style = maximized ? undefined : { width };

  return (
    <ReadOnlyContext.Provider value={readOnly}>
    <aside
      className={`inspector${maximized ? " maximized" : ""}`}
      style={style}
      ref={panelRef}
      tabIndex={-1}
    >
      {!maximized && (
        <div
          className="insp-resize"
          onMouseDown={onResizeStart}
          role="separator"
          aria-orientation="vertical"
          aria-label="Resize inspector"
        />
      )}

      <div className="insp-head">
        <div className="tabs">
          <button
            className={tab === "config" ? "active" : ""}
            onClick={() => setTab("config")}
          >
            {selectedNode ? "Config" : "Workflow"}
          </button>
          <button
            className={tab === "info" ? "active" : ""}
            onClick={() => setTab("info")}
          >
            Info
          </button>
          <button
            className={tab === "yaml" ? "active" : ""}
            onClick={() => setTab("yaml")}
          >
            YAML
          </button>
        </div>
        <button
          className="insp-maximize"
          onClick={() => setMaximized((m) => !m)}
          title={maximized ? "Restore" : "Maximize"}
          aria-label={maximized ? "Restore inspector" : "Maximize inspector"}
        >
          {maximized ? "⤡" : "⤢"}
        </button>
      </div>

      {tab === "config" && (
        <div className="insp-search">
          <input
            value={filter}
            placeholder="Search fields…"
            onChange={(e) => setFilter(e.target.value)}
          />
        </div>
      )}

      <div className={`insp-content${maximized ? " twopane" : ""}`}>
        {tab === "config" && maximized && nav.length > 0 && (
          <nav className="insp-nav">
            {nav.map((n) => (
              <button key={n.id} type="button" onClick={() => scrollTo(n.id)}>
                {n.title}
              </button>
            ))}
          </nav>
        )}

        <div
          className={`tab-body${tab === "yaml" ? " tab-body-yaml" : ""}`}
          ref={bodyRef}
        >
          {tab === "config" && (
            <div className="config-form insp-config">
              {selectedNode ? (
                <h3>{selectedNode.data.label}</h3>
              ) : (
                <>
                  <h3>Workflow</h3>
                  <p className="foreach-hint">
                    Settings for the whole workflow. Anything you leave blank stays out of the YAML.
                  </p>
                </>
              )}
              {readOnly ? (
                // One disabled fieldset switches off every control inside it.
                <fieldset disabled className="insp-readonly">
                  {configBody}
                </fieldset>
              ) : (
                configBody
              )}
            </div>
          )}

          {tab === "info" && <InfoTab env={env} />}

          {tab === "yaml" && <YamlTab env={env} />}
        </div>
      </div>
    </aside>
    </ReadOnlyContext.Provider>
  );
}
