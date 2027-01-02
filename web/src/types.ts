// Shared domain + IR types. The IR is the exact contract the backend parses.

export type PortType = "parameter" | "artifact";

// autoResult marks a parameter output backed by Argo's implicit stdout capture
// (referenced as {{...outputs.result}}, not outputs.parameters.<name>). Set by
// the backend on ports like http-request's/run-script's `result`; absent on
// ports derived from a template's explicitly declared outputs.
export type Port = { name: string; type: PortType; autoResult?: boolean };

export type Ports = {
  inputs: Port[];
  outputs: Port[];
};

export type NodeType = {
  typeId: string;
  label: string;
  core?: boolean;
  ports: Ports;
  configSchema: Record<string, unknown>;
  // version/versions are the node type's own, the namespace a node's nodeVersion
  // pins and the only one the compiler resolves.
  version?: string;
  versions?: string[];
  // templateVersions are the vN this caller's registry exports have minted under
  // the typeId. They number WorkflowTemplates and not node types, so nothing pins to
  // one.
  templateVersions?: number[];
  description?: string;
  changelog?: string;
  verified?: boolean;
  // paletteHidden marks an import-only node type (foreign Argo resource:/http:
  // leaves): still resolved by the Inspector to render an imported node's editable
  // form, but filtered out of the builder's add-node palette.
  paletteHidden?: boolean;
  // podBased marks a node type whose template runs in a pod, so the Inspector
  // offers the pod-level Advanced form. The backend reads it off the blueprint's
  // own template, so imported types classify like the palette ones they mirror.
  podBased?: boolean;
  // catalog marks a vendored dagweave-catalog item (served by GET /api/catalog).
  // Picking one drops a catalog-ref node whose config carries this item's id +
  // version; the item's configSchema renders the node's params form. Never set on
  // a registry node type.
  catalog?: boolean;
  // wft is the authored WorkflowTemplate manifest (YAML) backing a catalog item.
  // Set only on /api/catalog items; the node's YAML tab shows this verbatim so a
  // catalog (wft) node reveals its real contents and not a bare templateRef.
  wft?: string;
};

export type EdgeKind = "data" | "control";

// One upstream step output an author can reference from a text field (the
// "use the output of step X" picker). token is the exact Argo interpolation the
// compiler would emit for a data edge to this port, so inserting it by hand
// matches wiring it visually. fieldLabel is the friendly "<step> -> <field>"
// shown in the picker.
export type AvailableOutput = {
  nodeId: string;
  stepName: string;
  port: string;
  portType: PortType;
  token: string;
  fieldLabel: string;
};

// The field an expression sits in, which decides how Argo reads it.
export type ExpressionKind = "when" | "withParam" | "depends" | "value";

// What an expression on one step may refer to; mirrors expression.Scope in Go.
export type ExpressionScope = {
  params: string[];
  // Steps that finish before this one, so their outputs are ready.
  steps: { name: string; parameters: string[]; artifacts: string[] }[];
  // The other steps on the canvas, which are not ready yet.
  later: string[];
  // Steps drawn straight into this one.
  wired: string[];
  loop: boolean;
  // The fields every loop item has; absent when the shape is unknown.
  itemKeys?: string[];
  // The parameters of the subflow the step sits in; absent at the top level.
  inputs?: string[];
  // Each input port a wire feeds, and the value on it, like tasks.fetch.outputs.result.
  ports?: Record<string, string>;
};

export type ExpressionRequest = { kind: ExpressionKind; text: string; scope: ExpressionScope };

// from and to are UTF-16 offsets into the text, ready to underline.
// after names a step on the canvas that would fix it by running first.
export type ExpressionProblem = { message: string; from: number; to: number; after?: string };

export type ExpressionAnswer = {
  ok: boolean;
  problem?: ExpressionProblem;
  result?: { value: string; type: string; resolved?: string };
};

export type ExpressionWord = { name: string; detail: string; signature?: string; example?: string; where?: string };
export type ExpressionVocabulary = { globals: ExpressionWord[]; functions: ExpressionWord[] };

// A workflow-level input parameter, referenced as {{workflow.parameters.<name>}}.
export type WorkflowParam = {
  name: string;
  // Absent means required at submit; only the Inspector's Required toggle removes it, never an empty box.
  value?: string;
  description?: string;
  // Read from a ConfigMap at submit time instead of value. Imported, not editable here.
  valueFrom?: { configMap?: string; key?: string };
  // The values the launch form offers. Several, when the default is a JSON array.
  enum?: string[];
};

// A workflow-level artifact argument. Imported and carried; no editor touches it.
export type WorkflowArtifact = { name: string; source?: Record<string, unknown> };

// A node's loop control: fan out over the items expression (Argo withParam).
export type ForEach = { items: string };

// A node's numeric-range loop (Argo withSequence). Count sizes the range;
// alternatively Start/End bound it. Format is an optional printf format applied
// to each value. All fields are optional strings: a plain integer or a token.
export type Sequence = {
  count?: string;
  start?: string;
  end?: string;
  format?: string;
};

// A CPU/memory budget for a pod as a whole rather than one of its containers
// (Argo 4.1 podResources). Kubernetes needs the PodLevelResources feature gate,
// beta from 1.34, or the API server drops it and Argo warns
// PodLevelResourcesDropped.
export type PodResources = {
  cpuRequest?: string;
  cpuLimit?: string;
  memoryRequest?: string;
  memoryLimit?: string;
};

// One device a pod reserves through Kubernetes Dynamic Resource Allocation
// (Argo 4.1 resourceClaims[]). `name` is what a container asks for it by;
// exactly one of the two references is set: an existing claim to share, or a
// template Kubernetes mints a per-pod claim from.
export type ResourceClaim = {
  name: string;
  resourceClaimName?: string;
  resourceClaimTemplateName?: string;
};

// Workflow-level settings that live outside the DAG (spec/metadata knobs). Every
// field is optional; empties are stripped before the IR is sent to the compiler.
export type WorkflowSettings = {
  namespace?: string;
  serviceAccountName?: string;
  parallelism?: number;
  dagParallelism?: number;
  dagFailFast?: boolean;
  dagSchedulingFailFast?: boolean;
  dagTarget?: string;
  priority?: number;
  metrics?: string;
  dagMetrics?: string;
  semaphore?: { configMap: string; key: string };
  mutex?: { name: string };
  synchronization?: string;
  workflowTemplateRef?: { name?: string; clusterScope?: boolean };
  ttlSecondsAfterCompletion?: number;
  ttlSecondsAfterSuccess?: number;
  ttlSecondsAfterFailure?: number;
  activeDeadlineSeconds?: number;
  podGC?: {
    strategy?: string;
    labelSelector?: Record<string, string>;
    deleteDelay?: string;
  };
  onExit?: string;
  hooks?: { event: string; template?: string; expression?: string }[];
  templateDefaults?: string;
  podSpecPatch?: string;
  // Argo 4.1 spec.podResources: the default whole-pod budget, which a node can override.
  podResources?: PodResources;
  // Argo 4.1 spec.resourceClaims: devices every pod reserves, which a node's own list replaces outright.
  resourceClaims?: ResourceClaim[];
  imagePullSecrets?: string[];
  artifactRepositoryRef?: { configMap?: string; key?: string };
  artifactGCStrategy?: string;
  archiveLogs?: boolean;
  dnsConfig?: {
    nameservers?: string[];
    searches?: string[];
    options?: Record<string, string>;
  };
  podDisruptionBudget?: { minAvailable?: string; maxUnavailable?: string };
  // The manifest object's own metadata, where Argo's UI reads title and description from.
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
  podMetadata?: {
    labels?: Record<string, string>;
    annotations?: Record<string, string>;
  };
  workflowMetadata?: {
    labels?: Record<string, string>;
    annotations?: Record<string, string>;
    labelsFrom?: Record<string, string>;
  };
  volumes?: Volume[];
  volumeClaimTemplates?: VolumeClaimTemplate[];
};

// A workflow-level PVC template (Argo spec.volumeClaimTemplates[]). `spec` is the
// verbatim PersistentVolumeClaim spec (accessModes, resources.requests.storage,
// storageClassName, ...); the editor builds it from friendly fields but preserves
// any imported spec it can't model. Mounted by name via NodeAdvanced.volumeMounts.
export type VolumeClaimTemplate = {
  name: string;
  spec?: Record<string, unknown>;
};

// A workflow-level volume definition (Argo spec.volumes[]). `source` is the
// verbatim Kubernetes volume source object (e.g. { emptyDir: {} } or
// { configMap: { name } }); the volume editor builds it from a friendly kind +
// reference but preserves any imported source it can't model. A node mounts it by
// name via NodeAdvanced.volumeMounts.
export type Volume = {
  name: string;
  source?: Record<string, unknown>;
};

