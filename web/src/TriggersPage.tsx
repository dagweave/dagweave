"use client";

import { focusNewRow } from "./focusNewRow";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { api } from "./api";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";
import { copyText } from "./yamlActions";
import { ASK_TO_DELETE, askForEditor, useCan, viewOnlyNote } from "./useCan";
import { useNarrow } from "./useNarrow";
import { routePath } from "./route";
import { pickerLabels } from "./ExecutionsModal";
import { ViewOnlyNote } from "./ViewOnlyNote";
import { SchedulePreview } from "./SchedulePreview";
import {
  repoLoadFailedNotice,
  unreachableAccountNotice,
} from "./gitAccountNotice";
import { fmtWhen, timeAgo } from "./timeAgo";
import { shortTriggerId, lastEventLine, triggerSpec, triggerTypeName } from "./triggerWords";
import type {
  ConcurrencyPolicy,
  Connector,
  CreateTriggerResult,
  GitRepo,
  Trigger,
  TriggerType,
  WorkflowSummary,
} from "./types";

type Props = {
  // The saved workflows a trigger can fire, for the filter and the new-trigger form.
  workflows: WorkflowSummary[];
  // The workflow the list is filtered to (the URL's ?workflow=); absent shows every workflow's triggers.
  workflowFilter?: string;
  onFilter: (workflowId: string | undefined) => void;
  // The trigger whose side panel is open (the URL's ?trigger=).
  selectedId?: string;
  onSelect: (triggerId: string | undefined) => void;
  // The workflow on the canvas, which a new trigger fires unless another is picked.
  canvasWorkflowId?: string;
  // The canvas holds a workflow that has not saved yet, so it is not in the list to pick.
  canvasUnsaved?: boolean;
  connectors: Connector[];
  // Open the run page for the given run id (manual "Run now").
  onOpenRun: (runId: string) => void;
  // Swaps this panel for the connect flow when there is no cluster to aim a trigger at.
  onConnectCluster: () => void;
  // The Clusters page, which is where a trigger that stopped firing is usually fixed.
  onOpenClusters?: () => void;
};

// Parameter values go into the submitted manifest, which is kept on the run so
// two runs can be compared, so a credential typed here is readable by anyone who
// can read the run. Matched on the name only, and only these: sniffing values for
// things that look secret flags legitimate parameters, and a warning people learn
// to dismiss is worth less than none.
const SECRETISH = [
  "password",
  "passwd",
  "secret",
  "token",
  "apikey",
  "credential",
  "privatekey",
  "accesskey",
];

function looksLikeSecret(name: string): boolean {
  const n = name.toLowerCase().replace(/[^a-z0-9]/g, "");
  return SECRETISH.some((s) => n.includes(s));
}

const TYPES: { value: TriggerType; label: string }[] = [
  { value: "manual", label: "Manual (Run now)" },
  { value: "cron", label: "Schedule (Dagweave starts each run)" },
  { value: "webhook", label: "Webhook" },
  { value: "github", label: "GitHub push" },
  { value: "sns", label: "AWS SNS" },
];

const POLICIES: { value: ConcurrencyPolicy; label: string; row: string }[] = [
  { value: "Allow", label: "Run anyway", row: "" },
  { value: "Forbid", label: "Skip this one", row: "If the last run is still going, skip this one." },
  { value: "Replace", label: "Stop it and start again", row: "If the last run is still going, stop it and start again." },
];

// "" in the filter is every workflow.
const ALL = "";

// Every trigger the team has, grouped by the workflow it fires, with a filter to
// one workflow. A row runs now or opens the side panel, which holds the edit form and
// the rest: enable, parameters, copy URL, a new credential, delete. A new webhook
// reveals its secret once (like the connector enrollment token).
/** Set while an uncopied one-time credential is on screen; App asks it before Back leaves the page. */
export const backGuard: { ask: null | ((proceed: () => void) => void) } = { ask: null };

