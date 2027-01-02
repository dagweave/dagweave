"use client";

import { useEffect, useRef, useState, type ReactNode } from "react";
import { featuresOff, featuresOffNote } from "./clusterCapability";
import { usePane } from "./useDialog";
import { useLeaveGuard } from "./settingsGuard";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";
import { ShareModal } from "./ShareModal";
import { ApiError } from "./api";
import { useCan } from "./useCan";
import { copyText } from "./yamlActions";
import { timeAgo } from "./timeAgo";
import { unreadNotice } from "./unreadNotice";
import { MachinesSection } from "./MachinesSection";
import { DataSourcesSection } from "./DataSourcesSection";
import type {
  Connector,
  ConnectorLogs,
  ConnectorStatus,
  CreateConnectorResult,
} from "./types";

type Props = {
  connectors: Connector[];
  // Set when the read behind `connectors` never answered, so the empty array is a
  // missing answer and not a missing cluster. While it holds, this modal says so
  // and does not tell a team with a healthy fleet they have never enrolled one.
  unread?: boolean;
  // replaces is the cluster a new token stands in for, so its own name is not a duplicate.
  onCreate: (name: string, replaces?: string) => Promise<CreateConnectorResult>;
  onDelete: (id: string) => Promise<void>;
  // The connector's own pod logs; rejects with the server's 403 for a non-admin.
  onLogs: (id: string) => Promise<ConnectorLogs>;
  // Opens Runs filtered to one of the caller's machines.
  onMachineRuns?: (id: string) => void;
  // Set when opened as the just-in-time step off the Run action: the user hit Run
  // with no connector able to serve it, so frame enrollment as "connect to run"
  // instead of a bare connector manager.
  runIntent?: boolean;
  // The workflow open in the editor, whose clusters can be ranked here; none when only the settings page is open.
  rankSection?: ReactNode;
  // Opened from the test panel to add a data source, so that form is open on arrival.
  addSource?: boolean;
  // Set while the connect intent is held and a cluster is online: the way back to what Run left.
  connectedBack?: { label: string; onBack: () => void };
  // Opens the team's Notifications, where the offline alert is set.
  onAlerts?: () => void;
};

// The run panel's phase marks, reused: a shape, then the word.
const STATE_MARK: Record<ConnectorStatus, string> = {
  online: "◉",
  pending: "◷",
  offline: "✗",
};
const STATE_CLASS: Record<ConnectorStatus, string> = {
  online: "row-state-on",
  pending: "row-state-wait",
  offline: "row-state-bad",
};

// The Secret holding a cluster's key, as the connector chart names it. The release is the
// cluster's name, in the namespace the Add cluster command installs into.
const identitySecret = (release: string) =>
  `${release.includes("connector") ? release : `${release}-connector`}-identity`;
const deleteIdentity = (release: string) =>
  `kubectl -n connector-system delete secret ${identitySecret(release)}`;

// The column is too narrow to say where the digits come from, so the cell does.
const KEY_TITLE = "The first 48 bits of the sha256 of this cluster's public key";

// What an online cluster with no Argo is told, by the server's reason.
const UNSERVED_NOTE = {
  "old-chart": "Connected, but it can't run workflows yet. It was installed with an older chart. Upgrade it with this command.",
  bundled:
    "Connected, but it can't run workflows: it reports no Argo. This cluster is part of your Dagweave server's own Helm release. Check that release's connector.* values.",
  "bundled-off":
    "Connected, but it can't run workflows. Your Dagweave server's chart has its connector turned off (installConnector: false), so this row goes offline 5 minutes after its last heartbeat. Remove it, or set installConnector: true.",
  "no-argo":
    "Connected, but it can't run workflows: it reports no Argo. Check that the connector's ArgoConnection still exists in this cluster.",
};

// A typed name is never corrected by anything the machine says later, so show both.
const ORIGIN_TITLE =
  "The name the cluster gave when it connected: the cluster ID from the helm install. A machine signed in with dagweave login is listed under Your machines instead.";

// Said in place of the empty-state copy, which is a claim about the team's
// clusters that a request nobody got an answer to cannot support.
const UNREAD_NOTICE = unreadNotice(
  "this team's clusters",
  "a team without a cluster",
  "Reload to try again.",
);