// The Argo manifest kind the workflow compiles to. Empty/absent is treated as
// WorkflowTemplate by the backend; the UI defaults new workflows to it.
export type WorkflowKind =
  | "Workflow"
  | "WorkflowTemplate"
  | "ClusterWorkflowTemplate"
  | "CronWorkflow";

// CronWorkflow wrapper fields (everything outside the embedded workflow spec).
// Only meaningful when kind is "CronWorkflow". Mirrors the backend ir.CronConfig;
// the UI sets `schedule`, while `schedules` preserves an imported v3.6+ list.
export type CronConfig = {
  schedule?: string;
  schedules?: string[];
  timezone?: string;
  concurrencyPolicy?: string;
  startingDeadlineSeconds?: number;
  suspend?: boolean;
  successfulJobsHistoryLimit?: number;
  failedJobsHistoryLimit?: number;
  // An expression a due run must satisfy before it is actually scheduled.
  when?: string;
};

// The lock a step takes while it runs. Same two controls WorkflowSettings has for
// the whole run, and a name is only worth anything when another step takes it too.
export type Synchronization = {
  semaphore?: { configMap: string; key: string };
  mutex?: { name: string };
};

// Per-node pod/template-level knobs layered onto a pod-based node's Argo
// template. Mirrors WorkflowSettings one level down; every field is optional and
// empties are stripped before the IR is sent to the compiler. Only meaningful
// for pod-based nodes (those with a container or script).
export type NodeAdvanced = {
  resources?: {
    cpuRequest?: string;
    cpuLimit?: string;
    memoryRequest?: string;
    memoryLimit?: string;
  };
  // Argo 4.1 template.podResources: one budget for this whole pod, containers and all.
  podResources?: PodResources;
  // Argo 4.1 template.resourceClaims: this step's own devices, replacing the workflow-level list rather than adding to it.
  resourceClaims?: ResourceClaim[];
  // container.resources.claims[]: which of those devices the container asks for. A pod claim nothing names is reserved and unused.
  containerClaims?: string[];
  nodeSelector?: Record<string, string>;
  env?: { name: string; value: string }[];
  envFrom?: { configMap?: string; secret?: string; prefix?: string }[];
  retryLimit?: number;
  retryPolicy?: string;
  retryBackoffDuration?: string;
  retryBackoffFactor?: number;
  retryBackoffMaxDuration?: string;
  memoizeKey?: string;
  memoizeMaxAge?: string;
  memoizeCacheConfigMap?: string;
  // template.synchronization: a lock held for this step only, not for the run.
  synchronization?: Synchronization;
  activeDeadlineSeconds?: number;
  timeout?: string;
  // Argo 4.1 template.pendingTimeout: how long this pod may stay Pending before Argo gives up on it.
  pendingTimeout?: string;
  imagePullPolicy?: "Always" | "IfNotPresent" | "Never";
  podSpecPatch?: string;
  volumeMounts?: {
    name: string;
    mountPath: string;
    subPath?: string;
    readOnly?: boolean;
  }[];
  daemon?: boolean;
  sidecars?: string;
  initContainers?: string;
  priorityClassName?: string;
  schedulerName?: string;
  tolerations?: string;
  affinity?: string;
  serviceAccountName?: string;
  securityContext?: string;
  metrics?: string;
  // This one template's own metadata, which Argo puts on the pods it runs; WorkflowSettings.podMetadata is the workflow-wide version.
  podMetadata?: {
    labels?: Record<string, string>;
    annotations?: Record<string, string>;
  };
};

export type IR = {
  workflowId: string;
  name: string;
  // Argo's metadata.generateName, preserved verbatim (trailing dash and all) for
  // an imported Workflow that used it, so the round-trip emits generateName rather
  // than a fixed name. Carried through untouched; no UI edits it. A new/blank
  // dagweave workflow leaves it absent and uses name.
  generateName?: string;
  // Optional single-level folder for organizing saved workflows in the browser.
  folder?: string;
  // The Argo manifest kind to compile to (preserved across a round-trip). Absent
  // means WorkflowTemplate.
  kind?: WorkflowKind;
  // CronWorkflow wrapper fields; only meaningful when kind is "CronWorkflow".
  cron?: CronConfig;
  // UI-only entry-trigger hint: persists the flow's entry trigger node (subtype
  // and canvas position) so a saved-workflow load or page refresh restores it.
  // toIR writes it; fromIR restores it. The compiler and decompiler ignore it
  // (like node positions), so it never affects the compiled manifest or the import
  // round-trip. Absent means no entry trigger.
  trigger?: { kind: TriggerKind; position: { x: number; y: number } };
  params?: WorkflowParam[];
  // Workflow-level artifact arguments; carried verbatim, no editor touches them.
  artifacts?: WorkflowArtifact[];
  settings?: WorkflowSettings;
  // Where the compiled workflow starts; absent means the compiler's "main".
  entrypoint?: string;
  // Which shape the source entrypoint was written in. Absent means dag.
  entrypointShape?: "dag" | "steps";
  // The entrypoint template's own declared I/O, verbatim: the contract its callers bind against.
  entrypointInputs?: Record<string, unknown>;
  entrypointOutputs?: Record<string, unknown>;
  // Verbatim Argo templates that are not nodes: onExit, hooks, raw-node callees.
  rawTemplates?: unknown[];
  // Spec keys the IR has no field of its own for (rescued verbatim at import).
  specExtras?: Record<string, unknown>;
  // The same rescue for a CronWorkflow's own spec keys, which sit outside the workflow spec.
  cronExtras?: Record<string, unknown>;
  // The same rescue per template, keyed by its name in the SOURCE manifest.
  templateExtras?: Record<string, unknown>;
  nodes: {
    id: string;
    typeId: string;
    // A typed node carries config; a raw-template passthrough node carries raw
    // instead (exactly one, per the IR schema's oneOf).
    config?: Record<string, unknown>;
    position: { x: number; y: number };
    name?: string;
    forEach?: ForEach;
    when?: string;
    depends?: string;
    withItems?: unknown[];
    withSequence?: Sequence;
    advanced?: NodeAdvanced;
    // A raw-template passthrough node carries its verbatim Argo template here
    // (the importer emits it for templates it cannot map to a typed node). It
    // must survive the canvas round-trip untouched or the workflow fails to
    // recompile.
    raw?: unknown;
    // A raw-template passthrough node's verbatim per-task Argo arguments. The raw
    // template body is shared across tasks referencing it, so per-task arguments
    // ride on the node. Carried through untouched (raw nodes only) so a load->save
    // round-trip doesn't lose them.
    arguments?: unknown;
    // The Argo template this node was decompiled from, under its SOURCE name.
    sourceTemplate?: string;
    label?: string;
    nodeVersion?: string;
  }[];
  edges: {
    id: string;
    kind: EdgeKind;
    from: { nodeId: string; port: string };
    to: { nodeId: string; port: string };
  }[];
};

// One node of the IR, named so the canvas can subtract from it below.
export type IRNode = IR["nodes"][number];

// The only node keys toIR rebuilds from canvas state; extend it when the canvas gains an editor for a node field, or that editor loses to the imported value.
export const NODE_CANVAS_OWNED_KEYS = [
  "id",
  "typeId",
  "config",
  "raw",
  "arguments",
  "position",
  "name",
  "forEach",
  "when",
  "depends",
  "withItems",
  "withSequence",
  "advanced",
  "sourceTemplate",
  "nodeVersion",
] as const;

// Everything else on an imported node, verbatim: the same inversion CarriedIR makes one level up, so a key nobody has heard of survives a save.
export type CarriedNode = Omit<IRNode, (typeof NODE_CANVAS_OWNED_KEYS)[number]>;

export type WorkflowSummary = {
  id: string;
  name: string;
  folder?: string;
  // The workflow's target Kubernetes namespace (derived from settings.namespace)
  // and its free-form workspace labels, the workspace filter facets.
  namespace?: string;
  labels?: string[];
  // A seeded global: readable, but the owner-scoped update rejects it.
  readOnly?: boolean;
  // Where a workflow linked to Git keeps its file.
  git?: { repo: string; path: string; ref: string };
  // When it was last written, how many steps it has and what Argo kind it is. A workflow
  // saved before the server tracked them has no updatedAt.
  updatedAt?: string;
  nodeCount?: number;
  kind?: string;
  // What the caller may do to this one workflow, from the server (their role plus any grant on it).
  can?: { write: boolean; run: boolean; delete: boolean };
};

// A curated blueprint workflow: native IR (loaded onto the canvas directly,
// no decompile) plus its curated title/description/category. Served by
// GET /api/blueprints from the embedded marketplace catalog.
export type BlueprintEntry = {
  id: string;
  title: string;
  description?: string;
  category?: string;
  featured?: boolean;
  ir: IR;
};

