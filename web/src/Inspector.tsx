"use client";

import { type ReactElement, useEffect, useRef } from "react";
import { ReadOnlyContext } from "./readOnly";
import { Section } from "./sectionTemplate";
import { stepDisplayName } from "./graph";
import { LastRunOfStep } from "./inspector/LastRunOfStep";
import { type Props } from "./inspector/shared";
import { useInspectorEnv } from "./inspector/useInspectorEnv";
import { buildNodeSections } from "./inspector/StepTab";
import { buildWorkflowSections } from "./inspector/WorkflowTab";
import { InfoTab } from "./inspector/InfoTab";
import { YamlTab } from "./inspector/YamlTab";

export function Inspector(props: Props) {
  const env = useInspectorEnv(props);
  const { selectedNode, readOnly, tab, setTab, filter, setFilter, maximized, setMaximized, collapsed, setCollapsed, width, bodyRef, panelRef, onResizeStart, scrollTo, navRef } = env;
  const nodeSections = buildNodeSections(env);
  const workflowSections = buildWorkflowSections(env);

  // The Info and YAML tabs are folded into the step: what the step type is, and the step's own YAML.
  const stepSections = [...nodeSections];
  if (selectedNode) {
    if (props.workflowId) {
      const last = (
        <LastRunOfStep
          key="last-run"
          workflowId={props.workflowId}
          names={[selectedNode.id, stepDisplayName(selectedNode.id, selectedNode.data, selectedNode.data.typeId)]}
          onOpenRun={props.onOpenRun}
        />
      );
      stepSections.splice((nodeSections[0] as ReactElement | undefined)?.key === "name" ? 1 : 0, 0, last);
    }
    stepSections.push(
      <Section key="about" title="About this step" defaultOpen={false}>
        <InfoTab env={env} />
      </Section>,
      <Section key="step-yaml" title="YAML" defaultOpen={false}>
        <YamlTab env={env} />
      </Section>,
    );
  }
  // The description and the parameters lead; every other workflow setting folds under one Advanced.
  const isLead = (n: unknown) => ["description", "subflow-inputs", "params"].includes(String((n as ReactElement).key));
  const lead = workflowSections.filter(isLead);
  const rest = workflowSections.filter((n) => !isLead(n));
  const workflowBody =
    rest.length === 0 ? (
      lead
    ) : (
      <>
        {lead}
        <Section key="wf-advanced" title="Advanced" defaultOpen={props.revealSettings > 0} forceOpen={filter.trim() !== ""} anchorId="sec-wf-advanced">
          {rest}
        </Section>
      </>
    );
  const configBody = tab === "step" ? stepSections : workflowBody;
  const nav = navRef.current;

  const style = maximized ? undefined : { width };

  // The toggle that was pressed is replaced by its twin, so focus follows it and does not fall to BODY.
  const toggled = useRef(false);
  useEffect(() => {
    if (!toggled.current) return;
    toggled.current = false;
    panelRef.current?.querySelector<HTMLButtonElement>(collapsed ? ".insp-expand" : ".insp-collapse")?.focus();
  }, [collapsed, panelRef]);

  if (collapsed && !maximized) {
    return (
      <aside className="inspector collapsed" ref={panelRef} tabIndex={-1}>
        <button
          className="insp-expand"
          onClick={() => {
            toggled.current = true;
            setCollapsed(false);
          }}
          aria-label="Expand inspector"
          title="Expand inspector"
        >
          ‹
        </button>
      </aside>
    );
  }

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
            className={tab === "step" ? "active" : ""}
            disabled={!selectedNode}
            title={selectedNode ? undefined : "Select a step on the canvas"}
            onClick={() => setTab("step")}
          >
            Step
          </button>
          <button
            className={tab === "workflow" ? "active" : ""}
            onClick={() => setTab("workflow")}
          >
            Workflow
          </button>
        </div>
        <button
          className="insp-maximize insp-collapse"
          onClick={() => {
            toggled.current = true;
            setCollapsed(true);
          }}
          title="Collapse"
          aria-label="Collapse inspector"
        >
          ›
        </button>
        <button
          className="insp-maximize"
          onClick={() => setMaximized((m) => !m)}
          title={maximized ? "Restore" : "Maximize"}
          aria-label={maximized ? "Restore inspector" : "Maximize inspector"}
        >
          {maximized ? "⤡" : "⤢"}
        </button>
      </div>

      {(
        <div className="insp-search">
          <input
            value={filter}
            placeholder="Search fields…"
            onChange={(e) => setFilter(e.target.value)}
          />
        </div>
      )}

      <div className={`insp-content${maximized ? " twopane" : ""}`}>
        {maximized && nav.length > 0 && (
          <nav className="insp-nav">
            {nav.map((n) => (
              <button key={n.id} type="button" onClick={() => scrollTo(n.id)}>
                {n.title}
              </button>
            ))}
          </nav>
        )}

        <div className="tab-body" ref={bodyRef}>
          {(
            <div className="config-form insp-config">
              {tab === "step" && selectedNode ? (
                <div className="insp-step-head">
                  <h3>{selectedNode.data.label}</h3>
                  {!readOnly && props.onDuplicate && (
                    <button type="button" onClick={props.onDuplicate}>
                      Duplicate step
                    </button>
                  )}
                </div>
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

        </div>
      </div>
    </aside>
    </ReadOnlyContext.Provider>
  );
}