// clusterVersions names what the connector found on the cluster. A connector too
// old to report them, or one that has not seen a run yet, shows nothing here
// and not a version we would be guessing at.
function clusterVersions(c: Connector): string {
  const instances = c.servedInstances ?? [];
  const argo = instances.find((s) => s.argoVersion)?.argoVersion;
  const kube = instances.find((s) => s.kubernetesVersion)?.kubernetesVersion;
  const parts: string[] = [];
  if (argo) parts.push(`Argo ${argo}`);
  // A controller that answered without the version metric predates v3.6.0.
  else if (instances.some((s) => s.argoVersionSource === "pre-metric"))
    parts.push("Argo before v3.6.0");
  if (kube) parts.push(`Kubernetes ${kube}`);
  return parts.join(" · ");
}

// The cluster the enrollment command needs somewhere to land. Same shape as the
// connector repo's `make k3d-up`, on the Argo major this codebase compiles against.
const LOCAL_CLUSTER_CMDS = [
  "k3d cluster create dagweave --wait",
  "kubectl create namespace argo",
  "kubectl apply -n argo --server-side -f https://github.com/argoproj/argo-workflows/releases/download/v4.1.8/quick-start-minimal.yaml",
].join("\n");

// The endpoint the command points the connector at, or null when it carries none.
function helmEndpoint(cmd: string): string | null {
  return /dagweaveEndpoint=(\S+)/.exec(cmd)?.[1] ?? null;
}

function isLoopback(url: string): boolean {
  try {
    return ["localhost", "127.0.0.1", "[::1]", "0.0.0.0"].includes(new URL(url).hostname);
  } catch {
    return false;
  }
}

// The server builds the endpoint from the host it was reached on, which behind the web app's proxy
// is the API's own address. A command with a loopback address in it can only work on the machine
// it was copied from, so it is re-pointed at the address this page was opened on.
export function publicHelmCommand(cmd: string, origin: string): string {
  const endpoint = helmEndpoint(cmd);
  if (!endpoint || !isLoopback(endpoint) || isLoopback(origin)) return cmd;
  return cmd.replace(endpoint, origin);
}

// k3d reaches the machine it runs on as host.k3d.internal, not as localhost.
function localMachineCommands(cmd: string): string {
  const endpoint = helmEndpoint(cmd);
  let onMachine = cmd;
  if (endpoint && isLoopback(endpoint)) {
    const port = new URL(endpoint).port;
    onMachine = cmd.replace(endpoint, `http://host.k3d.internal${port ? `:${port}` : ""}`);
  }
  return `${LOCAL_CLUSTER_CMDS}\n${onMachine}`;
}

// Chart 0.9.0 renders the ArgoConnection, so the helm command is the whole setup.
const GITOPS_DOCS = "https://docs.dagweave.com/connector/#install-with-flux-or-argo-cd";

// Enrollment hands out a helm command for "your cluster". A first-run user has no
// cluster, so the command was a dead end: this is the way out of it, folded shut so
// it costs nothing to the operator who already has one.
function NoClusterRecipe() {
  const [copied, setCopied] = useState(false);
  async function copy() {
    await copyText(LOCAL_CLUSTER_CMDS);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1500);
  }
  return (
    <details className="connector-no-cluster">
      <summary>No cluster yet? Start one on your machine</summary>
      <p className="modal-hint">
        These three commands create a single-node cluster with Argo Workflows
        installed. You need docker, <code>k3d</code>, <code>kubectl</code> and{" "}
        <code>helm</code>. Already running Argo Workflows somewhere? Skip this and
        add that cluster.
      </p>
      <pre className="connector-helm">{LOCAL_CLUSTER_CMDS}</pre>
      <div className="modal-actions">
        <button onClick={() => void copy()}>
          {copied ? "Copied" : "Copy commands"}
        </button>
      </div>
    </details>
  );
}