// A WorkflowTemplate in the workspace view: a base name, its versions, and the
// ids of workflows that use any of them.
export type TemplateVersion = {
  name: string;
  base: string;
  version: number;
  vetted?: boolean;
  published?: boolean;
};
export type TemplateEntry = {
  base: string;
  versions: TemplateVersion[];
  usedBy: string[];
  // The users not yet on the newest published version, which Update moves.
  behind?: string[];
  // owner is the owning team id; shared is true for a team-visible template owned
  // by another team the caller belongs to. The picker files shared entries under
  // "Team Templates" and not "My Templates".
  owner?: string;
  shared?: boolean;
};

// GET /api/marketplace/listings: one instance-wide marketplace listing.
// owner is the publishing team id (gallery attribution), base is the
// family/title, name is the latest published version's minted name (the install
// target).
export type MarketplaceListing = {
  owner: string;
  // Absent when no name resolved; the gallery then shows no byline at all.
  ownerName?: string;
  base: string;
  name: string;
  version: number;
  // The caller's own team published it, so there is nothing to install.
  own?: boolean;
  // Listed to the whole organisation and not only the publishing team's members.
  organisation?: boolean;
};

// GET /api/templates/{name}: one WFT body plus the fields the reference-node UI
// derives from it. body is the verbatim YAML shown in the node's YAML tab;
// entrypoint is the templateRef target; parameters are the entrypoint template's
// declared inputs, rendered as the node's params form; kind is the manifest kind,
// which decides whether a reference to it is cluster-scoped.
export type TemplateParam = { name: string; default?: string };
export type TemplateBody = {
  name: string;
  kind: string;
  body: string;
  entrypoint: string;
  parameters: TemplateParam[];
};

export type PublishRequest = {
  repo: string;
  path: string;
  branch: string;
  mode: "pr" | "commit";
  // Optional: on the GitHub App path the server mints a short-lived installation
  // token, so no PAT is sent. Only the PAT-fallback form supplies it.
  token?: string;
  // When true, publish the decomposed bundle: the root workflow plus one file
  // per versioned WorkflowTemplate, in a single commit.
  decompose: boolean;
  // A linked workflow's edit, and the hash of the Git file it was made on.
  ir?: IR;
  contentHash?: string;
  // Open the pull request even though the file changed since the canvas opened it.
  overwrite?: boolean;
};

// GitRepo is one repository the dagweave GitHub App can publish to, as served by
// GET /api/git/repos. It populates the Publish repo dropdown.
export type GitRepo = {
  owner: string;
  name: string;
  fullName: string;
  defaultBranch?: string;
};

// UnreachableAccount is one connected GitHub account the repo fan-out could not
// read. "uninstalled" is GitHub saying the app is no longer on that account, fixed
// by reconnecting it; "refused" is a rate limit or a suspension, fixed by waiting;
// "timeout" is our own deadline arriving first, so GitHub was never asked about
// this one.
export type UnreachableAccount = {
  account: string;
  reason: "uninstalled" | "refused" | "timeout";
};

// GitRepoList is GET /api/git/repos: the repositories that answered, and the
// connected accounts that did not. It is an object and not a bare array so that a
// list one account short can say so.
export type GitRepoList = {
  repos: GitRepo[];
  unreachable: UnreachableAccount[];
};

// GitStatus is GET /api/git/status. configured is the server's GitHub App;
// accounts is the GitHub accounts this team has claimed an installation on, which
// separates "connected" from "an App is here but none of it is yours". claimable
// is false on a single-tenant server, where installations belong to nobody in
// particular. installUrl is where the connect journey starts, absent when GitHub
// would not say.
//
// canConnect is whether that journey can be finished here, a different question:
// a server can bind installations to teams and still lack the credentials the
// last step of the claim needs. False means the link is withheld, not that GitHub
// went quiet.
export type GitStatus = {
  configured: boolean;
  claimable?: boolean;
  canConnect?: boolean;
  accounts?: string[];
  installations?: { id: number; account: string }[];
  installUrl?: string;
};

// GitClaimResult is POST /api/git/installations/claim: the installation now bound
// to the caller's team, and the GitHub account it sits on.
export type GitClaimResult = { installationId: number; account: string };

// GitImportRequest is the body of POST /api/git/import: import every Argo
// manifest in a GitHub repo as workflows. branch and path are optional (empty
// branch imports from the default ref; empty path walks the whole repo).
export type GitImportRequest = {
  repo: string;
  branch?: string;
  path?: string;
};

// ImportFidelity is what one manifest costs to import: whether every key
// survived, which templates came in read-only, and whether a cluster would still
// take the result. grade is the headline and the rest is the evidence for it.
export type ImportFidelity = {
  grade: "full" | "read-only" | "refused" | "lossy" | "failed" | "unscored";
  lostPaths?: string[];
  readOnlyTemplates?: string[];
  templates: number;
  refusal?: string;
  sourceRefusal?: string;
  error?: string;
};

// ClusterResource is one importable Argo definition (a WorkflowTemplate or
// CronWorkflow) discovered in a served namespace via POST /api/cluster/list.
export type ClusterResource = {
  kind: string;
  name: string;
  namespace: string;
  fidelity: ImportFidelity;
};

// ClusterListResponse is what POST /api/cluster/list answers with. truncated says
// dagweave stopped short, so the picker must not show what it has as the whole
// namespace.
export type ClusterListResponse = {
  items: ClusterResource[];
  truncated: boolean;
};

// ClusterListRequest is the body of POST /api/cluster/list: enumerate the
// importable Argo definitions in one namespace a connector serves.
export type ClusterListRequest = {
  connectorId: string;
  argoInstanceId: string;
  namespace: string;
};

// One live Argo object on a served target, as the Resources page lists it.
export type LiveResourceKind = "WorkflowTemplate" | "ClusterWorkflowTemplate" | "CronWorkflow";

export type ClusterResourceRef = ClusterListRequest & {
  kind: LiveResourceKind;
  name: string;
};

export type LiveResource = {
  kind: LiveResourceKind;
  name: string;
  namespace?: string;
  schedule?: string;
  suspended?: boolean;
};

export type ClusterResourcesResponse = {
  items: LiveResource[];
  truncated: boolean;
  // False when the connector returned no ClusterWorkflowTemplate at all, which an older one never does.
  clusterTemplatesListed: boolean;
  // Whether the caller may delete on this cluster.
  canDelete?: boolean;
};

// ClusterImportRequest is the body of POST /api/cluster/import: import the named
// definitions from a served namespace, each as its own saved workflow.
export type ClusterImportRequest = ClusterListRequest & {
  names: string[];
};

// --- Data sources (the test-run source picker) -------------------------

// Source is a registered readable data source (GET /api/sources). It names no
// Secret: the connector finds one by a label the operator puts on it carrying this
// id, and the host, table and bucket live in that Secret, in their cluster.
export type Source = {
  id: string;
  connectorId: string;
  name: string;
  type: "postgres" | "s3";
  createdAt?: string;
  // The whole label the source's Secret carries, id included.
  secretLabel?: string;
};

// SourceItem is one thin preview in the picker's paged list: an opaque id (echoed
// back to fetch the full item) plus a few display columns.
export type SourceItem = {
  id: string;
  preview: Record<string, string>;
};

// SourceItemsResponse is GET /api/sources/{id}/items: a page of previews plus an
// opaque cursor for "Load more" ("" when exhausted).
export type SourceItemsResponse = {
  items: SourceItem[];
  nextCursor: string;
};

// SourceItemResponse is GET /api/sources/{id}/items/{itemId}: one selected item's
// fields, handled downstream exactly like a pasted sample record.
export type SourceItemResponse = {
  item: Record<string, unknown>;
};

// --- Connectors & runs -------------------------------------------------
// A connector is a remote agent enrolled against a cluster that runs workflows.
// status: "pending" (enrolled, not yet phoned home) | "online" | "offline".
export type ConnectorStatus = "pending" | "online" | "offline";

// One Argo instance a connector serves, with its namespace + health.
export type ServedInstance = {
  argoInstanceId: string;
  namespace: string;
  healthy: boolean;
  // What the connector found on the cluster. Absent means it could not tell,
  // which is not the same as an old cluster and must never be shown as one.
  argoVersion?: string;
  kubernetesVersion?: string;
  // How argoVersion was established: "controller-metric", "image-tag",
  // "pre-metric" (older than v3.6.0, no number), or absent for nothing read.
  argoVersionSource?: string;
  // What the operator declared on the ArgoConnection. Absent means nobody has
  // said, and a namespace per run is refused on that exactly as on "namespaced".
  argoInstallScope?: "cluster" | "namespaced";
  // The connector's feature toggles for this instance, one entry per feature it
  // knows. Absent is what an older connector reports, and it means nothing was
  // said, not that the features are off.
  features?: FeatureState[];
  // Whether the API server serves resource.k8s.io, and which version if it does
  // ("v1" from 1.34, "v1beta1" or "v1beta2" where the beta API was turned on).
  // An absent state is nobody looked, which is not the same as the group being off.
  draApiState?: "served" | "absent";
  draApiVersion?: string;
};