export function TriggersPage({
  workflows,
  workflowFilter,
  onFilter,
  selectedId,
  onSelect,
  canvasWorkflowId,
  canvasUnsaved,
  connectors,
  onOpenRun,
  onConnectCluster,
  onOpenClusters,
}: Props) {
  const [triggers, setTriggers] = useState<Trigger[]>([]);
  const [loaded, setLoaded] = useState(false);
  const filter = workflowFilter ?? ALL;
  const { ready, can } = useCan();
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [confirming, setConfirming] = useState<Confirmation | null>(null);
  // The server's refusal of a namespace belongs under that field.
  const namespaceError = error?.includes("does not serve the namespace") ? error : null;
  // So does a refusal that opens with an API field's name, said with the field's label instead.
  const fieldError = (field: string, label: string) =>
    error?.startsWith(`${field} `) ? label + error.slice(field.length) : null;
  const bucketError = fieldError("s3Bucket", "Bucket");
  const topicError = fieldError("snsTopicArn", "Topic ARN");

  // Optional runtime parameters for a manual fire. paramsFor
  // is the trigger id whose editor is open (null = closed); paramRows are its
  // name/value rows. Empty/blank rows are dropped, so an untouched editor fires
  // exactly as before.
  const [paramsFor, setParamsFor] = useState<string | null>(null);
  const [paramRows, setParamRows] = useState<
    { name: string; value: string }[]
  >([]);

  function toggleParams(id: string) {
    setParamsFor((cur) => (cur === id ? null : id));
    setParamRows([{ name: "", value: "" }]);
  }
  function setParamRow(i: number, field: "name" | "value", val: string) {
    setParamRows((rows) =>
      rows.map((r, j) => (j === i ? { ...r, [field]: val } : r)),
    );
  }
  function addParamRow() {
    setParamRows((rows) => [...rows, { name: "", value: "" }]);
  }
  function collectParams(
    rows: { name: string; value: string }[],
  ): Record<string, string> | undefined {
    const out: Record<string, string> = {};
    for (const r of rows) {
      const n = r.name.trim();
      if (n) out[n] = r.value;
    }
    return Object.keys(out).length ? out : undefined;
  }

  const narrow = useNarrow();
  // CronWorkflows deployed nowhere, so nothing will start them. Null until every one has answered; a
  // read that fails names nothing.
  const [undeployed, setUndeployed] = useState<WorkflowSummary[] | null>(null);
  useEffect(() => {
    if (!loaded) return;
    let live = true;
    const cron = workflows.filter(
      (w) => w.kind === "CronWorkflow" && !triggers.some((t) => t.workflowId === w.id && t.type === "cron" && t.enabled),
    );
    void Promise.all(
      cron.map((w) =>
        api
          .listScheduleDeployments(w.id)
          .then((d) => (d.length === 0 ? w : null))
          .catch(() => null),
      ),
    ).then((found) => live && setUndeployed(found.filter((w): w is WorkflowSummary => w !== null)));
    return () => {
      live = false;
    };
    // The workflows list is rebuilt on every render, so it is keyed by its ids.
  }, [loaded, triggers, workflows.map((w) => w.id).join()]); // eslint-disable-line react-hooks/exhaustive-deps

  // Only online connectors can serve a run, same as RunModal.
  const online = useMemo(
    () => connectors.filter((c) => c.status === "online"),
    [connectors],
  );

  // New-trigger form state. editing is the trigger the same form edits instead.
  const [creating, setCreating] = useState(false);
  const editing = useMemo(
    () => (selectedId ? (triggers.find((t) => t.id === selectedId) ?? null) : null),
    [triggers, selectedId],
  );
  const showForm = creating || !!selectedId;
  // A link to a trigger that was deleted, or that this account can't see.
  const selectedGone = !!selectedId && loaded && !editing;
  const [formWorkflowId, setFormWorkflowId] = useState("");
  const [connectorId, setConnectorId] = useState(online[0]?.id ?? "");
  const [namespace, setNamespace] = useState("argo");
  const [argoInstanceId, setArgoInstanceId] = useState("");
  const [type, setType] = useState<TriggerType>("manual");
  const [cronSpec, setCronSpec] = useState("0 * * * *");
  const [policy, setPolicy] = useState<ConcurrencyPolicy>("Allow");
  // Webhook only: require signed (HMAC), replay-protected requests.
  const [signed, setSigned] = useState(false);
  // GitHub only: the repo dropdown (populated from GET /api/git/repos) + branch.
  const [repos, setRepos] = useState<GitRepo[]>([]);
  const [missing, setMissing] = useState<string | null>(null);
  const [gitRepo, setGitRepo] = useState("");
  const [gitBranch, setGitBranch] = useState("main");
  // SNS only: the topic ARN binding the trigger to one topic. The server refuses a blank one.
  const [snsTopicArn, setSnsTopicArn] = useState("");
  // S3 only, and only when editing.
  const [s3Bucket, setS3Bucket] = useState("");
  const [s3Prefix, setS3Prefix] = useState("");
  const [s3Suffix, setS3Suffix] = useState("");
  // A webhook's one-time URL and credential, or an SNS trigger's receiver URL,
  // just created or rotated. Shown until dismissed or replaced.
  const [created, setCreated] = useState<CreateTriggerResult | null>(null);
  const [copied, setCopied] = useState(false);
  const [copiedKey, setCopiedKey] = useState(false);
  const [copiedUrl, setCopiedUrl] = useState<string | null>(null);
  // Latched once the one-time credential has been copied, unlike the 1.5s labels above.
  const [credCopied, setCredCopied] = useState(false);

  // The instances the picked connector serves, offered as suggestions.
  const instances = useMemo(
    () => online.find((c) => c.id === connectorId)?.servedInstances ?? [],
    [online, connectorId],
  );

  const connectorName = (id: string) =>
    connectors.find((c) => c.id === id)?.name ?? id;
  const workflowName = (t: Pick<Trigger, "workflowId" | "workflowName">) =>
    t.workflowName || workflows.find((w) => w.id === t.workflowId)?.name || "A deleted workflow";

  const refresh = async () => {
    const list = await api.listTriggers().catch(() => null);
    if (list) setTriggers(list);
    setLoaded(true);
  };

  useEffect(() => {
    void refresh();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // The ask is remembered and not the answer, because empty and failed both look empty.
  const askedForRepos = useRef(false);
  useEffect(() => {
    if (type !== "github" || askedForRepos.current) return;
    askedForRepos.current = true;
    api
      .listGitRepos()
      .then(({ repos: list, unreachable }) => {
        setRepos(list);
        setMissing(unreachableAccountNotice(unreachable));
      })
      .catch(() => setMissing(repoLoadFailedNotice));
  }, [type]);

  // The filter offers every workflow that has a trigger, and the one it was opened on.
  const filterOptions = useMemo(() => {
    const seen = new Map<string, string>();
    for (const t of triggers) seen.set(t.workflowId, workflowName(t));
    if (filter && !seen.has(filter)) {
      seen.set(filter, workflows.find((w) => w.id === filter)?.name ?? "This workflow");
    }
    return [...pickerLabels([...seen])].sort((a, b) => a[1].localeCompare(b[1]));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [triggers, workflows, filter]);

  const groups = useMemo(() => {
    const shown = filter ? triggers.filter((t) => t.workflowId === filter) : triggers;
    const byWorkflow = new Map<string, Trigger[]>();
    for (const t of shown) byWorkflow.set(t.workflowId, [...(byWorkflow.get(t.workflowId) ?? []), t]);
    return [...byWorkflow]
      .map(([id, ts]) => ({ id, name: workflowName(ts[0]), triggers: ts }))
      .sort((a, b) => a.name.localeCompare(b.name));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [triggers, filter, workflows]);

  async function run(id: string, fn: () => Promise<void>) {
    setBusy(id);
    setError(null);
    try {
      await fn();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  // The control that opened the panel gets focus back when it closes.
  const openerKey = useRef<string>("new");
  const pageRef = useRef<HTMLDivElement>(null);

  function shut() {
    // Reopening the form asks again, so a repository granted in between shows up.
    askedForRepos.current = false;
    setCreating(false);
    setParamsFor(null);
    onSelect(undefined);
  }

  // Closing by hand asks first while a one-time credential is still uncopied.
  function closePanel() {
    leaveCredential(shut);
  }

  function openNew() {
    openerKey.current = "new";
    onSelect(undefined);
    setParamsFor(null);
    setCreating(true);
    setFormWorkflowId(filter || canvasWorkflowId || "");
    setConnectorId(online[0]?.id ?? "");
    setNamespace("argo");
    setArgoInstanceId("");
    setType("manual");
  }

  // The same form, filled from the row. Only what PUT accepts can change, so the rest is shown and fixed.
  function openEdit(t: Trigger) {
    openerKey.current = t.id;
    setCreating(false);
    setParamsFor(null);
    onSelect(t.id);
  }

  function fillFrom(t: Trigger) {
    setFormWorkflowId(t.workflowId);
    setConnectorId(t.connectorId);
    setNamespace(t.namespace);
    setArgoInstanceId(t.argoInstanceId ?? "");
    setType(t.type);
    setCronSpec(t.cronSpec ?? "0 * * * *");
    setPolicy(t.concurrencyPolicy ?? "Allow");
    setGitRepo(t.gitRepo ?? "");
    setGitBranch(t.gitBranch ?? "main");
    setSnsTopicArn(t.config?.topicArn ?? "");
    setS3Bucket(t.config?.bucket ?? "");
    setS3Prefix(t.config?.prefix ?? "");
    setS3Suffix(t.config?.suffix ?? "");
  }

  // The form is filled when a trigger's panel opens, from a click or from a link, and not on every refresh.
  useEffect(() => {
    if (editing) fillFrom(editing);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [editing?.id]);

  // The panel takes focus when it opens, so the keyboard lands in it and not behind it.
  const panelHeadRef = useRef<HTMLHeadingElement>(null);
  const closePanelRef = useRef(closePanel);
  closePanelRef.current = closePanel;
  useEffect(() => {
    if (showForm) panelHeadRef.current?.focus();
  }, [showForm, selectedId]);

  // Closing hands focus back to the Edit or New trigger button that opened it, from any way of closing.
  const wasOpen = useRef(false);
  useEffect(() => {
    if (wasOpen.current && !showForm) {
      const root = pageRef.current;
      const key = openerKey.current;
      const opener =
        (key !== "new" && root?.querySelector<HTMLElement>(`[data-opener="${CSS.escape(key)}"]`)) ||
        root?.querySelector<HTMLElement>('[data-opener="new"]');
      opener?.focus();
    }
    wasOpen.current = showForm;
  }, [showForm]);

  // Esc closes the panel from anywhere on the page, unless a question is open or something else took the key.
  useEffect(() => {
    if (!showForm) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented || confirming) return;
      if (document.querySelector(".confirm-overlay, .modal-backdrop")) return;
      closePanelRef.current();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [showForm, confirming]);

  async function saveEdit(t: Trigger) {
    setBusy("__new");
    setError(null);
    try {
      await api.updateTrigger(t.id, {
        namespace: namespace.trim() || "argo",
        argoInstanceId: argoInstanceId.trim() || undefined,
        enabled: t.enabled,
        cronSpec: t.type === "cron" ? cronSpec.trim() : undefined,
        concurrencyPolicy: t.type === "cron" ? policy : undefined,
        snsTopicArn: t.type === "sns" || t.type === "s3" ? snsTopicArn.trim() : undefined,
        s3Bucket: t.type === "s3" ? s3Bucket.trim() : undefined,
        // Not trimmed: both are matched against the key exactly as written.
        s3Prefix: t.type === "s3" ? s3Prefix : undefined,
        s3Suffix: t.type === "s3" ? s3Suffix : undefined,
      });
      shut();
      await refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  async function createTrigger() {
    if (type === "sns" && !snsTopicArn.trim()) {
      setError("Enter the topic ARN. Without it, any AWS account's SNS topic could fire this trigger.");
      return;
    }
    setBusy("__new");
    setError(null);
    setCreated(null);
    setCredCopied(false);
    try {
      const result = await api.createTrigger({
        workflowId: formWorkflowId,
        connectorId,
        namespace: namespace.trim() || "argo",
        argoInstanceId: argoInstanceId.trim() || undefined,
        type,
        enabled: true,
        cronSpec: type === "cron" ? cronSpec.trim() : undefined,
        concurrencyPolicy: type === "cron" ? policy : undefined,
        signed: type === "webhook" ? signed : undefined,
        gitRepo: type === "github" ? gitRepo : undefined,
        gitBranch: type === "github" ? gitBranch.trim() || "main" : undefined,
        snsTopicArn:
          type === "sns" ? snsTopicArn.trim() || undefined : undefined,
      });
      // A webhook reveals its URL and its one credential once; SNS reveals the
      // receiver URL to paste into the subscription; other types just refresh.
      if (result.webhookUrl || result.snsUrl) setCreated(result);
      setSigned(false);
      shut();
      await refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  async function fireNow(id: string) {
    setBusy(id);
    setError(null);
    try {
      // Optional runtime params: only when the params editor is open for this
      // trigger and has at least one named row. Empty keeps
      // today's param-free fire.
      const params = paramsFor === id ? collectParams(paramRows) : undefined;
      const { runId } = await api.fireTrigger(id, params);
      // The run opens over this page; closing this too stepped Back off the run just pushed.
      onOpenRun(runId);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  // A new credential, shown once in the same panel a new webhook's is.
  function askRotate(t: Trigger, key: "secret" | "signing key") {
    const signs = key === "signing key" && !t.signed;
    setConfirming({
      title: signs ? "Switch this webhook to signed requests?" : `Give this webhook a new ${key}?`,
      body: signs
        ? "Its secret stops working now, and every request has to be signed with the new key. You can't switch signing off again."
        : `The old ${key} stops working now, so anything sending to this webhook fails until it has the new one.`,
      action: signs ? "Switch to signing" : `New ${key}`,
      run: () =>
        run(t.id, async () => {
          const result = await api.updateTrigger(
            t.id,
            {
              namespace: t.namespace,
              argoInstanceId: t.argoInstanceId,
              cronSpec: t.cronSpec,
              enabled: t.enabled,
            },
            key === "secret" ? "secret" : "signingKey",
          );
          setCredCopied(false);
          setCreated(result);
          await refresh();
        }),
    });
  }

  async function copyUrl(url: string) {
    await copyText(url);
    setCopiedUrl(url);
    window.setTimeout(() => setCopiedUrl((u) => (u === url ? null : u)), 1500);
  }

  async function copySecret() {
    if (!created?.secret) return;
    await copyText(created.secret);
    setCopied(true);
    setCredCopied(true);
    window.setTimeout(() => setCopied(false), 1500);
  }

  async function copySigningKey() {
    if (!created?.signingKey) return;
    await copyText(created.signingKey);
    setCopiedKey(true);
    setCredCopied(true);
    window.setTimeout(() => setCopiedKey(false), 1500);
  }

  // A lost credential is replaced from the row, which stops the old one working.
  const credName = created?.signingKey ? "signing key" : created?.snsUrl ? "URL" : "secret";
  function leaveCredential(then: () => void) {
    if (!created || credCopied) {
      then();
      return;
    }
    setConfirming(
      created.snsUrl
        ? {
            title: "You haven't copied the URL",
            body: "The subscription needs it. You can copy it again later with Copy URL on the trigger's row.",
            action: "Dismiss",
            run: async () => then(),
          }
        : {
            title: `You haven't copied the ${credName}`,
            body: `You won't see it again, and the webhook doesn't work without it. If it's lost, use New ${credName} on the trigger's row, which stops this one working.`,
            action: "Close anyway",
            run: async () => then(),
          },
    );
  }

  // An uncopied one-time credential survives every way out of the page: a header click, Back and a reload.
  const guarded = !!created && !credCopied;
  const leaveRef = useRef(leaveCredential);
  leaveRef.current = leaveCredential;
  useEffect(() => {
    if (!guarded) return;
    let passing = false;
    const onClick = (e: MouseEvent) => {
      if (passing) return;
      const target = (e.target as Element).closest<HTMLElement>("a[href], button, [role=menuitem]");
      if (!target?.closest(".topbar") || target.matches('[aria-current="page"]')) return;
      e.preventDefault();
      e.stopPropagation();
      leaveRef.current(() => {
        passing = true;
        target.click();
        passing = false;
      });
    };
    // App's popstate handler asks this before it leaves the page, because it unmounts this one first.
    backGuard.ask = (proceed) => {
      window.history.go(1);
      leaveRef.current(() => {
        backGuard.ask = null;
        proceed();
      });
    };
    const onUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = "";
    };
    document.addEventListener("click", onClick, true);
    window.addEventListener("beforeunload", onUnload);
    return () => {
      backGuard.ask = null;
      document.removeEventListener("click", onClick, true);
      window.removeEventListener("beforeunload", onUnload);
    };
  }, [guarded]);

  // The canvas's workflow can have saved a moment ago and not be in the list yet.
  const choices =
    canvasWorkflowId && !workflows.some((w) => w.id === canvasWorkflowId)
      ? [{ id: canvasWorkflowId, name: "The workflow on the canvas" }, ...workflows]
      : workflows;
  const pickable = choices.length > 0;
  const choiceLabels = pickerLabels(choices.map((w) => [w.id, w.name] as const));

  return (
    <div className="ws-page" ref={pageRef}>
      <div className="ws-panel trig-panel">
        <header className="ws-head">
          <h1>Triggers</h1>
          <div className="ws-head-actions">
            {filterOptions.length > 0 && (
              <label className="trigger-filter">
                Workflow
                <select value={filter} onChange={(e) => onFilter(e.target.value || undefined)}>
                  <option value={ALL}>All workflows</option>
                  {filterOptions.map(([id, name]) => (
                    <option key={id} value={id}>
                      {name}
                    </option>
                  ))}
                </select>
              </label>
            )}
            <button
              className="primary"
              data-opener="new"
              aria-disabled={can.write ? undefined : true}
              aria-describedby={can.write ? undefined : "trig-view-only"}
              onClick={() => {
                if (can.write) leaveCredential(openNew);
              }}
            >
              New trigger
            </button>
          </div>
        </header>
        <ViewOnlyNote />
        {ready && !can.write && (
          <p className="view-only-note" id="trig-view-only">
            {viewOnlyNote("add triggers")}
          </p>
        )}

        {created && created.snsUrl && (
          <div className="connector-enroll">
            <p className="modal-hint">
              SNS trigger created. In the AWS console, add an <strong>HTTPS</strong>{" "}
              subscription to your topic with this URL. Dagweave confirms it for you, and there&apos;s no
              secret to copy.
            </p>
            <pre className="connector-helm">{created.snsUrl}</pre>
            <div className="modal-actions">
              <button onClick={() => leaveCredential(() => setCreated(null))}>
                {credCopied ? "Done" : "Dismiss"}
              </button>
              <button
                className="primary"
                onClick={() => {
                  if (!created.snsUrl) return;
                  void copyText(created.snsUrl);
                  setCredCopied(true);
                }}
              >
                Copy URL
              </button>
            </div>
          </div>
        )}

        {created && !created.snsUrl && (
          <div className="connector-enroll">
            {created.signingKey ? (
              <>
                <p className="modal-hint">
                  Copy the signing key now, because you won&apos;t see it
                  again. Send two headers with
                  each request. <code>X-Dagweave-Timestamp</code> is the time in
                  Unix seconds, and <code>X-Dagweave-Signature-256</code> is the
                  hex{" "}
                  <code>HMAC-SHA256(signingKey, timestamp + "." + rawBody)</code>.
                  The example below does both.
                </p>
                <pre className="connector-helm">{created.webhookUrl}</pre>
                <pre className="connector-helm">{created.signingKey}</pre>
                <pre className="connector-helm">{`ts=$(date +%s)
sig=$(printf '%s.%s' "$ts" "$body" \\
  | openssl dgst -sha256 -hmac "$signingKey" -hex | sed 's/^.* //')
curl -X POST "$url" \\
  -H "X-Dagweave-Timestamp: $ts" \\
  -H "X-Dagweave-Signature-256: $sig" \\
  --data "$body"`}</pre>
              </>
            ) : (
              <>
                <p className="modal-hint">
                  To fire this webhook, POST to this URL with the secret in the{" "}
                  <code>X-Dagweave-Webhook-Secret</code> header. Copy the secret
                  now, because you won&apos;t see it again. The URL stays on the
                  trigger&apos;s row.
                </p>
                <pre className="connector-helm">{created.webhookUrl}</pre>
                <pre className="connector-helm">{created.secret}</pre>
              </>
            )}
            <div className="modal-actions">
              <button onClick={() => leaveCredential(() => setCreated(null))}>
                {credCopied ? "Done" : "Dismiss"}
              </button>
              {created.signingKey ? (
                <button className="primary" onClick={() => void copySigningKey()}>
                  {copiedKey ? "Copied" : "Copy signing key"}
                </button>
              ) : (
                <button className="primary" onClick={() => void copySecret()}>
                  {copied ? "Copied" : "Copy secret"}
                </button>
              )}
            </div>
          </div>
        )}


        {error && !showForm && <p className="modal-error">{error}</p>}

        <div className={`trig-body${showForm ? " has-side" : ""}`}>
          <div className="trig-main">
            {undeployed?.filter((w) => !filter || w.id === filter).map((w) => (
              <p className="modal-hint" key={w.id} data-testid="trig-undeployed">
                <a href={routePath({ page: "workflow", workflowId: w.id })}>{w.name || w.id}</a> has a schedule that is
                not deployed, so it will not run.{" "}
                {!(w.can?.write ?? can.write)
                  ? askForEditor("deploy it")
                  : narrow
                    ? "Deploy it from a laptop."
                    : "Open it and choose Deploy schedule."}
              </p>
            ))}
            {groups.length === 0 ? (
              loaded && undeployed && !undeployed.some((w) => !filter || w.id === filter) && (
                <p className="modal-hint">
                  No triggers yet. Add one to fire a workflow on a schedule, from a
                  webhook, or on demand.
                </p>
              )
            ) : (
              <ul className="workflow-list data-list trigger-list">
                <li className="data-head">
                  <span className="trigger-state">State</span>
                  <span className="trigger-target">Target</span>
                  <span className="trigger-source">Source</span>
                  <span className="trigger-detail">Spec</span>
                  {/* One noun, two qualifiers: the only difference is last against next. */}
                  <span className="trigger-last">Last run</span>
                  <span className="trigger-next">Next run</span>
                  <span className="row-acts" />
                </li>
                {groups.map((g) => (
                  <TriggerGroup key={g.id} name={g.name}>
                    {g.triggers.map((t) => {
                      // A grant on the one workflow can let somebody fire it whose role does not.
                      const mayRun = workflows.find((w) => w.id === t.workflowId)?.can?.run ?? can.run;
                      const target = connectorName(t.connectorId);
                      const spec = triggerSpec(t);
                      const policyRow =
                        t.type === "cron" ? POLICIES.find((p) => p.value === t.concurrencyPolicy)?.row : "";
                      return (
                        <li
                          key={t.id}
                          className="data-row trigger-row"
                          aria-current={selectedId === t.id ? "true" : undefined}
                        >
                      <span
                        className={`trigger-state row-state${t.enabled ? " row-state-on" : ""}`}
                      >
                        <span className="trigger-state-mark row-state-mark" aria-hidden="true">
                          {t.enabled ? "◉" : "◌"}
                        </span>
                        {t.enabled ? "ENABLED" : "DISABLED"}
                      </span>
                      <span className="trigger-target row-name" title={target}>
                        {target}
                      </span>
                      <span className="trigger-source row-mono">{t.type}</span>
                      <span className="trigger-detail row-mono" title={spec}>
                        {spec || "—"}
                      </span>
                      <span className="trigger-last row-mono">
                        {t.lastRunId && t.lastFiredAt ? (
                          <button
                            type="button"
                            className="link-button trigger-last-run"
                            title="Open the last run"
                            onClick={() => onOpenRun(t.lastRunId!)}
                          >
                            {timeAgo(t.lastFiredAt)}
                          </button>
                        ) : t.lastFiredAt ? (
                          timeAgo(t.lastFiredAt)
                        ) : (
                          "never"
                        )}
                      </span>
                      <span className="trigger-next row-mono">
                        {t.nextFireAt ? <span title={new Date(t.nextFireAt).toUTCString().replace("GMT", "UTC")}>{fmtWhen(t.nextFireAt)}</span> : "—"}
                      </span>

                          <div className="row-acts">
                            <button
                              className="primary"
                              onClick={() => {
                                if (mayRun) void fireNow(t.id);
                              }}
                              aria-disabled={mayRun ? undefined : true}
                              aria-describedby={mayRun ? undefined : "trig-view-only"}
                              title={mayRun ? undefined : viewOnlyNote("fire triggers")}
                              disabled={busy !== null}
                            >
                              Run now
                            </button>
                            {can.write && (
                              <button
                                data-opener={t.id}
                                onClick={() => leaveCredential(() => openEdit(t))}
                                disabled={busy !== null}
                                aria-label={`Edit trigger ${shortTriggerId(t.id)}`}
                              >
                                Edit
                              </button>
                            )}
                          </div>
                      {policyRow && <div className="trigger-policy">{policyRow}</div>}
                      {t.type === "s3" && t.config?.topicArn && (
                        <div className="trigger-event">Topic {t.config.topicArn}</div>
                      )}
                      {(t.type === "sns" || t.type === "s3") && (
                        <div className={`trigger-event${t.lastEventOutcome === "refused" ? " refused" : ""}`}>
                          {lastEventLine(t)}
                        </div>
                      )}
                      {t.lastError && (
                        <div className="trigger-error" title={t.lastError}>
                          last error: {t.lastError}
                          {onOpenClusters && (
                            <>
                              {" "}
                              <button type="button" className="link-button" onClick={onOpenClusters}>
                                Clusters
                              </button>
                            </>
                          )}
                        </div>
                      )}

                        </li>
                      );
                    })}
                  </TriggerGroup>
                ))}
              </ul>
            )}
          </div>

          {showForm && (
            <aside
              className="trig-side"
              aria-label={editing ? "Edit trigger" : selectedGone ? "Trigger not found" : "New trigger"}
            >
              <div className="trig-side-head">
                <h2 ref={panelHeadRef} tabIndex={-1}>
                  {editing
                    ? `Edit trigger #${shortTriggerId(editing.id)}`
                    : selectedGone
                      ? "Trigger not found"
                      : "New trigger"}
                </h2>
                <button onClick={closePanel}>Close</button>
              </div>
{selectedGone ? (
                <p className="modal-hint">This trigger doesn&apos;t exist, or you can&apos;t see it.</p>
              ) : (
              <>
            {!editing && canvasUnsaved && (
              <p className="modal-hint">
                The workflow on the canvas hasn&apos;t been saved yet, so it isn&apos;t here to
                pick. Add a step and it saves itself.
              </p>
            )}
            {!editing && !pickable ? (
              // A trigger fires a SAVED workflow, and the server refuses one without an
              // id after the form is filled in. Say so before, and say how to get one.
              <p className="modal-hint">
                A trigger fires a saved workflow, and there isn&apos;t one yet. Build one in
                the editor and it saves itself, then come back to add a trigger.
              </p>
            ) : !editing && online.length === 0 ? (
              <p className="modal-hint">
                No cluster is online, and a trigger needs one.{" "}
                <button type="button" className="link-button" onClick={onConnectCluster}>
                  Connect a cluster
                </button>
              </p>
            ) : (
              <>
                <label>
                  Workflow
                  <select
                    value={formWorkflowId}
                    disabled={!!editing}
                    onChange={(e) => setFormWorkflowId(e.target.value)}
                  >
                    <option value="" disabled>
                      Choose a workflow…
                    </option>
                    {editing && !choices.some((w) => w.id === editing.workflowId) && (
                      <option value={editing.workflowId}>{workflowName(editing)}</option>
                    )}
                    {choices.map((w) => (
                      <option key={w.id} value={w.id}>
                        {choiceLabels.get(w.id)}
                      </option>
                    ))}
                  </select>
                </label>

                <label>
                  Cluster
                  <select
                    value={connectorId}
                    disabled={!!editing}
                    onChange={(e) => setConnectorId(e.target.value)}
                  >
                    {editing && !online.some((c) => c.id === editing.connectorId) && (
                      <option value={editing.connectorId}>{connectorName(editing.connectorId)}</option>
                    )}
                    {online.map((c) => (
                      <option key={c.id} value={c.id}>
                        {c.name}
                      </option>
                    ))}
                  </select>
                </label>

                <label>
                  Namespace
                  <input
                    value={namespace}
                    aria-label="Namespace"
                    aria-invalid={namespaceError ? true : undefined}
                    aria-describedby={namespaceError ? "trigger-namespace-error" : undefined}
                    onChange={(e) => {
                      setNamespace(e.target.value);
                      if (namespaceError) setError(null);
                    }}
                  />
                  {namespaceError && (
                    <span id="trigger-namespace-error" className="modal-error" role="alert">
                      {namespaceError}
                    </span>
                  )}
                </label>

                <label>
                  Argo instance (optional)
                  <input
                    value={argoInstanceId}
                    placeholder="default"
                    list="trigger-argo-instances"
                    onChange={(e) => setArgoInstanceId(e.target.value)}
                  />
                  {instances.length > 0 && (
                    <datalist id="trigger-argo-instances">
                      {[...new Set(instances.map((i) => i.argoInstanceId))].map((id) => (
                        <option key={id} value={id} />
                      ))}
                    </datalist>
                  )}
                </label>

                <label>
                  Type
                  <select
                    value={type}
                    disabled={!!editing}
                    onChange={(e) => setType(e.target.value as TriggerType)}
                  >
                    {/* S3 is made through the API only, so it is listed just to name one being edited. */}
                    {(editing?.type === "s3" ? [...TYPES, { value: "s3", label: "AWS S3" }] : TYPES).map((t) => (
                      <option key={t.value} value={t.value}>
                        {t.label}
                      </option>
                    ))}
                  </select>
                </label>
                {editing && (
                  <span className="modal-hint">
                    A trigger&apos;s workflow, cluster and type stay as they were created. To
                    change one, make a new trigger and delete this one.
                  </span>
                )}

                {type === "cron" && (
                  <label>
                    Cron spec
                    <input
                      value={cronSpec}
                      placeholder="0 * * * *"
                      onChange={(e) => setCronSpec(e.target.value)}
                    />
                    <span className="modal-hint">
                      Five fields: minute, hour, day of month, month, day of week.{" "}
                      <code>0 9 * * 1-5</code> runs at 09:00 UTC on weekdays.
                    </span>
                    <SchedulePreview
                      spec={cronSpec}
                      timezone=""
                      className="modal-hint"
                      off={editing && !editing.enabled ? "Disabled: no runs until you enable it." : undefined}
                    />
                  </label>
                )}

                {type === "cron" && (
                  <label>
                    If the last run is still going
                    <select
                      value={policy}
                      onChange={(e) => setPolicy(e.target.value as ConcurrencyPolicy)}
                    >
                      {POLICIES.map((p) => (
                        <option key={p.value} value={p.value}>
                          {p.label}
                        </option>
                      ))}
                    </select>
                    <span className="modal-hint">
                      Only scheduled runs check this. Run now always starts a run.
                    </span>
                  </label>
                )}

                {type === "webhook" && !editing && (
                  <>
                    <label className="settings-check">
                      <input
                        type="checkbox"
                        checked={signed}
                        onChange={(e) => setSigned(e.target.checked)}
                      />
                      Require signed requests (HMAC)
                    </label>
                    <span className="modal-hint">
                      Signed requests can&apos;t be replayed. You&apos;ll see the
                      signing key once, and you can&apos;t turn signing off later.
                    </span>
                  </>
                )}

                {type === "github" && (
                  <>
                    {missing && !editing && <p className="modal-error">{missing}</p>}
                    <label>
                      Repository
                      <select
                        value={gitRepo}
                        disabled={!!editing}
                        onChange={(e) => {
                          const full = e.target.value;
                          setGitRepo(full);
                          const r = repos.find((rp) => rp.fullName === full);
                          if (r?.defaultBranch) setGitBranch(r.defaultBranch);
                        }}
                      >
                        <option value="">Select a repository…</option>
                        {editing && gitRepo && !repos.some((r) => r.fullName === gitRepo) && (
                          <option value={gitRepo}>{gitRepo}</option>
                        )}
                        {repos.map((r) => (
                          <option key={r.fullName} value={r.fullName}>
                            {r.fullName}
                          </option>
                        ))}
                      </select>
                    </label>
                    <label>
                      Branch
                      <input
                        value={gitBranch}
                        placeholder="main"
                        disabled={!!editing}
                        onChange={(e) => setGitBranch(e.target.value)}
                      />
                    </label>
                    <span className="modal-hint">
                      Fires on each push to this branch. Your Dagweave GitHub
                      App&apos;s webhook has to point at this Dagweave.
                    </span>
                  </>
                )}

                {type === "s3" && (
                  <>
                    <label>
                      Bucket
                      <input
                        value={s3Bucket}
                        required
                        aria-label="Bucket"
                        aria-invalid={bucketError ? true : undefined}
                        aria-describedby={bucketError ? "trigger-bucket-error" : undefined}
                        onChange={(e) => {
                          setS3Bucket(e.target.value);
                          if (bucketError) setError(null);
                        }}
                      />
                      {bucketError && (
                        <span id="trigger-bucket-error" className="modal-error" role="alert">
                          {bucketError}
                        </span>
                      )}
                    </label>
                    <label>
                      Key prefix (optional)
                      <input value={s3Prefix} onChange={(e) => setS3Prefix(e.target.value)} />
                    </label>
                    <label>
                      Key suffix (optional)
                      <input value={s3Suffix} onChange={(e) => setS3Suffix(e.target.value)} />
                    </label>
                    <span className="modal-hint">
                      Matched against the object key exactly as written. A leading / or a * is taken
                      literally.
                    </span>
                  </>
                )}

                {(type === "sns" || type === "s3") && (
                  <>
                    <label>
                      Topic ARN
                      <input
                        value={snsTopicArn}
                        required
                        aria-label="Topic ARN"
                        aria-invalid={topicError ? true : undefined}
                        aria-describedby={topicError ? "trigger-topic-error" : undefined}
                        placeholder="arn:aws:sns:us-east-1:123456789012:my-topic"
                        onChange={(e) => {
                          setSnsTopicArn(e.target.value);
                          if (topicError) setError(null);
                        }}
                      />
                      {topicError && (
                        <span id="trigger-topic-error" className="modal-error" role="alert">
                          {topicError}
                        </span>
                      )}
                    </label>
                    <span className="modal-hint">
                      {editing
                        ? "If you change the topic, subscribe the new topic to this trigger's URL."
                        : "Fires on each message to this topic. You'll get a URL to subscribe once the trigger is created."}
                    </span>
                  </>
                )}
              </>
            )}


              {editing && (
                <section className="trig-tools" aria-label="More for this trigger">
                  <div className="trig-tools-row">
                    <button
                      onClick={() =>
                        void run(editing.id, async () => {
                          // PUT requires the full editable fieldset (namespace +
                          // cronSpec), so send the current values with enabled flipped.
                          await api.updateTrigger(editing.id, {
                            namespace: editing.namespace,
                            argoInstanceId: editing.argoInstanceId,
                            cronSpec: editing.cronSpec,
                            enabled: !editing.enabled,
                          });
                          await refresh();
                        })
                      }
                      disabled={busy !== null}
                    >
                      {editing.enabled ? "Disable" : "Enable"}
                    </button>
                    <button onClick={() => toggleParams(editing.id)} disabled={busy !== null}>
                      {paramsFor === editing.id ? "Hide parameters" : "Parameters"}
                    </button>
                    {(editing.webhookUrl || editing.snsUrl) && (
                      <button onClick={() => void copyUrl((editing.webhookUrl || editing.snsUrl)!)}>
                        {copiedUrl === (editing.webhookUrl || editing.snsUrl) ? "Copied" : "Copy URL"}
                      </button>
                    )}
                    {editing.type === "webhook" && !editing.signed && (
                      <button onClick={() => askRotate(editing, "secret")} disabled={busy !== null}>
                        New secret
                      </button>
                    )}
                    {editing.type === "webhook" && (
                      <button onClick={() => askRotate(editing, "signing key")} disabled={busy !== null}>
                        New signing key
                      </button>
                    )}
                    <button
                      className="danger"
                      aria-disabled={can.delete ? undefined : true}
                      aria-describedby={can.delete ? undefined : "trig-delete-why"}
                      onClick={() =>
                        can.delete &&
                        setConfirming({
                          title: `Delete this ${triggerTypeName(editing.type)} trigger?`,
                          body: `Runs on ${connectorName(editing.connectorId)}${triggerSpec(editing) ? ` (${triggerSpec(editing)})` : ""}. It will stop firing this workflow.`,
                          action: "Delete",
                          run: () =>
                            run(editing.id, async () => {
                              await api.deleteTrigger(editing.id);
                              shut();
                              await refresh();
                            }),
                        })
                      }
                      disabled={busy !== null}
                    >
                      Delete
                    </button>
                  </div>
                  {!can.delete && (
                    <p className="modal-hint" id="trig-delete-why">
                      {ASK_TO_DELETE}
                      {editing.enabled && " You can disable it instead."}
                    </p>
                  )}
                      {paramsFor === editing.id && (
                        <div className="trigger-params">
                          <p className="modal-hint">
                            Optional. Leave them blank to use the workflow&apos;s
                            defaults.
                          </p>
                          {paramRows.map((row, i) => (
                            <div className="trigger-param-row" key={i}>
                              <input
                                placeholder="name"
                                value={row.name}
                                onChange={(e) => setParamRow(i, "name", e.target.value)}
                              />
                              <input
                                placeholder="value"
                                value={row.value}
                                onChange={(e) =>
                                  setParamRow(i, "value", e.target.value)
                                }
                              />
                            </div>
                          ))}
                          {paramRows.some((r) => looksLikeSecret(r.name)) && (
                            <p className="param-secret-note">
                              Anyone who can see this run can see these values. For a
                              credential, use a Kubernetes secret instead.
                            </p>
                          )}
                          <div className="trig-tools-row">
                            <button onClickCapture={(e) => focusNewRow(e.currentTarget.parentElement!.parentElement)} onClick={addParamRow} disabled={busy !== null}>
                              Add parameter
                            </button>
                            <button onClick={() => void fireNow(editing.id)} disabled={busy !== null}>
                              Run with these parameters
                            </button>
                          </div>
                        </div>
                      )}

                </section>
              )}
              {error && !namespaceError && !bucketError && !topicError && <p className="modal-error">{error}</p>}
              <div className="modal-actions">
                <button onClick={closePanel}>Cancel</button>
                {editing ? (
                  <button
                    className="primary"
                    disabled={busy !== null || (editing.type === "cron" && !cronSpec.trim())}
                    onClick={() => void saveEdit(editing)}
                  >
                    {busy === "__new" ? "Saving…" : "Save changes"}
                  </button>
                ) : (
                  pickable &&
                  online.length > 0 && (
                    <button
                      className="primary"
                      disabled={
                        busy !== null ||
                        !formWorkflowId ||
                        !connectorId ||
                        (type === "cron" && !cronSpec.trim()) ||
                        (type === "github" && (!gitRepo || !gitBranch.trim()))
                      }
                      onClick={() => void createTrigger()}
                    >
                      {busy === "__new" ? "Creating…" : "Create trigger"}
                    </button>
                  )
                )}
              </div>
              </>
              )}
            </aside>
          )}
        </div>
      </div>

      {confirming && (
        <ConfirmDialog
          confirmation={confirming}
          onClose={() => setConfirming(null)}
        />
      )}
    </div>
  );
}

// One workflow's triggers, under its name.
function TriggerGroup({ name, children }: { name: string; children: ReactNode }) {
  return (
    <>
      <li className="trigger-group">{name}</li>
      {children}
    </>
  );
}