// Manage connectors: list with status badges, add one (which returns a one-time
// enrollment token + helm command), and delete. Mutations run through the parent
// (which refreshes the list); this component drives the actions and surfaces
// busy/error state. Modeled on WorkflowsPage.
export function ConnectorsModal({
  connectors,
  unread,
  onCreate,
  onDelete,
  onLogs,
  onMachineRuns,
  runIntent,
  addSource = false,
  rankSection,
  connectedBack,
  onAlerts,
}: Props) {
  const dialog = usePane();
  // Adding, sharing and removing a cluster is admin work. Until the answer arrives nothing is hidden.
  const { ready, can } = useCan();
  const admin = can.delete;
  const backRef = useRef<HTMLButtonElement>(null);
  const hasBack = !!connectedBack;
  // The line appears by itself when the cluster answers, so focus follows it.
  useEffect(() => {
    if (hasBack) backRef.current?.focus();
  }, [hasBack]);
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  // The server said this name is taken, which the form shows under the field.
  const [taken, setTaken] = useState<{ name: string; text: string } | null>(null);
  const errorRef = useRef<HTMLParagraphElement>(null);
  // Empty, this left the connect-to-run panel's only button disabled on arrival.
  const [name, setName] = useState(connectors.length === 0 ? "my-cluster" : "");
  // Fetched on demand and dropped on close; a privileged read should not linger.
  const [logsFor, setLogsFor] = useState<string | null>(null);
  const [keyFor, setKeyFor] = useState<string | null>(null);
  // Reaching a cluster is its own permission, so a connector is shared on its own
  // row and not inherited from a workflow somebody can already run.
  const [sharing, setSharing] = useState<{ id: string; name: string } | null>(null);
  const [logs, setLogs] = useState<ConnectorLogs | null>(null);
  const [logsError, setLogsError] = useState<string | null>(null);
  // The just-created connector's one-time enrollment details (token + helm
  // command). Shown until dismissed / another is created.
  const [created, setCreated] = useState<CreateConnectorResult | null>(null);
  const [copied, setCopied] = useState(false);
  const [copiedOnce, setCopiedOnce] = useState(false);
  const [localOpen, setLocalOpen] = useState(false);
  const [confirming, setConfirming] = useState<Confirmation | null>(null);
  // The list is the main view, so the add form waits for its button. With no clusters there is nothing else to do.
  const [adding, setAdding] = useState(false);
  const clusters = connectors.filter((c) => c.kind !== "local");
  const showAdd = admin && (adding || connectors.length === 0);
  const key = (n: string) => n.trim().toLowerCase();
  const dupText = (n: string) => "A cluster named " + n.trim() + " already exists in this team.";
  // Machines are a person's own and share hostnames, so only the team's clusters count.
  const clash = connectors.some((c) => c.kind !== "local" && key(c.name) === key(name));
  const duplicate = name.trim() !== "" && (clash || taken?.name === key(name));
  const duplicateText = taken?.name === key(name) && !clash ? taken.text : dupText(name);
  // A failure lands where the person is looking: right under the section heading.
  useEffect(() => {
    if (error) errorRef.current?.focus();
  }, [error]);

  async function run(id: string, fn: () => Promise<void>, what: string) {
    setBusy(id);
    setError(null);
    try {
      await fn();
    } catch (e) {
      setError(what + " " + (e instanceof Error ? e.message : String(e)));
    } finally {
      setBusy(null);
    }
  }

  async function addConnector() {
    const trimmed = name.trim();
    if (!trimmed || duplicate) return;
    setBusy("__new");
    setError(null);
    setCreated(null);
    try {
      const result = await onCreate(trimmed);
      setCreated(result);
      setCopiedOnce(false);
      setName("");
      setAdding(false);
    } catch (e) {
      const text = e instanceof Error ? e.message : String(e);
      if (e instanceof ApiError && e.status === 409) setTaken({ name: key(trimmed), text });
      else setError("Couldn't add the cluster. " + text);
    } finally {
      setBusy(null);
    }
  }

  // Fresh tail on each open. No streaming, no polling: you ask this once.
  async function toggleLogs(id: string) {
    if (logsFor === id) {
      setLogsFor(null);
      setLogs(null);
      setLogsError(null);
      return;
    }
    setLogsFor(id);
    setLogs(null);
    setLogsError(null);
    setBusy(id);
    try {
      setLogs(await onLogs(id));
    } catch (e) {
      setLogsError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  async function copyHelm() {
    if (!created) return;
    await copyText(publicHelmCommand(created.helmCommand, window.location.origin));
    setCopied(true);
    setCopiedOnce(true);
    window.setTimeout(() => setCopied(false), 1500);
  }

  // A token is shown once, so a lost one is replaced and not recovered: the old connector goes, so its token stops working.
  async function newToken(id: string, clusterName: string) {
    await run(id, async () => {
      // Create first: if it fails, the old cluster and its token are still there.
      const made = await onCreate(clusterName, id);
      setCreated(made);
      setCopiedOnce(false);
      await onDelete(id);
    }, "Couldn't add the cluster.");
  }

  // The token is shown once, so leaving before it is copied would lose it for good.
  useLeaveGuard(
    created && !copiedOnce ? "The new cluster's token is not copied yet. You won't see it again." : null,
  );
  const createdCmd = created ? publicHelmCommand(created.helmCommand, window.location.origin) : "";
  const loopbackCmd = created ? isLoopback(helmEndpoint(createdCmd) ?? "") : false;

  return (
    <div className="settings-pane">
      <div
        className="modal mid"
        role="region"
        aria-label="Clusters"
        tabIndex={-1}
        ref={dialog.panel}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="code-header">
          <h2>
            {runIntent && !unread
              ? "Connect your cluster to run"
              : "Clusters"}
          </h2>
          <div className="code-actions">
          </div>
        </div>

        {/* Until a cluster has connected once, the words come before anything that asks for one. */}
        {!unread && connectors.every((c) => c.status === "pending") && (
          <p className="modal-hint" data-testid="cluster-what">
            A cluster is one or more computers managed by Kubernetes, and a run's steps can happen there. Argo
            Workflows is the software on the cluster that runs them. helm is the tool that installs Dagweave's
            connector there, so the cluster can take your runs.
          </p>
        )}

        {connectedBack && (
          <div className="connector-connected">
            <p role="status">Cluster connected.</p>
            <button className="primary" ref={backRef} onClick={connectedBack.onBack}>
              {connectedBack.label}
            </button>
          </div>
        )}

        <MachinesSection onRuns={onMachineRuns} />

        <div className="connector-section-head">
          <h3 className="connector-step">Team clusters</h3>
          {admin && !showAdd && (
            <button onClick={() => setAdding(true)} disabled={busy !== null}>
              Add cluster
            </button>
          )}
        </div>
        {error && (
          <p className="modal-error" role="alert" tabIndex={-1} ref={errorRef}>
            {error}
          </p>
        )}
        {ready && !admin && !(runIntent && !unread && clusters.length === 0) && (
          <p className="view-only-note" role="status">
            Only owners and admins can add, share or remove clusters. Ask an admin of this team.
          </p>
        )}
        {unread ? (
          <p className="modal-error" data-testid="connector-unread">
            {UNREAD_NOTICE}
          </p>
        ) : (
          runIntent && (
            <p className="connector-run-intent">
              {clusters.length > 0 && !clusters.some((c) => c.status === "online")
                ? "Your run has not started, because none of this team's clusters is online. The list below says what each one is waiting for. When one is online, press Run again."
                : admin
                  ? "Building a workflow never needs a cluster. Running one does. Add a cluster below, run the helm command it gives you, then press Run."
                  : "Building a workflow never needs a cluster. Running one does. Ask an owner or admin of this team to add one, then press Run. Your workflow is kept."}
            </p>
          )
        )}

        {created && (
          <div className="connector-enroll">
            <h3 className="connector-step">Connect {created.name}</h3>
            <p className="modal-hint">
              Run this in a Kubernetes cluster that has Argo Workflows. It contains a
              token that is shown <strong>once</strong>, so copy it now.
            </p>
            {loopbackCmd ? (
              <p className="modal-hint" data-testid="connect-loopback">
                This server is reachable only at {helmEndpoint(createdCmd)}, which is this machine. A cluster
                anywhere else could never reach it, so there is no command to copy for one. Open Dagweave at
                its public address, or run the cluster on this machine with the commands below.
              </p>
            ) : (
              <>
                <pre className="connector-helm">{createdCmd}</pre>
                <details className="connector-no-cluster">
                  <summary>What this installs</summary>
                  <p className="modal-hint">
                    A connector in its own namespace. It connects out to this server, so it needs no open port. By
                    default it may, across the whole cluster:
                  </p>
                  <ul className="modal-hint">
                    <li>Create, change and delete Argo workflows, templates and schedules</li>
                    <li>Read pods, their logs and resource use, events and config maps</li>
                    <li>Delete pods</li>
                    <li>
                      Read secrets by name. A workflow it creates can also mount any secret in that workflow&apos;s
                      namespace.
                    </li>
                  </ul>
                  <p className="modal-hint">
                    A log shipper also runs on every node. It can list pods, namespaces and nodes.
                  </p>
                </details>
              </>
            )}
            <details
              className="connector-no-cluster"
              data-testid="connect-local"
              open={loopbackCmd || undefined}
              onToggle={(e) => setLocalOpen(e.currentTarget.open)}
            >
              <summary>Run on this machine</summary>
              {(loopbackCmd || localOpen) && (
                <>
                  <p className="modal-hint">
                    Run these in order, in one terminal. They start a cluster with Argo Workflows and enrol it.
                  </p>
                  <pre className="connector-helm">{localMachineCommands(createdCmd)}</pre>
                  <div className="modal-actions">
                    <button onClick={() => void copyText(localMachineCommands(createdCmd))}>Copy these commands</button>
                  </div>
                </>
              )}
            </details>
            <p className="modal-hint">
              Workflows run in the <code>argo</code> namespace. To use others, add{" "}
              <code>{"--set 'argoConnection.namespaces={argo,team-a}'"}</code>.
              Installing with Flux or Argo CD?{" "}
              <a href={GITOPS_DOCS} target="_blank" rel="noreferrer">
                Follow the GitOps guide
              </a>
              .
            </p>
            <div className="modal-actions">
              {!loopbackCmd && (
                <button className="primary" onClick={() => void copyHelm()}>
                  {copied ? "Copied" : "Copy command"}
                </button>
              )}
              {admin && (
                <button onClick={() => void newToken(created.id, created.name)} disabled={busy !== null}>
                  New token
                </button>
              )}
              <button onClick={() => setCreated(null)}>Done</button>
            </div>
          </div>
        )}

        {connectors.length === 0 && !unread && !admin && (
          <p className="modal-hint">No clusters yet. Ask an admin of this team to add one.</p>
        )}
        {connectors.length === 0 && !unread && admin && (
          <>
            <p className="modal-hint">
              No clusters yet. Name one below and Dagweave gives you a helm command
              to run in a Kubernetes cluster that has Argo Workflows. Your runs go
              there once it connects.
            </p>
            <NoClusterRecipe />
          </>
        )}

        {showAdd && (
          <form
            className="workflow-rename connector-add"
            onSubmit={(e) => {
              e.preventDefault();
              void addConnector();
            }}
          >
            <label className="connector-name-field">
              Name the new cluster
              <input
                value={name}
                placeholder="e.g. prod-eu or staging"
                onChange={(e) => setName(e.target.value)}
                autoFocus={adding}
                aria-invalid={duplicate || undefined}
                aria-describedby={duplicate ? "cluster-name-taken" : undefined}
              />
            </label>
            {duplicate && (
              <p className="modal-error" id="cluster-name-taken">
                {duplicateText}
              </p>
            )}
            <button
              className="primary"
              type="submit"
              aria-disabled={duplicate || undefined}
              disabled={busy !== null || !name.trim()}
            >
              {busy === "__new" ? "Adding…" : "Add cluster"}
            </button>
            {adding && connectors.length > 0 && (
              <button type="button" onClick={() => setAdding(false)}>
                Cancel
              </button>
            )}
          </form>
        )}

        {connectors.length > 0 && (
          <ul className="workflow-list data-list connector-list">
            <li className="data-head">
              <span className="conn-state">State</span>
              <span className="conn-name">Name</span>
              <span className="conn-key">Fingerprint</span>
              <span className="conn-versions">Versions</span>
              <span className="conn-seen">Last seen</span>
              <span className="row-acts" />
            </li>
            {connectors.map((c) => {
              // The panel above already shows this one's command, so the row does not repeat it.
              const justCreated = created?.id === c.id;
              const versions = [c.connectorVersion, clusterVersions(c)]
                .filter(Boolean)
                .join(" · ");
              const off = featuresOff(c);
              return (
                <li
                  key={c.id}
                  className={`connector-item data-row connector-${c.status}`}
                >
                  <span className={`conn-state row-state ${c.unresponsive ? "row-state-wait" : STATE_CLASS[c.status]}`}>
                    <span className="row-state-mark" aria-hidden="true">
                      {c.unresponsive ? "!" : STATE_MARK[c.status]}
                    </span>
                    {c.unresponsive ? "NOT RESPONDING" : c.status.toUpperCase()}
                  </span>
                  <span className="conn-name row-name" title={c.name}>
                    {c.name}
                    {c.clusterId && (
                      <span className="conn-origin" title={ORIGIN_TITLE}>
                        {c.clusterId}
                      </span>
                    )}
                  </span>
                  {/* Two rows side by side are what show the clusters share no key. */}
                  <span
                    className="conn-key row-mono"
                    title={c.keyFingerprint ? KEY_TITLE : undefined}
                  >
                    {c.keyFingerprint || "—"}
                  </span>
                  <span className="conn-versions row-mono" title={versions}>
                    {versions
                      ? [c.connectorVersion, ...clusterVersions(c).split(" · ")]
                          .filter(Boolean)
                          .map((v) => (
                            <span key={v} className="conn-ver-line">
                              {v}
                            </span>
                          ))
                      : "—"}
                  </span>
                  <span className="conn-seen row-mono">
                    {c.status !== "pending" && c.lastSeenAt
                      ? timeAgo(c.lastSeenAt)
                      : "—"}
                  </span>
                  <div className="row-acts">
                    {admin && c.status !== "pending" && (
                      <button
                        onClick={() => void toggleLogs(c.id)}
                        disabled={busy !== null}
                        aria-expanded={logsFor === c.id}
                      >
                        {logsFor === c.id ? "Hide logs" : "Logs"}
                      </button>
                    )}
                    {admin && c.status !== "pending" && (
                      <button
                        onClick={() => setSharing({ id: c.id, name: c.name })}
                        disabled={busy !== null}
                      >
                        Share
                      </button>
                    )}
                    {admin && c.status !== "pending" && !c.bundled && (
                      <button
                        onClick={() => setKeyFor(keyFor === c.id ? null : c.id)}
                        aria-expanded={keyFor === c.id}
                      >
                        Replace key
                      </button>
                    )}
                    {admin && (
                      <button
                        className="danger"
                        onClick={() =>
                          setConfirming({
                            title: `Remove the cluster ${c.name} from Dagweave?`,
                            body: "Runs and triggers that use it stop working. Dagweave stays installed in the cluster until you run helm uninstall there.",
                            action: "Remove",
                            run: () => run(c.id, () => onDelete(c.id), `Couldn't remove ${c.name}.`),
                          })
                        }
                        disabled={busy !== null}
                      >
                        Remove
                      </button>
                    )}
                  </div>

                  {keyFor === c.id && (
                    <div className="connector-hint">
                      <p className="modal-hint">
                        There is no way to replace the key in place. Remove this cluster, run helm uninstall in
                        it, delete the Secret {identitySecret(c.name)}, then add it again. Runs and triggers that
                        use this cluster stop working.
                      </p>
                      <pre className="connector-helm">{deleteIdentity(c.name)}</pre>
                      <div className="modal-actions">
                        <button onClick={() => void copyText(deleteIdentity(c.name))}>Copy command</button>
                      </div>
                    </div>
                  )}

                  {(c.servedInstances?.length ?? 0) > 0 && (
                    <div className="conn-namespaces" data-testid="conn-namespaces">
                      Runs in{" "}
                      {c.servedInstances!.map((si, i) => (
                        <span key={`${si.argoInstanceId}/${si.namespace}`}>
                          {i > 0 && ", "}
                          <code>{si.namespace}</code>
                          {!si.healthy && <span className="row-state-bad"> (not healthy)</span>}
                        </span>
                      ))}
                    </div>
                  )}

                  {/* Said here, on the cluster, before a run finds out the hard way. */}
                  {off.length > 0 && (
                    <div className="connector-hint connector-hint-features">
                      <div className="connector-features">
                        {off.map((f) => (
                          <span key={f.name} className="badge feature-off">
                            {f.name} off
                          </span>
                        ))}
                      </div>
                      <p className="modal-hint">{featuresOffNote(off)}</p>
                    </div>
                  )}

                  {c.unservedReason && (
                    <div className="connector-hint connector-hint-unserved">
                      <p className="modal-hint">{UNSERVED_NOTE[c.unservedReason]}</p>
                      {c.unservedReason === "old-chart" && c.upgradeCommand && (
                        <>
                          <pre className="connector-helm">{c.upgradeCommand}</pre>
                          <div className="modal-actions">
                            <button onClick={() => void copyText(c.upgradeCommand ?? "")}>
                              Copy command
                            </button>
                          </div>
                        </>
                      )}
                    </div>
                  )}

                  {c.status === "pending" && (
                    <div className="connector-hint connector-hint-pending">
                      <span className="connector-waiting">
                        <span className="connector-waiting-dot" aria-hidden="true" />
                        Waiting for the cluster to connect…
                      </span>
                      <p className="modal-hint">
                        {justCreated
                          ? "Run the command above. This row turns online by itself when the cluster connects."
                          : admin
                            ? "Run the helm command you copied when you added this cluster. Lost it? Make a new token, which replaces this one."
                            : "Waiting for the helm command that was copied when this cluster was added. Lost it? Ask an admin of this team for a new token."}
                      </p>
                      {admin && !justCreated && (
                        <button onClick={() => void newToken(c.id, c.name)} disabled={busy !== null}>
                          New token
                        </button>
                      )}
                    </div>
                  )}

                  {c.unresponsive && c.lastSeenAt && (
                    <div className="connector-hint">Last heard from {timeAgo(c.lastSeenAt)}. It counts as offline after 5 minutes.</div>
                  )}
                  {c.status === "offline" && !c.disconnected && (
                    <div className="connector-hint connector-hint-offline">
                      <p className="modal-hint">
                        This cluster has stopped checking in
                        {c.lastSeenAt ? ` (last seen ${timeAgo(c.lastSeenAt)})` : ""}.
                        Check that Dagweave is still running in it.
                      </p>
                      <p className="modal-hint">
                        Dagweave cannot start new runs here until it is back. Schedule and webhook
                        triggers that run only here miss their turn. Runs already started carry on if
                        the cluster itself is up, and their status catches up when it reconnects.
                      </p>
                      {admin && onAlerts && (
                        <button className="link-button" onClick={onAlerts}>
                          Choose who is alerted when a cluster goes offline
                        </button>
                      )}
                    </div>
                  )}

                  {/* A machine that said goodbye has no cluster to check. */}
                  {c.status === "offline" && c.disconnected && (
                    <div className="connector-hint connector-hint-disconnected">
                      <p className="modal-hint">
                        Not running anything
                        {c.lastSeenAt ? ` (last seen ${timeAgo(c.lastSeenAt)})` : ""}.
                        It goes back online when its next run starts. Nobody gets an
                        offline alert while it is idle.
                      </p>
                    </div>
                  )}

                  {logsFor === c.id && (
                    <div className="connector-logs">
                      {/* Say whose logs these are: not the run's steps, and one of two replicas. */}
                      <p className="modal-hint">
                        Logs from Dagweave&apos;s connector in this cluster, not your step logs.
                        {logs?.podName ? ` From pod ${logs.podName}, the replica connected to Dagweave.` : ""}
                        {logs?.truncated ? " Older lines were dropped." : ""}
                      </p>
                      {logsError ? (
                        <p className="modal-error">{logsError}</p>
                      ) : logs === null ? (
                        <p className="modal-hint">Fetching logs…</p>
                      ) : logs.lines.length === 0 ? (
                        <p className="modal-hint">
                          Nothing logged since it last started.
                        </p>
                      ) : (
                        <pre className="connector-log-lines">
                          {logs.lines.join("\n")}
                        </pre>
                      )}
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
        )}

        {!unread && (
          <DataSourcesSection connectors={connectors} openForm={addSource} />
        )}

        {rankSection}
      </div>

      {confirming && (
        <ConfirmDialog
          confirmation={confirming}
          onClose={() => setConfirming(null)}
        />
      )}

      {sharing && (
        <ShareModal
          objType="connector"
          id={sharing.id}
          name={sharing.name}
          onClose={() => setSharing(null)}
        />
      )}
    </div>
  );
}