// One feature toggle, named as the chart's values.yaml spells it ("logs").
export type FeatureState = { name: string; enabled: boolean };

export type Connector = {
  id: string;
  name: string;
  status: ConnectorStatus;
  // Set when the connector said it was stopping, which Dagweave Local does after every run. status still reads "offline".
  disconnected?: boolean;
  // Still counted as online, but silent for three heartbeats.
  unresponsive?: boolean;
  connectorVersion?: string;
  clusterId?: string;
  // A short digest of the connector's public key, so two clusters can be seen to
  // hold different keys. Empty until it enrolls and has a key at all.
  keyFingerprint?: string;
  servedInstances?: ServedInstance[];
  lastSeenAt?: string;
  createdAt?: string;
  // The server chart's own connector, whose key the server's release owns.
  bundled?: boolean;
  // Why an online cluster serves no Argo.
  unservedReason?: "old-chart" | "bundled" | "bundled-off" | "no-argo";
  // helm upgrade onto the current chart, which is how an old install gets its ArgoConnection.
  upgradeCommand?: string;
  // "local" is a machine running Dagweave Local, listed only to the person it belongs to.
  kind?: "cluster" | "local";
  ownerUserId?: string;
};

// One person's Dagweave Local, from GET /api/machines. Never carries the runs on it.
export type Machine = {
  id: string;
  name: string;
  status: ConnectorStatus;
  version: string;
  lastSeenAt: string | null;
  createdAt: string;
  ownerUserId: string;
  // Only in the everyone list.
  ownerEmail?: string;
};

// everyone is present only for a team owner or admin.
export type MachinesResponse = {
  mine: Machine[];
  everyone?: Machine[];
};

// GET /api/connectors/{id}/logs: the connector's own pod logs, not a run's step logs.
export type ConnectorLogs = {
  lines: string[];
  truncated: boolean;
  // Which replica answered; two run and only the one holding the channel dispatches.
  podName: string;
};

// POST /api/connectors reply: the enrollment token and helm command are shown
// once and never returned again.
export type CreateConnectorResult = {
  id: string;
  name: string;
  status: ConnectorStatus;
  enrollmentToken: string;
  helmCommand: string;
};

// A run phase. All but QUEUED come off Argo; QUEUED is dagweave holding the run
// before it is sent, so it has no workflow object, no nodes and no cluster.
export type RunPhase = "QUEUED" | "PENDING" | "RUNNING" | "SUCCEEDED" | "FAILED" | "ERROR" | "SUPERSEDED";

export type RunSummary = {
  id: string;
  // Whether the caller may run this run's workflow again, from the server. Absent on an old one.
  canRun?: boolean;
  workflowId: string;
  workflowName?: string;
  // The name a deleted workflow had. Only set when workflowName is not.
  deletedWorkflowName?: string;
  connectorId: string;
  // The trigger that fired this run, or empty for an ad-hoc run.
  triggerId?: string;
  // How the run was fired (manual/cron/webhook/api) and, for a manual run, the
  // user id that fired it. Empty on legacy runs recorded before provenance.
  source?: string;
  actorId?: string;
  actorEmail?: string;
  // The name of the API token the run was started with.
  actorToken?: string;
  phase: RunPhase;
  message?: string;
  // Denormalised failing node + its message, filled the first time a run lands
  // on FAILED/ERROR, so a failure renders in the history list with no drill-in.
  rootCauseNode?: string;
  rootCauseMessage?: string;
  // The Suspend step a RUNNING run waits at for an approval, empty when none does.
  awaitingStep?: string;
  // Set when the run ended because somebody rejected it.
  rejection?: RunDecision;
  // Suspended and not resumed since, and who stopped it when a stop is how it failed.
  suspended?: boolean;
  stopped?: { by: string };
  startedAt?: string;
  finishedAt?: string;
  createdAt?: string;
  // True for a run dagweave never started, found by the connector's cluster-wide
  // watch. source is empty beside it: what fired it is the cluster's business.
  adopted?: boolean;
  // What an adopted run is called, since it has no workflow to be named after.
  argoNamespace?: string;
  argoName?: string;
  // Read out of Argo's workflow archive: the cluster no longer holds it.
  archived?: boolean;
  // The run whose step started this one.
  parentRunId?: string;
  // Present on a run from somebody's own machine (Dagweave Local).
  local?: RunLocal;
};

// A run from a machine is its owner's alone until they share it with the team.
export type RunLocal = {
  // The machine's name, or empty once it has been removed.
  machine: string;
  // Whether the machine is yours, which is who may share or unshare the run.
  mine: boolean;
  sharedAt?: string;
};

// --- Runs metrics (GET /api/workflows/{id}/metrics) ---------------------
// One day's run count + failure count in the runs-over-time series.
export type RunDayBucket = {
  day: string;
  count: number;
  failures: number;
};

// One trigger-source's share of the runs in the window.
export type RunSourceCount = {
  source: string;
  count: number;
};

// Health/trend aggregates for one workflow over a window. successRate is a
// 0..1 fraction; runtimes are seconds over terminal SUCCEEDED runs.
export type RunMetrics = {
  // The window's lower bound the server counted from, so a caller listing the
  // same runs cuts its list where these numbers were cut.
  since: string;
  total: number;
  succeeded: number;
  failed: number;
  errored: number;
  running: number;
  // Paused until someone approves them, and not counted in running.
  needsApproval: number;
  // Runs still waiting at dagweave, held out of total and out of every figure
  // below it. See WorkflowHealth.queued.
  queued: number;
  successRate: number;
  runtimeAvgSec: number;
  runtimeP50Sec: number;
  runtimeP95Sec: number;
  runtimeSamples: number;
  // How long the failed runs ran before failing, so the three figures above can
  // say what they left out instead of leaving it to be guessed.
  failedRuntimeP50Sec: number;
  failedRuntimeSamples: number;
  daily: RunDayBucket[];
  sources: RunSourceCount[];
};

// One workflow's own health over a window (GET /api/metrics/workflows). Every
// number is over that workflow's runs alone. runtimeSamples is how many runs the
// percentiles were taken over and gates whether p95 may be shown at all.
export type WorkflowHealth = {
  workflowId: string;
  workflowName?: string;
  // The name a deleted workflow had. Only set when workflowName is not.
  deletedWorkflowName?: string;
  total: number;
  succeeded: number;
  failed: number;
  errored: number;
  running: number;
  // Runs paused at a Suspend step until someone approves them. Not counted in running.
  needsApproval?: number;
  // Runs waiting at dagweave for a free slot, and not part of total. The list
  // under the row shows them because they exist; the numbers cannot count them
  // because nothing has been sent to a cluster, so there is no outcome and no
  // duration. The row carries both so opening it cannot produce a longer list
  // than the total beside it with nothing on screen to say why.
  queued: number;
  successRate: number;
  runtimeP50Sec: number;
  runtimeP95Sec: number;
  runtimeSamples: number;
  // The failures' own median, kept apart from the percentiles above: a workflow
  // whose failures die in 8s and one whose failures time out at 40m read alike
  // without it, and the second is a timing regression the percentile cannot show.
  failedRuntimeP50Sec: number;
  failedRuntimeSamples: number;
  // The window cut in half, terminal runs only, for "is it getting worse".
  recentTerminal: number;
  recentFailed: number;
  priorTerminal: number;
  priorFailed: number;
  lastRunAt?: string;
  // When this workflow's runs happened, over the same window and the same runs the
  // counts above were taken over. Absent only from a stub or an older server.
  buckets?: RunBucket[];
};

// One slice of the window in a workflow's runs strip: how many runs were created
// in it and how they ended.
export type RunBucket = {
  total: number;
  failed: number;
  running: number;
};

// GET /api/metrics/workflows. since is the window's lower bound the server
// counted from, so a drill-down list can cut at the same instant these rows did.
export type WorkflowsHealth = {
  since: string;
  days: number;
  // How much time one entry of a row's buckets covers. The buckets tile the
  // window with no remainder.
  bucketSeconds?: number;
  workflows: WorkflowHealth[];
};

// One difference between a run and the one before it (GET /api/runs/{id}/diff).
export type RunDiffChange = {
  kind: "param" | "image" | "requests" | "limits" | "podspec" | "target" | "definition";
  name: string;
  from: string;
  to: string;
  // The two YAML definitions of a "definition" change, absent when either run kept none.
  before?: string;
  after?: string;
  // The steps a "definition" change touched, absent when none can be named.
  steps?: { name: string; change: "added" | "removed" | "changed" }[];
};

// What changed since the last successful run of the same workflow. Three answers, kept
// apart: changes lists what moved; an empty changes with a non-empty compared
// means nothing moved in what we can see; unknown says what we could not look
// at, and is empty whenever both runs kept their manifest and their IR hash.
export type RunDiff = {
  previousRunId?: string;
  previousAt?: string;
  compared: string[];
  changes: RunDiffChange[];
  unknown: string[];
};

// One frame from the list-level SSE stream (GET /api/workflows/{id}/runs/events):
// a run started or changed phase. Enough to merge into the history list live.
export type RunEvent = {
  id: string;
  workflowId: string;
  phase: RunPhase;
  progress?: string;
  // Only the run-level stream sends these.
  nodes?: RunNode[];
  startedAt?: string;
  finishedAt?: string;
  rootCauseNode?: string;
  rootCauseMessage?: string;
  // Sent on every frame, empty once nothing waits, so it clears.
  awaitingStep?: string;
  // Set when the run ended because somebody rejected it.
  rejection?: RunDecision;
  // Suspended and not resumed since, and who stopped it when a stop is how it failed.
  suspended?: boolean;
  stopped?: { by: string };
  etaSeconds?: number;
  // Carries the end of a queue wait: the frame that releases a run is the only
  // thing that tells a watching browser the wait is over.
  queueWait?: RunQueueWait;
};

export type ResourceQty = {
  cpu?: string;
  memory?: string;
};

export type RunNode = {
  id: string;
  name: string;
  phase: RunPhase;
  message?: string;
  resources?: {
    requests?: ResourceQty;
    limits?: ResourceQty;
    usage?: ResourceQty;
    usageObservedAt?: string;
    // The largest of each resource over every sample, where usage is only the
    // last. Absent from a connector older than the field.
    peak?: ResourceQty;
  };
  // Per-node run timeline. Set by a connector that reports Argo's
  // node.startedAt/finishedAt; absent on older connectors. finishedAt is unset
  // while the node is still running.
  startedAt?: string;
  finishedAt?: string;
  // Why a PENDING node has not started. Absent on older connectors, and absent
  // whenever Argo gives no reason, so a missing wait means "not known".
  wait?: RunNodeWait;
  // When the container itself started, which startedAt is not: Argo starts the
  // node's clock at node creation, so the gap between the two is queue time.
  // Absent whenever the connector could not read it off the pod.
  containerStartedAt?: string;
  // When the step's pod was created and placed on a node, which split the wait above.
  podCreatedAt?: string;
  podScheduledAt?: string;
  // False for a node that ran no pod: a group, a retry parent, a suspend or a cached result.
  hasPod?: boolean;
  // Set on a Suspend step that resumes by itself after this long. Absent on older connectors.
  suspendDuration?: string;
  // Where the step's time went, from Argo's own spans. Absent unless the cluster
  // is exporting them to the connector's OTLP receiver, which is off by default.
  segments?: RunNodeSegments;
  // The exit code Argo recorded for the step's container. Absent means nobody
  // reported one, which covers every DAG and steps group and every connector
  // older than the field. 0 is a code and is not the same as absent.
  exitCode?: number;
  // The run's shape. Absent from a connector too old to send it, and then the
  // run is shown as a list and matched to steps by name only.
  children?: string[];
  parentId?: string;
  type?: string;
  templateName?: string;
  templateRef?: { name: string; template: string; clusterScope?: boolean };
  // What this step's template should ask for, from the peaks of recent runs.
  // Only on a finished run's detail.
  recommendation?: RunRecommendation;
};

// RunRecommendation is one template's new requests or limits and the runs
// behind them. With no target, Dagweave holds no copy of the template it can
// edit, and the view offers YAML to paste instead of a button.
export type RunRecommendation = {
  template: string;
  templateRef?: { name: string; template: string; clusterScope?: boolean };
  requests?: ResourceQty;
  limits?: ResourceQty;
  basis: {
    peak: ResourceQty;
    runs: number;
    headroomPct: { cpu?: number; memory?: number };
  };
  target?: RightsizeTarget;
};

export type RightsizeTarget = {
  workflowId: string;
  name: string;
  kind?: string;
  template: string;
  // The version the change has to quote, so it never lands on an edit it did not see.
  version: string;
  git?: { repo: string; path: string; ref: string };
  canApply: boolean;
  reason?: string;
};

export type RightsizeResult = {
  outcome: "saved" | "pull-request" | "unchanged";
  version?: string;
  url?: string;
};

// RunNodeSegments is the named parts of a step's time, in milliseconds. Every
// field is optional and absent means nobody measured it, so a view draws only
// the parts it has and leaves the rest of the bar unexplained. Zero differs
// from absent: it means measured and under a millisecond. The parts need not add
// up to the step's wall clock and can overlap it.
export type RunNodeSegments = {
  podCreationMs?: number;
  artifactLoadMs?: number;
  artifactSaveMs?: number;
  logSaveMs?: number;
};

// RunNodeWait names the lock a step is queued behind and who holds it, or says
// the scheduler will not place the pod. Argo publishes no queue ordering, so
// nothing here says how many runs are ahead.
export type RunNodeWait = {
  kind: "mutex" | "semaphore" | "unschedulable";
  lock?: string;
  holder?: string;
};

// RunQueueWait is a wait in dagweave's own queue, separate from RunNodeWait
// above and never merged with it. It belongs to the whole run and not to a step,
// it names no lock and no holder because there are none, and it does carry a
// position: a queue we run is a queue we can count, and Argo's is not.
export type RunQueueWait = {
  // 1 means this run goes out next, counting only the team's own waiting runs.
  position?: number;
  // "team-ceiling" (waiting for a slot) or "no-cluster" (waiting for one of the
  // clusters it was ranked against). Anything else is a reason this build cannot
  // describe, so the view says less and does not guess.
  reason?: string;
  // The team has no limit on runs at once. Only under "team-ceiling".
  unlimited?: boolean;
  // Under "no-cluster", the ranked clusters that cannot take it and why.
  clusters?: RunQueueWaitCluster[];
  queuedAt: string;
  // Set once the run left the queue; until then the wait is still running.
  releasedAt?: string;
};

// RunQueueWaitCluster is one ranked cluster the run did not go to, and why.
export type RunQueueWaitCluster = {
  name: string;
  namespace: string;
  reason: string;
  // What pods here were waiting for a node, and only a "busier" skip has one.
  // Every other reason names a state you can go and look at; this one is a
  // comparison against a number that is gone by the time you ask, so it comes
  // with the skip or the view has nothing checkable to say.
  podWaitSeconds?: number;
};

// RunPlacement is why a run is on the cluster it is on and not the one its
// submitter put first: which choice took it, and every higher one that did not.
export type RunPlacement = {
  // The 1-based rank that took the run. Always 2 or more: a run that got its
  // first choice needs no explaining and carries no placement.
  choice: number;
  name: string;
  namespace: string;
  // The taking cluster's own median pod wait, set only when that is why it took
  // the run. It is what a "busier" skip's number is measured against, and either
  // number on its own is half a comparison.
  podWaitSeconds?: number;
  skipped: RunQueueWaitCluster[];
};

// RunClusterTarget is one cluster a run can go to, and one entry in a ranking.
export type RunClusterTarget = {
  connectorId: string;
  argoInstanceId?: string;
  namespace: string;
};

// One place a CronWorkflow is deployed (GET /api/workflows/{id}/deploy-schedule).
// outcome is set only on a removal's answer.
export type ScheduleDeployment = {
  connectorId: string;
  connectorName?: string;
  argoInstanceId?: string;
  namespace: string;
  name: string;
  schedules: string[];
  runsPerMonth: number;
  // As deployed. An empty timezone is UTC; null is not known, from before these were recorded.
  timezone: string | null;
  suspended: boolean | null;
  installedAt: string;
  outcome?: "removed" | "queued" | "unreachable";
};

// RunClusterOption is a row of the run picker. Unavailable clusters are listed,
// with the reason, and not dropped: a missing row cannot be told apart from a
// cluster nobody ever connected. rank is the run's place in the ranking the
// picker opens on, 1 for the first choice and 0 for a cluster it does not name.
export type RunClusterOption = RunClusterTarget & {
  connectorName: string;
  available: boolean;
  reason?: string;
  rank?: number;
  // How many runs on this cluster are holding a pod the scheduler will not
  // place, anyone's runs and not just yours. It never makes a cluster unavailable;
  // it is there to be read and not obeyed.
  //
  // null means nobody could measure it, which is not the same as none. Both load
  // fields are nullable and not optional for that reason: an absent key reads as a
  // quiet cluster, and a quiet-looking cluster is where a ranker sends work.
  unschedulable: number | null;
  // Median seconds a pod waited for a node here lately, over podWaitSamples
  // measurements, and null when none were taken. This is the one that can rank
  // two clusters where nothing is wrong.
  podWaitSeconds: number | null;
  podWaitSamples: number;
};

export type RunArtifact = {
  name: string;
  bucket?: string;
  key?: string;
  url?: string;
  // The cluster's presigned link outlived its signature, so the server withheld
  // it and did not send the reader to an AccessDenied page. url is empty here.
  urlExpired?: boolean;
  // What the user's store said about the object. Absent means it said nothing,
  // which is what a connector older than these fields always sends: an absent size
  // is not a zero-byte file, and an absent type is not octet-stream. The type is
  // advisory; the served one comes from the bytes.
  sizeBytes?: number;
  contentType?: string;
};

export type RunLog = {
  nodeId: string;
  location: string;
};

// Result of GET /api/runs/{id}/nodes/{nodeId}/logs: the single, source-agnostic
// log-fetch shape. "pointer" carries a location to follow out-of-band (the
// artifact source today); "content" carries inline log text (Loki); "expired" and
// "none" carry an explanatory message; "collecting" means logs are expected but
// still ingesting (Vector -> Loki lag), so the UI shows a settling state and
// auto-retries. The UI never learns which backend served it.
// "offline" is a local run's step whose machine isn't listening; message names it.
export type NodeLogKind = "pointer" | "content" | "expired" | "none" | "collecting" | "offline";

export type NodeLogResult = {
  kind: NodeLogKind;
  nodeId: string;
  location?: string;
  content?: string;
  message?: string;
  // Set on an empty read when the team has never sent Dagweave a log line, because
  // the cluster keeps its logs elsewhere.
  notHosted?: boolean;
  // Why an empty read is empty, when the server can tell (LogEmptyReason in api/logsource.go).
  reason?: "printed-nothing" | "connector-upgrade";
  // Set when content is only the tail of a longer log: the cursor to pass as `before` for the page ahead of it.
  earlier?: string;
};

// GET .../log-range: the lines asked for, and what the server knows of the whole log.
export type NodeLogRange = NodeLogResult & {
  // Lines the server holds, and the 1-based number of the first one in content.
  total?: number;
  first?: number;
  // The log is longer than the server reads, so total is a floor.
  truncated?: boolean;
  // Line numbers matching the query, at most 5,000 of hitsTotal.
  hits?: number[];
  hitsTotal?: number;
  badQuery?: boolean;
  firstError?: { line: number; summary: string };
  // Only for a failed step: the last error line, where the failure is.
  lastError?: { line: number; summary: string };
  // Equal slices of the whole log, each 1 for an error and 2 for a warning (bit set), for the minimap.
  slices?: number[];
};

export type RunDetail = {
  id: string;
  // Whether the caller may run this run's workflow again, from the server. Absent on an old one.
  canRun?: boolean;
  workflowId: string;
  // Absent once the workflow has been deleted.
  workflowName?: string;
  // The name a deleted workflow had. Only set when workflowName is not.
  deletedWorkflowName?: string;
  connectorId: string;
  // The cluster or machine the run went to, as the team named it.
  connectorName?: string;
  // The trigger that fired this run, or empty for an ad-hoc run.
  triggerId?: string;
  // That trigger, while it exists and the reader may see triggers.
  trigger?: Trigger;
  triggerDeleted?: boolean;
  // How the run was fired (manual/cron/webhook/api/test). The viewer badges a
  // "test" run so it is never mistaken for a real production run.
  source?: string;
  actorEmail?: string;
  phase: RunPhase;
  message?: string;
  progress?: string;
  // The Suspend step this run waits at for an approval, empty when none does.
  awaitingStep?: string;
  afterApproval?: string[];
  // The same steps with image and first command line, left out for a caller who may not read the workflow.
  afterApprovalSteps?: { name: string; image?: string; command?: string }[];
  // The entrypoint's steps, sent while the run is not finished. stepsOpen: the total is not known.
  plannedSteps?: { name: string; pause?: boolean }[];
  stepsOpen?: boolean;
  // The workflow's own description, sent while the run waits to a caller who may read the workflow.
  workflowDescription?: string;
  // Set when the run ended because somebody rejected it.
  rejection?: RunDecision;
  // Suspended and not resumed since, and who stopped it when a stop is how it failed.
  suspended?: boolean;
  stopped?: { by: string };
  // Who approved which step, oldest first.
  approvals?: RunDecision[];
  nodes?: RunNode[];
  artifacts?: RunArtifact[];
  logs?: RunLog[];
  // The only clock a run that has not started yet has, which is what lets the
  // viewer put a number on a wait instead of showing an empty panel.
  createdAt?: string;
  startedAt?: string;
  finishedAt?: string;
  // Deep-link to the operator's own OTel backend, one {nodeId} short of a URL.
  // Absent unless the ArgoConnection serving this run names a trace backend.
  nodeTraceUrlTemplate?: string;
  // The whole run's span, already a URL: the workflow span carries no node id.
  runTraceUrl?: string;
  // Whether Argo is emitting spans for this run's cluster, as the connector last
  // saw it. Absent means no verdict, which is not the same as "disabled".
  tracingState?: "enabled" | "disabled";
  // Whether the cluster serving this run signs artifact links, as the connector
  // last reported features.artifacts. Absent means no verdict, which is not the
  // same as "disabled": a connector older than the field reports nothing here.
  artifactsState?: "enabled" | "disabled";
  archived?: boolean;
  parentRunId?: string;
  // The connector reads pod events and the run is still on its cluster.
  podEvents?: boolean;
  // Set when the run asked for a device and its cluster could not honour the
  // claim, so the pods ran without one. Absent means nothing is known to be wrong.
  deviceNote?: string;
  // Whether this dagweave can mint an artifact capability and serve the bytes it
  // names, and whether you are allowed one. False or absent means no artifact
  // origin is configured or run:artifacts is not yours, so a renderable artifact
  // has nowhere to be framed and the download link is all there is.
  artifactViewer?: boolean;
  // True for a run dagweave never started, found by the connector's cluster-wide watch.
  adopted?: boolean;
  // Why Retry and Resume are off for this run: its connector is too old to do either. Absent when they are on.
  controlsUnavailable?: string;
  argoNamespace?: string;
  argoName?: string;
  local?: RunLocal;
  // The run's time in dagweave's queue, live while it waits and a plain span once
  // it is out. Absent for a run that never queued. It sits beside the per-step
  // lock waits, never inside one.
  queueWait?: RunQueueWait;
  // Why the run is on this cluster and not on the one it was ranked to first.
  // Absent on a run that got its first choice and on one that ranked nothing.
  placement?: RunPlacement;
  // Who or what started the run, as the run stamp names it.
  triggeredBy?: RunPrincipal;
  // Every annotation dagweave put on the Workflow, the caller's and the stamp.
  annotations?: Record<string, string>;
  // Output parameters; absent from a connector too old to report them.
  outputs?: RunOutputs;
  // The parameters the run started with, less anything that looks like a secret.
  params?: Record<string, string>;
  // The Git file and commit the workflow was linked to when the run went out.
  git?: RunGitSource;
};

export type RunGitSource = { repo: string; ref: string; path: string; sha: string };

// GitLink is a workflow's link to one file in Git. While it exists the
// workflow is read-only here and edits go out through Push to Git.
export type GitLink = {
  workflowId: string;
  repo: string;
  ref: string;
  path: string;
  sha: string;
  contentHash: string;
  name: string;
  kind: string;
  state: "ok" | "missing" | "unreadable";
  error?: string;
  syncedAt: string;
  // The last pull request a push opened, and the file version it was opened against.
  pullRequest?: string;
  pullRequestHash?: string;
};

export type GitFile = {
  repo: string;
  ref: string;
  path: string;
  sha: string;
  content: string;
};

export type RunPrincipal = {
  kind: string;
  id?: string;
  name?: string;
  email?: string;
  impersonatedBy?: string;
};

export type RunOutputParam = {
  name: string;
  value: string;
  truncated?: boolean;
  redacted?: boolean;
};

export type RunOutputs = {
  parameters?: RunOutputParam[];
  nodes?: { nodeId: string; nodeName?: string; parameters: RunOutputParam[] }[];
};

// One attached file: base64 of its bytes, and the name the browser had for it.
// The filename is the only human-readable segment of the key an upload lands
// under in the user's store. It is left off when the browser had no name to give,
// and the object is then named after the artifact argument it feeds. The server
// refuses a name it would have to rewrite (a separator, a path, a control byte).
export type RunInputArtifact = {
  filename?: string;
  content: string;
};

// What POST /api/workflows/{id}/inputs answers with: a signature over where the
// connector put one file, which the run request carries instead of the bytes.
// The filename is the server's, because the server named the object.
export type RunInputUpload = {
  handle: string;
  filename: string;
  expiresAt: string;
};

export type RunWorkflowRequest = {
  connectorId: string;
  namespace: string;
  argoInstanceId?: string;
  // Optional runtime parameters merged into the run's spec.arguments.parameters,
  // so a run can parameterize the workflow without editing it.
  // Omitted/empty is today's behavior.
  params?: Record<string, string>;
  // A file for each named workflow-level artifact argument. Small text rides the
  // submitted manifest as an Argo raw artifact, reaching the cluster on the
  // command the run was already sending; anything bigger or binary is written to
  // the cluster's own artifact store first, under filename, and the manifest
  // carries the key. Omitted leaves each artifact on whatever source the workflow
  // itself declares.
  inputArtifacts?: Record<string, RunInputArtifact>;
  // A file that went to the cluster's store ahead of this request, name -> the
  // handle that route signed. It is how a file past what a JSON body will carry
  // reaches the connector's own 3 MiB per file. A run carrying one goes to the
  // cluster its files are already in, so it cannot also rank clusters, and it
  // cannot be re-run.
  inputHandles?: Record<string, string>;
  // Marks a run launched from the "test with sample data" panel: a normal run
  // recorded with source "test" so it is clearly labelled.
  // Omitted/false records the run as "manual".
  test?: boolean;
  // The ordered cluster preference, first choice first. The run goes to the
  // highest-ranked cluster that can take it when it goes out, or past it to a
  // lower choice whose pods are getting nodes far quicker; if none can take it
  // the run waits and does not land on one nobody ranked. Omitted keeps the
  // single connectorId/namespace target.
  clusters?: RunClusterTarget[];
};

// One entry in the audit trail (GET /api/audit), matching the Go auditEventView.
// Optional fields may be absent (omitempty).
export type AuditEvent = {
  id: string;
  occurredAt: string;
  actorEmail?: string;
  actorIp?: string;
  // "session" or "token". Absent on an older row, and on one no credential raised
  // (a cluster, a cron tick, a failed login, a group sync), so the viewer says nothing and does
  // not guess which.
  actorCredential?: string;
  actorTokenId?: string;
  actorTokenName?: string;
  action: string;
  objectType?: string;
  objectId?: string;
  // Resolved when the trail is read; objectDeleted says the team no longer has it.
  objectName?: string;
  objectDeleted?: boolean;
  outcome: string;
  details?: unknown;
  read?: boolean;
};

// --- Teams -------------------------------------------------------------
// A team's role for the calling user, in ascending privilege. owner/admin may
// manage members; editor/viewer are read-only in the team settings roster.
export type TeamRole = "owner" | "admin" | "editor" | "viewer";

// One team the caller belongs to (GET /api/teams). personal marks somebody's
// implicit personal team, which can't be left or renamed; yours says it is the caller's.
export type Can = { create: boolean; write: boolean; run: boolean; delete: boolean; manage: boolean };

export type Team = {
  id: string;
  name: string;
  role: TeamRole;
  personal: boolean;
  // The caller's own personal team, and the one owner of a team they do not own.
  yours?: boolean;
  ownerEmail?: string;
  // What the role allows, from the server's own role table. Absent on an old server.
  can?: Can;
  // The organisation the team is in, absent for none.
  organisation?: { id: string; name: string };
};

// GET /api/organisation: the active team's organisation and who has invited it.
export type OrganisationTeam = { id: string; name: string };
export type OrganisationState = {
  teamId: string;
  organisation: {
    id: string;
    name: string;
    admin: boolean;
    teams: OrganisationTeam[];
    // Every team in it signs in through the organisation's single sign-on.
    ssoRequired: boolean;
    // Only an admin is sent the teams invited and not yet joined.
    invited?: OrganisationTeam[];
  } | null;
  invitations: (OrganisationTeam & { ssoRequired: boolean })[];
};

// A team's notification settings (GET/PUT /api/teams/{id}/notifications).
// A blank notifyEmail sends to every owner who has not muted alerts, which the GET lists as ownerEmails;
// slackWebhookUrl, when set, also posts every ticked alert to a Slack incoming webhook.
// muteConnectorOffline is the mute and not the subscription: the connector-offline
// alert is on unless someone turns it off, so false is the default.
// A team's SSO connection, Google Workspace or the server's OpenID Connect provider. An unconfigured team reads back an empty domain.
export type SSOConnection = {
  // "google", "oidc" or "saml". Absent from a server that predates OIDC, which means google.
  provider?: string;
  domain: string;
  // The address the Admin SDK is read as. Blank leaves the group sync off.
  adminSubject: string;
  verified: boolean;
  enforced: boolean;
  // Days a member's machines stay connected without them signing in; 0 is never refused.
  machineSignInDays: number;
  // What the last test sign-in put in the groups claim. OIDC only.
  testGroups?: string[];
  // The providers this server has a client for.
  providers?: SSOProvider[];
  // Only on a team's: the organisation whose required connection is used in place of this one.
  managedBy?: { id: string; name: string };
};

export type SSOProvider = { id: string; name: string; issuer?: string; redirects?: string[] };

export type NotificationSummary = {
  notifyOnFailure: boolean;
  notifyOnApproval: boolean;
  notifyOnConnectorOffline: boolean;
  email: boolean;
  slack: boolean;
};

export type NotificationSettings = {
  notifyOnFailure: boolean;
  notifyOnApproval: boolean;
  notifyEmail: string;
  slackWebhookUrl: string;
  muteConnectorOffline: boolean;
};

// One member of a team (GET /api/teams/{id}/members).
export type TeamMember = {
  userId: string;
  email: string;
  role: TeamRole;
};

// One pending invite for a team (GET /api/teams/{id}/invites). expiresAt is an
// RFC3339 timestamp after which the invite token no longer accepts.
export type TeamInvite = {
  id: string;
  email: string;
  role: TeamRole;
  expiresAt: string;
};

// What happened to the invite email: sent, refused by the mail provider, or this
// server has nothing that sends mail.
export type InviteMail = "sent" | "failed" | "off";

// One row of a group's list. A pending invite has an inviteId and no userId, and
// only an owner or admin is shown those.
export type GroupEntry = {
  userId: string;
  email: string;
  inviteId?: string;
  pending?: boolean;
};

// runner and deleter carry one verb each, so a group can run without editing.
export type GrantRelation = "viewer" | "editor" | "runner" | "deleter";

// A dispatch grant to a role covers that role and every role above it.
export type DispatchRole = Exclude<TeamRole, "viewer">;

// One explicit per-resource grant. The server sets exactly one of the subjects.
export type Grant = {
  userId?: string;
  groupId?: string;
  // Dispatch grants only.
  role?: DispatchRole;
  relation: GrantRelation;
};

// Who takes over a share: one of the two.
export type ShareTaker = { userId: string } | { groupId: string };

// Something shared with a member by name. "dispatcher" is a run permission.
export type MemberShare = {
  objectType: "workflow" | "template" | "connector" | "namespace";
  objectId: string;
  name: string;
  relation: GrantRelation | "dispatcher";
  // Set on a run permission. No namespace means the whole cluster.
  clusterName?: string;
  argoInstanceId?: string;
  namespace?: string;
};

// An enabled trigger that only one person's run permission lets run.
export type DependentTrigger = { id: string; type: Trigger["type"]; workflowId: string; workflowName: string };

// What removing a member deletes. blocking has to be handed over first.
export type MemberRemoval = {
  shares: MemberShare[];
  blocking: (MemberShare & { triggers: DependentTrigger[] })[];
  tokens: { id: string; name: string }[];
};

export type HandOver = Pick<MemberShare, "objectType" | "objectId" | "relation"> & ShareTaker;

// A run permission whose holder left, waiting for an admin to hand it over.
export type WaitingPermission = {
  scopeId: string;
  userId: string;
  // "" once the account is gone.
  email: string;
  clusterName: string;
  argoInstanceId: string;
  // "" for the whole cluster.
  namespace: string;
  triggers: DependentTrigger[];
};

// The roles the sync can rank. Owner is out because no sync demotes one.
export type SSORole = Exclude<TeamRole, "owner">;

// A named set of teammates, usable as a grant subject. "idp" means a directory sync owns it and the app must not edit it.
export type Group = {
  id: string;
  name: string;
  source: "manual" | "idp";
  // Both omitted on a group kept by hand.
  idpGroupId?: string;
  ssoRole?: SSORole;
  // A mapping that does not count for the connection in force.
  unused?: boolean;
};

// "off" is every team until somebody turns the dispatch check on.
export type DispatchScopingMode = "off" | "enforce";

// How long a dagweave-owned namespace lives: one the group keeps, or one per run.
export type EphemeralNamespaceMode = "group" | "run";

// One place a run may be sent, with the people and groups allowed to send it there.
export type DispatchScope = {
  id: string;
  connectorId: string;
  argoInstanceId: string;
  namespace: string;
  grants: Grant[];
  // Whether dagweave owns the namespace's lifecycle. Under "run" the namespace
  // field is the base each run's own namespace is minted under, not a namespace.
  ephemeral: boolean;
  ephemeralMode?: EphemeralNamespaceMode;
};

// A run-identity spec is frozen once it leaves draft; changing one forks to version+1.
export type SASpecState =
  | "draft"
  | "pending"
  | "approved"
  | "rejected"
  | "revoked";

// The identity a group's runs assume: a template the operator wrote into their
// own Helm values, the answers to its form, and who it binds to.
export type SASpec = {
  id: string;
  name: string;
  version: number;
  state: SASpecState;
  templateId: string;
  params: Record<string, string>;
  subjectType?: "user" | "group" | "team";
  subjectId?: string;
  scopeIds: string[];
  createdBy?: string;
  decidedBy?: string;
  decidedAt?: string;
  decisionNote?: string;
  createdAt: string;
};

// One entry on a cluster's permission menu. dagweave never sees the rules behind it.
export type RunIdentityTemplate = {
  id: string;
  label: string;
  params?: { name: string; label?: string; required?: boolean }[];
};

// What one connector's operator turned on. An empty list is a stock install.
export type ConnectorMenu = {
  connectorId: string;
  templates: RunIdentityTemplate[];
};

// --- Triggers ----------------------------------------------------------
// An entry point that dispatches a run: "manual" (fired from the UI via a
// "Run now" button), "cron" (scheduled by CronSpec), "webhook" (fired by an
// external POST authenticated with a per-trigger secret), "github" (fired by a
// push), "sns" (fired by a message to a topic) or "s3" (fired by an S3 event
// notification delivered through an SNS topic).
export type TriggerType = "manual" | "cron" | "webhook" | "github" | "sns" | "s3";

// What a scheduled firing does while the trigger's last run is still going. Argo's names.
export type ConcurrencyPolicy = "Allow" | "Forbid" | "Replace";

export type Trigger = {
  id: string;
  workflowId: string;
  connectorId: string;
  namespace: string;
  argoInstanceId?: string;
  type: TriggerType;
  enabled: boolean;
  cronSpec?: string;
  concurrencyPolicy?: ConcurrencyPolicy;
  // Webhook only: the trigger requires signed (HMAC), replay-protected requests.
  // Derived server-side; the signing key itself is never exposed here.
  signed?: boolean;
  // GitHub only: the "owner/name" repo and branch a push must match to fire.
  gitRepo?: string;
  gitBranch?: string;
  // Generic per-source config bag (non-secret). SNS triggers carry topicArn here;
  // S3 triggers carry bucket, topicArn and optional prefix and suffix.
  config?: Record<string, string>;
  nextFireAt?: string;
  lastFiredAt?: string;
  // The most recent fire attempt's outcome: absent/"" == clean, otherwise the
  // dispatch error (e.g. the connector went offline). Surfaced so a trigger that
  // silently stopped firing shows a reason.
  lastError?: string;
  // sns and s3: the last signed message the receiver took, and what came of it.
  lastEventAt?: string;
  lastEventOutcome?: "confirmed" | "started" | "ignored" | "refused";
  lastEventDetail?: string;
  // Where a webhook is fired, or the receiver an sns or s3 subscription points at. Not secret.
  webhookUrl?: string;
  snsUrl?: string;
  // The workflow it fires, named, for the team-wide list.
  workflowName?: string;
  // The newest run it started, so "Last run" opens it.
  lastRunId?: string;
  createdAt?: string;
  updatedAt?: string;
};

export type CreateTriggerRequest = {
  workflowId: string;
  connectorId: string;
  namespace: string;
  argoInstanceId?: string;
  type: TriggerType;
  enabled: boolean;
  cronSpec?: string;
  concurrencyPolicy?: ConcurrencyPolicy;
  // Webhook only: when true the server issues a signing key and requires signed
  // (HMAC), replay-protected requests. The key is returned once in the reply, and
  // no bearer secret is issued at all: the receiver would never read one.
  signed?: boolean;
  // GitHub only: the repo ("owner/name") and branch a push must match to fire.
  gitRepo?: string;
  gitBranch?: string;
  // SNS only: the topic ARN binding. Only messages from this topic may fire the
  // trigger, and the server refuses a create without one.
  snsTopicArn?: string;
};

// POST /api/triggers reply. An unsigned webhook returns webhookUrl + secret,
// shown once and never returned again. A signed one returns webhookUrl +
// signingKey on the same terms and no secret, because the receiver authenticates
// it by HMAC and never reads one. An sns trigger returns snsUrl, the receiver
// endpoint to paste into SNS. Other types return just the id.
export type CreateTriggerResult = Trigger & {
  secret?: string;
  signingKey?: string;
};

// A canvas trigger node's subtype. Trigger nodes are the flow's entry point and
// are workflow-level config, not DAG tasks: "schedule" drives Kind=CronWorkflow +
// cron, "webhook" links a webhook trigger record, "manual" is a plain workflow.
// They never appear in the compiled IR (toIR strips them).
export type TriggerKind = "manual" | "schedule" | "webhook";

// Data carried on each React Flow node.
export type WorkflowNodeData = {
  typeId: string;
  label: string;
  ports: Ports;
  config: Record<string, unknown>;
  // Set only on entry trigger nodes (React Flow node.type === "trigger"). The
  // node is UI-only: it maps to workflow-level Kind/cron/webhook config and is
  // excluded from the IR the compiler sees.
  triggerKind?: TriggerKind;
  name?: string;
  forEach?: ForEach;
  // Editable, verbatim text lines for the withItems loop (one item per line).
  // Serialized to IR as a trimmed, non-empty string list; only one of forEach /
  // withItems / withSequence is ever set at a time (mutually exclusive in Argo).
  when?: string;
  // Replaces the && of wired steps as this step's Argo depends; names only wired steps.
  depends?: string;
  withItems?: string[];
  withSequence?: Sequence;
  advanced?: NodeAdvanced;
  // Verbatim Argo template for a raw-template passthrough node; carried through
  // untouched so an imported unmapped template still recompiles.
  raw?: unknown;
  // Verbatim per-task Argo arguments for a raw-template passthrough node; carried
  // through untouched (raw nodes only) so a load->save doesn't lose them.
  arguments?: unknown;
  // The node's source Argo template name; the compiler rewrites stale refs by it.
  sourceTemplate?: string;
  nodeVersion?: string;
  // The imported node's remainder, riding on the node itself so a delete takes it along and a rename cannot strand it.
  carried?: CarriedNode;
};

// The full loop config for a node; at most one field is set. Replacing the
// whole block at once keeps the three Argo loop types mutually exclusive in the
// Inspector.
export type NodeLoop = {
  forEach?: ForEach;
  withItems?: string[];
  withSequence?: Sequence;
};

// Data carried on each React Flow edge.
export type WorkflowEdgeData = {
  kind: EdgeKind;
  // Set only on a drawn reference line (referenceEdges.ts), which is never stored:
  // its tooltip, whether its step is upstream, and whether an edge already joins
  // the same two steps.
  title?: string;
  late?: boolean;
  beside?: boolean;
};

export const CONTROL_HANDLE = "run-after";

// GET /api/analysis: the run history read as a whole. Mirrors api/analysis.go.
export type AnalysisPoint = {
  start: string;
  runs: number;
  failed: number;
  successRate: number;
  p95Sec: number;
  samples: number;
};

export type AnalysisTemplate = {
  workflowId: string;
  workflowName: string;
  runs: number;
  successRate: number;
  p50Sec: number;
  p95Sec: number;
  samples: number;
  baselineRuns: number;
  baselineSuccessRate: number;
  baselineP95Sec: number;
  baselineSamples: number;
  regression: boolean;
  latestRunId?: string;
  series: AnalysisPoint[];
};

export type AnalysisStep = {
  workflowId: string;
  workflowName: string;
  step: string;
  runs: number;
  failures: number;
  samples: number;
  p50Sec: number;
  p95Sec: number;
  flipRate: number;
  latestRunId?: string;
};

export type AnalysisCluster = {
  message: string;
  count: number;
  workflows: string[];
  steps: string[];
  firstSeen: string;
  lastSeen: string;
  runIds: string[];
};

export type AnalysisCell = "succeeded" | "failed" | "running" | "skipped" | "";

export type AnalysisGrid = {
  workflowId: string;
  workflowName: string;
  steps: string[];
  runs: { id: string; createdAt: string; phase: string; cells: AnalysisCell[] }[];
};

export type Analysis = {
  since: string;
  days: number;
  baselineSince: string;
  flipThreshold: number;
  truncated: boolean;
  templates: AnalysisTemplate[];
  slowestSteps: AnalysisStep[];
  flakySteps: AnalysisStep[];
  failureClusters: AnalysisCluster[];
  grid: AnalysisGrid;
};

// One Kubernetes event on a step's pod.
export type PodEvent = {
  type: string;
  reason: string;
  message: string;
  count: number;
  firstSeen: string;
  lastSeen: string;
};

// A run and the runs it started or was started by, flat; each row names its parent.
export type RunTree = { rootId: string; runs: RunSummary[] };

// One approval or rejection of the steps a run waited at; by is empty with auth off.
export interface RunDecision {
  by: string;
  at: string;
  steps: string;
  // Why it was rejected, when the person said.
  reason?: string;
}
