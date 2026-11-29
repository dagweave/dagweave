// Package ir defines the graph intermediate representation, the source of
// truth for a workflow. The canvas edits it, the compiler reads it. The IR
// never mentions Argo; the compiler's blueprint layer is what knows Argo.
package ir

import "encoding/json"

// Argo's two orchestration shapes; ShapeDag is the zero value and the default.
const (
	ShapeDag   = "dag"
	ShapeSteps = "steps"
)

// Workflow is one canvas graph.
type Workflow struct {
	WorkflowID string `json:"workflowId"`
	Name       string `json:"name"`
	// GenerateName carries Argo's metadata.generateName, a prefix Argo appends a
	// random suffix to (e.g. "conditional-"). It is preserved verbatim (trailing
	// dash and all) so an imported Workflow that used generateName round-trips to
	// generateName rather than being flattened into a fixed metadata.name. Set by
	// the decompiler when the source has generateName and no name; the compiler
	// emits metadata.generateName instead of metadata.name when it is set. A
	// new/blank dagweave workflow leaves this empty and uses Name.
	GenerateName string  `json:"generateName,omitempty"`
	Params       []Param `json:"params,omitempty"`
	// Global artifact arguments: the artifact counterpart of Params.
	Artifacts []Artifact `json:"artifacts,omitempty"`
	Settings  *Settings  `json:"settings,omitempty"`
	Nodes     []Node     `json:"nodes"`
	Edges     []Edge     `json:"edges"`
	// Kind is the Argo manifest kind the workflow compiles to and was imported
	// from: Workflow, WorkflowTemplate, ClusterWorkflowTemplate or CronWorkflow.
	// Empty is treated as WorkflowTemplate (the historical default) so older IR
	// still compiles unchanged. Preserved across a round-trip so importing a
	// Workflow does not turn it into a WorkflowTemplate.
	Kind string `json:"kind,omitempty"`
	// Entrypoint names the template the workflow starts at. Empty means the
	// compiler's default ("main"). It is set by the raw-template passthrough
	// importer when the imported YAML's entrypoint is not a DAG we can model.
	Entrypoint string `json:"entrypoint,omitempty"`
	// EntrypointShape is ShapeSteps or ShapeDag; empty means dag, as it always did.
	EntrypointShape string `json:"entrypointShape,omitempty"`
	// The entrypoint template's own declared I/O, verbatim: the caller's contract, which the synthesized wrapper would otherwise lose.
	EntrypointInputs  json.RawMessage `json:"entrypointInputs,omitempty"`
	EntrypointOutputs json.RawMessage `json:"entrypointOutputs,omitempty"`
	// The entrypoint template's own metadata block, verbatim, lost the same way the declared I/O was: neither spec.podMetadata nor the manifest's own labels.
	EntrypointMetadata json.RawMessage `json:"entrypointMetadata,omitempty"`
	// RawTemplates carries verbatim Argo templates the importer could not model
	// as nodes (Phase 0 passthrough). The compiler appends them to spec.templates
	// unchanged so an imported workflow still round-trips.
	RawTemplates []json.RawMessage `json:"rawTemplates,omitempty"`
	// Cron carries the CronWorkflow wrapper fields (everything outside the
	// embedded workflow spec) so a CronWorkflow round-trips with its schedule and
	// scheduling policy intact. Only meaningful when Kind == "CronWorkflow".
	Cron *CronConfig `json:"cron,omitempty"`

	// Spec keys nothing else here models, verbatim; see decompiler/extras.go.
	SpecExtras json.RawMessage `json:"specExtras,omitempty"`

	// The same rescue for a CronWorkflow's own spec keys. SpecExtras covers the
	// nested workflowSpec, so without this the CronWorkflowSpec's own unmodelled
	// keys (workflowMetadata, stopStrategy, ...) have nowhere to live.
	CronExtras json.RawMessage `json:"cronExtras,omitempty"`

	// The same rescue per template, keyed by the template's name in the source.
	TemplateExtras map[string]json.RawMessage `json:"templateExtras,omitempty"`
}

// CronConfig holds the CronWorkflow-specific scheduling knobs that live on
// spec.* alongside the embedded workflowSpec. Only the commonly-used fields are
// modeled; everything is optional and omitted from the compiled YAML when unset.
// The UI sets Schedule when the user picks CronWorkflow; an imported v3.6+
// manifest that uses the schedules[] list is preserved verbatim in Schedules.
type CronConfig struct {
	// Schedule is a single cron expression (Argo spec.schedule). The UI sets this.
	Schedule string `json:"schedule,omitempty"`
	// Schedules is the v3.6+ list form (Argo spec.schedules). Preserved as-is on
	// import so a manifest using the plural field round-trips unchanged.
	Schedules []string `json:"schedules,omitempty"`
	// Timezone is the tz name the schedule is evaluated against (e.g. "Asia/Tokyo").
	Timezone string `json:"timezone,omitempty"`
	// ConcurrencyPolicy is Allow / Forbid / Replace.
	ConcurrencyPolicy string `json:"concurrencyPolicy,omitempty"`
	// StartingDeadlineSeconds bounds how late a missed run may still start.
	StartingDeadlineSeconds *int64 `json:"startingDeadlineSeconds,omitempty"`
	// Suspend stops new workflows from being scheduled when true.
	Suspend bool `json:"suspend,omitempty"`
	// SuccessfulJobsHistoryLimit / FailedJobsHistoryLimit cap retained child runs.
	SuccessfulJobsHistoryLimit *int32 `json:"successfulJobsHistoryLimit,omitempty"`
	FailedJobsHistoryLimit     *int32 `json:"failedJobsHistoryLimit,omitempty"`
	// An expression a due run must satisfy before it is actually scheduled.
	When string `json:"when,omitempty"`
}

// Settings holds workflow-level configuration that lives outside the DAG, the
// spec/metadata knobs the canvas has no topology for. Kept Argo-agnostic here;
// the compiler maps each field to the corresponding WorkflowSpec/ObjectMeta
// field. Every field is optional and omitted from the compiled YAML when unset.
type Settings struct {
	Namespace          string `json:"namespace,omitempty"`
	ServiceAccountName string `json:"serviceAccountName,omitempty"`
	Parallelism        *int64 `json:"parallelism,omitempty"`
	// DagParallelism caps concurrent tasks in the entrypoint DAG, not pods workflow-wide.
	DagParallelism *int64 `json:"dagParallelism,omitempty"`
	// DagFailFast is spec.templates[].failFast: fail the template once an expanded child has.
	DagFailFast *bool `json:"dagFailFast,omitempty"`
	// DagSchedulingFailFast is dag.failFast: on by default, false runs every branch to the end.
	DagSchedulingFailFast *bool `json:"dagSchedulingFailFast,omitempty"`
	// DagTarget is dag.target: the space-separated tasks the DAG runs up to.
	DagTarget string `json:"dagTarget,omitempty"`
	// Argo spec.priority; a pointer so an explicit 0 stays distinct from unset.
	Priority *int32 `json:"priority,omitempty"`
	// Metrics holds workflow-level Prometheus metrics (Argo spec.metrics), and
	// DagMetrics the entrypoint DAG's own metrics, both as YAML strings, since the
	// Prometheus structure is richer than a single control.
	Metrics    string     `json:"metrics,omitempty"`
	DagMetrics string     `json:"dagMetrics,omitempty"`
	Semaphore  *Semaphore `json:"semaphore,omitempty"`
	Mutex      *Mutex     `json:"mutex,omitempty"`
	// Synchronization preserves a spec.synchronization block the typed semaphore/
	// mutex controls don't model (e.g. the v3.7 database-backed form), as YAML.
	Synchronization string `json:"synchronization,omitempty"`
	// WorkflowTemplateRef makes this workflow run a referenced WorkflowTemplate
	// instead of its own templates (Argo spec.workflowTemplateRef).
	WorkflowTemplateRef *WorkflowTemplateRef `json:"workflowTemplateRef,omitempty"`
	// The three spec.ttlStrategy dials; the per-outcome two override the first.
	TTLSecondsAfterCompletion *int32 `json:"ttlSecondsAfterCompletion,omitempty"`
	TTLSecondsAfterSuccess    *int32 `json:"ttlSecondsAfterSuccess,omitempty"`
	TTLSecondsAfterFailure    *int32 `json:"ttlSecondsAfterFailure,omitempty"`
	// ActiveDeadlineSeconds caps the whole workflow's run time (Argo
	// spec.activeDeadlineSeconds). Distinct from a node's template-level deadline.
	ActiveDeadlineSeconds *int64 `json:"activeDeadlineSeconds,omitempty"`
	// PodGC controls when the workflow's pods are garbage-collected.
	PodGC *PodGC `json:"podGC,omitempty"`
	// OnExit names a template run when the workflow finishes, regardless of
	// success or failure (Argo spec.onExit), the exit handler. Its template (and
	// any it references) is carried in RawTemplates so it round-trips.
	OnExit string `json:"onExit,omitempty"`
	// Hooks are lifecycle hooks that run a template at a workflow event (Argo
	// spec.hooks), optionally gated by an expression. Referenced templates ride in
	// RawTemplates so they round-trip.
	Hooks []Hook `json:"hooks,omitempty"`
	// TemplateDefaults holds default values applied to every template (Argo
	// spec.templateDefaults), carried as a YAML string.
	TemplateDefaults string `json:"templateDefaults,omitempty"`
	// PodSpecPatch is a strategic-merge patch (YAML/JSON string) applied to every
	// pod in the workflow (Argo spec.podSpecPatch).
	PodSpecPatch string `json:"podSpecPatch,omitempty"`
	// Argo 4.1 spec.podResources: one budget for the whole pod, which a template-level value overrides.
	PodResources *Resources `json:"podResources,omitempty"`
	// Argo 4.1 spec.resourceClaims: the devices every pod asks Kubernetes for, which a node's own list replaces outright.
	ResourceClaims []ResourceClaim `json:"resourceClaims,omitempty"`
	// ImagePullSecrets names secrets used to pull images for all pods (Argo
	// spec.imagePullSecrets).
	ImagePullSecrets []string `json:"imagePullSecrets,omitempty"`
	// ArtifactRepositoryRef points the workflow at a configmap-backed artifact
	// repository config (Argo spec.artifactRepositoryRef).
	ArtifactRepositoryRef *ArtifactRepositoryRef `json:"artifactRepositoryRef,omitempty"`
	// ArtifactGCStrategy sets when output artifacts are deleted (Argo
	// spec.artifactGC.strategy): OnWorkflowCompletion / OnWorkflowDeletion / Never.
	ArtifactGCStrategy string `json:"artifactGCStrategy,omitempty"`
	// ArchiveLogs, when set, requests that the workflow's main-container logs be
	// archived to the artifact repository (Argo spec.archiveLogs). A *bool so an
	// explicit false round-trips distinctly from unset.
	ArchiveLogs *bool `json:"archiveLogs,omitempty"`
	// DNSConfig sets custom pod DNS (Argo spec.dnsConfig).
	DNSConfig *DNSConfig `json:"dnsConfig,omitempty"`
	// PodDisruptionBudget caps concurrent pod disruptions (Argo
	// spec.podDisruptionBudget).
	PodDisruptionBudget *PodDisruptionBudget `json:"podDisruptionBudget,omitempty"`
	// The manifest object's own metadata, where Argo's UI reads a workflow's title and description from.
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	// PodMetadata applies labels/annotations to every workflow pod (Argo
	// spec.podMetadata).
	PodMetadata *PodMeta `json:"podMetadata,omitempty"`
	// WorkflowMetadata applies labels/annotations to the workflow object itself
	// (Argo spec.workflowMetadata), including expression-derived labels.
	WorkflowMetadata *WorkflowMeta `json:"workflowMetadata,omitempty"`
	// Volumes are workflow-level volume definitions (Argo spec.volumes) a node's
	// container mounts via NodeAdvanced.VolumeMounts. Defining a volume here and
	// referencing its name from a mount is how the two coordinate.
	Volumes []Volume `json:"volumes,omitempty"`
	// VolumeClaimTemplates are workflow-level PVC templates (Argo
	// spec.volumeClaimTemplates): a fresh PersistentVolumeClaim is provisioned per
	// workflow run and torn down after, mounted by name like a Volume.
	VolumeClaimTemplates []VolumeClaimTemplate `json:"volumeClaimTemplates,omitempty"`
}

// PodGC configures pod garbage collection (Argo spec.podGC). Strategy is one of
// OnPodCompletion / OnPodSuccess / OnWorkflowCompletion / OnWorkflowSuccess.
// LabelSelector, when set, limits GC to pods matching these labels. DeleteDelay
// (a duration string) delays deletion after the strategy fires.
type PodGC struct {
	Strategy      string            `json:"strategy,omitempty"`
	LabelSelector map[string]string `json:"labelSelector,omitempty"`
	DeleteDelay   string            `json:"deleteDelay,omitempty"`
}

// Hook is one lifecycle hook (Argo spec.hooks[event]). Event is the hook name
// (e.g. "exit" or "running"), Template the template it runs, and Expression an
// optional guard for when it fires.
type Hook struct {
	Event      string `json:"event"`
	Template   string `json:"template,omitempty"`
	Expression string `json:"expression,omitempty"`
}

// ArtifactRepositoryRef selects the artifact repository config (Argo
// spec.artifactRepositoryRef): the configmap holding it and the key within.
type ArtifactRepositoryRef struct {
	ConfigMap string `json:"configMap,omitempty"`
	Key       string `json:"key,omitempty"`
}

// DNSConfig mirrors Kubernetes pod DNSConfig (Argo spec.dnsConfig): extra
// nameservers, search domains, and resolver options (name -> value).
type DNSConfig struct {
	Nameservers []string          `json:"nameservers,omitempty"`
	Searches    []string          `json:"searches,omitempty"`
	Options     map[string]string `json:"options,omitempty"`
}

// PodDisruptionBudget mirrors spec.podDisruptionBudget. Values are counts or
// percentages ("50%"); at most one is normally set.
type PodDisruptionBudget struct {
	MinAvailable   string `json:"minAvailable,omitempty"`
	MaxUnavailable string `json:"maxUnavailable,omitempty"`
}

// PodMeta is labels/annotations applied to workflow pods (Argo spec.podMetadata).
type PodMeta struct {
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// WorkflowMeta is labels/annotations applied to the workflow object (Argo
// spec.workflowMetadata). LabelsFrom holds expression-derived labels
// (name -> expression).
type WorkflowMeta struct {
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	LabelsFrom  map[string]string `json:"labelsFrom,omitempty"`
}

// VolumeClaimTemplate is one entry of spec.volumeClaimTemplates: a named PVC
// whose Spec (accessModes, resources.requests.storage, storageClassName, ...) is
// held verbatim, mirroring how Volume holds its source, so any PVC option
// round-trips without modeling the whole PersistentVolumeClaimSpec.
type VolumeClaimTemplate struct {
	Name string          `json:"name"`
	Spec json.RawMessage `json:"spec,omitempty"`
}

// Volume is one workflow-level volume definition (Argo spec.volumes[]). Name is
// what a VolumeMount references. Source carries the verbatim Kubernetes volume
// source object (e.g. {"emptyDir":{}} or {"configMap":{"name":"cfg"}}) so any
// source kind round-trips losslessly without modeling the whole k8s union, the
// compiler unmarshals it straight into the corev1 volume and the decompiler
// marshals it back out.
type Volume struct {
	Name   string          `json:"name"`
	Source json.RawMessage `json:"source,omitempty"`
}

// Semaphore limits concurrency via a configmap-backed counter (Argo
// spec.synchronization.semaphores[].configMapKeyRef).
type Semaphore struct {
	ConfigMap string `json:"configMap"`
	Key       string `json:"key"`
}

// WorkflowTemplateRef references an external WorkflowTemplate (or, when
// ClusterScope, a ClusterWorkflowTemplate) to run instead of local templates.
type WorkflowTemplateRef struct {
	Name         string `json:"name,omitempty"`
	ClusterScope bool   `json:"clusterScope,omitempty"`
}

// Mutex serializes access via a named lock (Argo spec.synchronization.mutexes[]).
type Mutex struct {
	Name string `json:"name"`
}

// Synchronization is the lock one template takes (Argo template.synchronization),
// held for that step rather than for the run. Same two controls Settings carries;
// a block richer than they hold keeps the template a raw passthrough on import.
type Synchronization struct {
	Semaphore *Semaphore `json:"semaphore,omitempty"`
	Mutex     *Mutex     `json:"mutex,omitempty"`
}

// Param is a global workflow parameter. Its Value is the default; nodes reference
// it via {{workflow.parameters.<name>}} tokens typed into their config.
type Param struct {
	Name string `json:"name"`
	// nil is no default at all (Argo makes the param required); "" is a real default.
	Value       *string `json:"value,omitempty"`
	Description string  `json:"description,omitempty"`
	// Reads the value out of a ConfigMap at submit time instead of Value.
	ValueFrom *ConfigMapValue `json:"valueFrom,omitempty"`
	// The values the launch form offers; Argo itself refuses any other at submit.
	// With a JSON array as the default the form offers several, and Argo is not told.
	Enum []string `json:"enum,omitempty"`
}

// ConfigMapValue is Argo's parameter.valueFrom.configMapKeyRef: which key, which map.
type ConfigMapValue struct {
	ConfigMap string `json:"configMap"`
	Key       string `json:"key"`
}

// Artifact is one global artifact argument (Argo spec.arguments.artifacts[]).
type Artifact struct {
	Name string `json:"name"`
	// The artifact minus its name, verbatim, the way Volume carries its source.
	Source json.RawMessage `json:"source,omitempty"`
}

// Node is one instance of a node type on the canvas. Config is left raw here;
// each node type's blueprint decodes it against that type's own schema.
type Node struct {
	ID     string          `json:"id"`
	TypeID string          `json:"typeId"`
	Config json.RawMessage `json:"config,omitempty"`
	// Raw holds a verbatim Argo template for passthrough nodes (typeId
	// "raw-template") the importer could not map to a typed blueprint. A node
	// carries Config (typed nodes) or Raw (passthrough), never both.
	Raw json.RawMessage `json:"raw,omitempty"`
	// Arguments carries a raw passthrough task's per-instance Argo arguments
	// (wfv1.Arguments) verbatim. A raw template body is emitted once and shared by
	// every task referencing it, so the per-task arguments (e.g. a message=A/B/C/D
	// parameter) must live on the node, not the shared template. Only meaningful
	// for raw nodes; typed nodes encode their arguments in Config. Omitted when the
	// task has no arguments.
	Arguments json.RawMessage `json:"arguments,omitempty"`
	// Name is an optional human label. When set, the compiler uses a sanitized,
	// unique form of it as the Argo DAG task name (falling back to ID otherwise),
	// and the canvas shows it in place of the node type's label.
	Name string `json:"name,omitempty"`
	// Label is the step's type label on the canvas, such as "Script" or a catalog
	// item's title. With no Name it names the task and the template, so the YAML
	// reads like the canvas. An imported node leaves it empty and keeps its names.
	Label string `json:"label,omitempty"`
	// SourceTemplate is the original Argo template name a typed node was
	// decompiled from. The compiler re-emits a typed leaf under a content-hash
	// name, so references that live outside the node graph (spec.onExit,
	// spec.hooks, and verbatim/recursive template bodies) are rewritten from this
	// original name to the emitted name. Empty for nodes not created by import.
	SourceTemplate string `json:"sourceTemplate,omitempty"`
	// NodeVersion pins the blueprint version to compile against. Empty means the
	// latest registered version; the compiler resolves it via registry.Resolve.
	NodeVersion string `json:"nodeVersion,omitempty"`
	// ForEach, when set, fans this node out over the items of a list expression
	// (Argo withParam), running one task instance per element.
	ForEach *ForEach `json:"forEach,omitempty"`
	// When is an Argo conditional expression (task/step `when`). When it evaluates
	// false the node is skipped. Empty means the node always runs.
	When string `json:"when,omitempty"`
	// Depends replaces the task's depends, which is otherwise every wired step
	// joined with &&. It may only name the steps wired into this one, so the
	// canvas still shows what the step waits for. It only changes on what outcome.
	Depends string `json:"depends,omitempty"`
	// WithItems fans this node out over a static, inline list (Argo withItems),
	// running one instance per element. Each item is stored verbatim as JSON, so it
	// may be a string, number, bool or object. Mutually exclusive with ForEach and
	// WithSequence.
	WithItems []json.RawMessage `json:"withItems,omitempty"`
	// WithSequence fans this node out over a numeric range (Argo withSequence).
	// Mutually exclusive with ForEach and WithItems.
	WithSequence *Sequence `json:"withSequence,omitempty"`
	// ContinueOn is an Argo task/step `continueOn` block, carried verbatim.
	ContinueOn json.RawMessage `json:"continueOn,omitempty"`
	// Hooks is an Argo task/step `hooks` map, carried verbatim.
	Hooks json.RawMessage `json:"hooks,omitempty"`
	// OnExit names a template run after this node, whatever the outcome.
	OnExit string `json:"onExit,omitempty"`
	// Inline marks a raw node whose Raw body rides on the task, not spec.templates.
	Inline bool `json:"inline,omitempty"`
	// Advanced holds optional pod/template-level knobs layered onto this node's
	// Argo template. Only meaningful for pod-based nodes (those with a container
	// or script). Absent by default, every field is omitempty, so leaving it
	// unset changes nothing in the compiled output.
	Advanced *NodeAdvanced `json:"advanced,omitempty"`
	Position Position      `json:"position"`
}

// NodeAdvanced mirrors the workflow-level Settings pattern one level down: an
// optional, Argo-agnostic block of pod/template-scoped knobs the compiler maps
// onto a node's Argo template. Every field is optional and omitted from the
// compiled YAML when unset. Because these settings are template-scoped in Argo,
// two instances of the same node type with different Advanced blocks must emit
// distinct templates, the compiler feeds this block into the template-name hash.
type NodeAdvanced struct {
	// Resources sets container CPU/memory requests and limits.
	Resources *Resources `json:"resources,omitempty"`
	// Argo 4.1 template.podResources: this pod's own whole-pod budget, overriding the workflow-level one.
	PodResources *Resources `json:"podResources,omitempty"`
	// Argo 4.1 template.resourceClaims: this pod's own devices, replacing the workflow-level list rather than adding to it.
	ResourceClaims []ResourceClaim `json:"resourceClaims,omitempty"`
	// container.resources.claims[]: which declared devices this step's container asks for. A claim nobody names holds the pod and reaches nothing.
	ContainerClaims []string `json:"containerClaims,omitempty"`
	// NodeSelector pins the pod to nodes matching these labels (template-level).
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// Env adds container environment variables.
	Env []EnvVar `json:"env,omitempty"`
	// EnvFrom pulls env vars from ConfigMaps/Secrets into the container.
	EnvFrom []EnvFromRef `json:"envFrom,omitempty"`
	// RetryLimit, RetryPolicy and the RetryBackoff* fields configure the template's
	// retryStrategy. RetryLimit set enables retries; RetryBackoffFactor multiplies
	// the base duration after each failed retry (exponential backoff) and
	// RetryBackoffMaxDuration caps the total backoff.
	RetryLimit              *int   `json:"retryLimit,omitempty"`
	RetryPolicy             string `json:"retryPolicy,omitempty"`
	RetryBackoffDuration    string `json:"retryBackoffDuration,omitempty"`
	RetryBackoffFactor      *int   `json:"retryBackoffFactor,omitempty"`
	RetryBackoffMaxDuration string `json:"retryBackoffMaxDuration,omitempty"`
	// template.memoize; Argo needs a key and a cache, so neither emits without both.
	MemoizeKey            string `json:"memoizeKey,omitempty"`
	MemoizeMaxAge         string `json:"memoizeMaxAge,omitempty"`
	MemoizeCacheConfigMap string `json:"memoizeCacheConfigMap,omitempty"`
	// template.synchronization: the lock this one step holds, where Settings' pair holds for the whole run.
	Synchronization *Synchronization `json:"synchronization,omitempty"`
	// ActiveDeadlineSeconds caps the template's total run time (template-level).
	ActiveDeadlineSeconds *int64 `json:"activeDeadlineSeconds,omitempty"`
	// Timeout maps to the template's timeout (a duration string, e.g. "30s").
	Timeout string `json:"timeout,omitempty"`
	// Argo 4.1 template.pendingTimeout: how long a pod may sit Pending before Argo gives up, where Timeout budgets the whole run.
	PendingTimeout string `json:"pendingTimeout,omitempty"`
	// ImagePullPolicy sets the container's imagePullPolicy (Always/IfNotPresent/Never).
	ImagePullPolicy string `json:"imagePullPolicy,omitempty"`
	// PodSpecPatch is a raw YAML strategic-merge patch applied to the pod spec,
	// the escape hatch for knobs not modeled above.
	PodSpecPatch string `json:"podSpecPatch,omitempty"`
	// VolumeMounts mounts workflow-level volumes (see Settings.Volumes) into this
	// node's container. Each entry references a volume by name.
	VolumeMounts []VolumeMount `json:"volumeMounts,omitempty"`
	// Daemon runs this node as a long-lived service: the workflow proceeds once the
	// container is ready and tears it down at the end (Argo template.daemon).
	Daemon *bool `json:"daemon,omitempty"`
	// Sidecars and InitContainers are extra containers on this node's pod (Argo
	// template.sidecars / template.initContainers), held as YAML since a container
	// spec is richer than a single control.
	Sidecars       string `json:"sidecars,omitempty"`
	InitContainers string `json:"initContainers,omitempty"`
	// PriorityClassName and SchedulerName are pod scheduling knobs
	// (template.priorityClassName / template.schedulerName).
	PriorityClassName string `json:"priorityClassName,omitempty"`
	SchedulerName     string `json:"schedulerName,omitempty"`
	// Tolerations and Affinity control where the pod schedules
	// (template.tolerations / template.affinity), held as YAML.
	Tolerations string `json:"tolerations,omitempty"`
	Affinity    string `json:"affinity,omitempty"`
	// ServiceAccountName runs this node's pod under a specific service account
	// (template.serviceAccountName).
	ServiceAccountName string `json:"serviceAccountName,omitempty"`
	// template.securityContext, a k8s PodSecurityContext: container-only keys (privileged, capabilities) are dropped, not applied.
	SecurityContext string `json:"securityContext,omitempty"`
	// This step's Prometheus metrics (template.metrics), as YAML.
	Metrics string `json:"metrics,omitempty"`
	// This one template's own metadata (template.metadata), which Argo puts on the pods it runs; Settings.PodMetadata is the workflow-wide version.
	PodMetadata *PodMeta `json:"podMetadata,omitempty"`
}

// VolumeMount mounts a workflow-level Volume into a container at a path (Argo
// container.volumeMounts[]). Name must match a Settings.Volumes entry.
type VolumeMount struct {
	Name      string `json:"name"`
	MountPath string `json:"mountPath"`
	SubPath   string `json:"subPath,omitempty"`
	ReadOnly  bool   `json:"readOnly,omitempty"`
}

// Resources holds container resource requests and limits. Values are Kubernetes
// quantity strings (e.g. "500m", "256Mi").
type Resources struct {
	CPURequest    string `json:"cpuRequest,omitempty"`
	CPULimit      string `json:"cpuLimit,omitempty"`
	MemoryRequest string `json:"memoryRequest,omitempty"`
	MemoryLimit   string `json:"memoryLimit,omitempty"`
}

// ResourceClaim is one device a pod reserves through Kubernetes Dynamic Resource
// Allocation (Argo resourceClaims[], a k8s PodResourceClaim). Name is what a
// container asks for it by; exactly one of ResourceClaimName (share a claim that
// already exists) and ResourceClaimTemplateName (mint one per pod) is set.
type ResourceClaim struct {
	Name                      string `json:"name"`
	ResourceClaimName         string `json:"resourceClaimName,omitempty"`
	ResourceClaimTemplateName string `json:"resourceClaimTemplateName,omitempty"`
}

// EnvVar is a literal container environment variable.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// EnvFromRef pulls all keys of a ConfigMap or Secret into the container's env,
// optionally under a prefix. Exactly one of ConfigMap/Secret is expected.
type EnvFromRef struct {
	ConfigMap string `json:"configMap,omitempty"`
	Secret    string `json:"secret,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
}

// ForEach fans a node out over a list. Items is an expression that resolves to a
// JSON list, e.g. {{workflow.parameters.targets}}, an upstream task's output
// parameter, or a literal JSON array, and maps to Argo's withParam.
type ForEach struct {
	Items string `json:"items"`
}

// Sequence fans a node out over a numeric range (Argo withSequence). Count is the
// number of elements; alternatively Start/End bound the range (Count and End are
// not used together). Format is an optional printf format applied to each value.
// All fields are optional strings, a plain integer or an interpolation token.
type Sequence struct {
	Count  string `json:"count,omitempty"`
	Start  string `json:"start,omitempty"`
	End    string `json:"end,omitempty"`
	Format string `json:"format,omitempty"`
}

// CatalogRefConfig is the Config shape of a catalog-ref node (its TypeID is
// registry.CatalogRefTypeID, "catalog-ref"): a node that compiles to an Argo DAG
// task referencing an external, dagweave-authored WorkflowTemplate by name instead
// of a local template body. WFTName is the target WorkflowTemplate's name and
// Template the entrypoint template within that WFT, together they form the Argo
// templateRef. Params are the parameter arguments passed to it (name -> value),
// which the compiler turns into task.Arguments.Parameters and the decompiler
// recovers back. It lives in Node.Config (no new Node field), mirroring how a
// raw-template node carries its verbatim body in Node.Raw. Parameter arguments
// wired from other nodes (data edges) are not stored here, the decompiler recovers
// those as edges, matching how typed nodes handle data-edge bindings.
//
// Two axes of identity coexist:
//   - ItemID + Semver are the authored identity: the catalog item and version the
//     user picked in the node picker. A node authored from the catalog carries these
//     with WFTName empty until the server resolves them.
//   - WFTName + Template are the resolved values the server fills in at save time:
//     the minted base-vN cluster name (from ResolveOrMint) and the WFT's
//     spec.entrypoint. The resolve seam maps (ItemID, Semver) -> content-hash ->
//     base-vN and writes the result here, so the run/compile paths and the deploy
//     path all see WFTName=base-vN. A node imported from an existing manifest instead
//     arrives with WFTName set and ItemID empty (round-trip does not recover ItemID).
type CatalogRefConfig struct {
	// ItemID and Semver are the authored catalog identity; empty on an imported node.
	ItemID   string            `json:"itemId,omitempty"`
	Semver   string            `json:"semver,omitempty"`
	WFTName  string            `json:"wftName"`
	Template string            `json:"template"`
	Params   map[string]string `json:"params,omitempty"`
	// ClusterScope resolves WFTName as a ClusterWorkflowTemplate, not a namespaced one.
	ClusterScope bool `json:"clusterScope,omitempty"`
	// Outputs are the item's entrypoint outputs, in Argo's shape, copied in when the
	// step is dropped. They are its output ports, read by registry.DeclaredPorts.
	Outputs json.RawMessage `json:"outputs,omitempty"`
}

// SubflowConfig is the Config shape of a subflow node (its TypeID is
// registry.SubflowTypeID, "subflow"): a node that stands in for a nested DAG/Steps
// template a parent task references. Instead of carrying the nested template
// verbatim as a raw read-only blob, it holds the recursively-decompiled inner
// graph so every nested node is editable, plus the nested template's verbatim
// "shell" so its I/O contract and template-level knobs round-trip untouched.
//
// Like CatalogRefConfig it lives in Node.Config (no new Node field). Parent-level
// arguments and data edges are handled exactly as for a raw node: literal
// arguments ride on Node.Arguments and wired inputs/outputs are recovered as
// top-level edges, the subflow is opaque at its own boundary.
type SubflowConfig struct {
	// Shell is the nested template with its dag/steps body stripped (name, inputs,
	// outputs and every template-level knob preserved), marshaled as a wfv1.Template.
	// On compile the DAG body synthesized from Nodes/Edges is re-attached to it, so
	// nothing outside the task graph can be lost.
	Shell json.RawMessage `json:"shell"`
	// Kind records the original template shape, "dag" or "steps". Informational (the
	// compiler always re-emits a DAG, mirroring the top-level steps->DAG flatten);
	// the UI can surface that the source was a steps template.
	Kind string `json:"kind"`
	// Nodes and Edges are the recursively-decompiled inner subgraph, the same shape
	// as a top-level graph, that reconstructs the nested template's body.
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
}

// WorkflowTemplateRefConfig is the Config shape of a workflow-template-ref node
// (its TypeID is registry.WorkflowTemplateRefTypeID, "workflow-template-ref"): the
// single display node a workflow whose spec is just a spec.workflowTemplateRef
// decompiles to. Name is the referenced WorkflowTemplate (or, when ClusterScope,
// ClusterWorkflowTemplate) the workflow invokes; Entrypoint mirrors spec.entrypoint
// when the caller overrides it; Parameters mirrors spec.arguments.parameters passed
// to the referenced template. Every field is a projection for the canvas, the
// authoritative copies live in Settings.WorkflowTemplateRef (name/clusterScope),
// Workflow.Entrypoint and Workflow.Params respectively, which is what round-trips.
// The compiler drops this node before graph processing (the ref is emitted from
// settings), so nothing here is read back on compile.
type WorkflowTemplateRefConfig struct {
	Name         string  `json:"name"`
	ClusterScope bool    `json:"clusterScope,omitempty"`
	Entrypoint   string  `json:"entrypoint,omitempty"`
	Parameters   []Param `json:"parameters,omitempty"`
}

// Position is canvas layout only. The compiler ignores it.
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// EdgeKind distinguishes a pure ordering edge from a data-carrying edge.
type EdgeKind string

const (
	// EdgeControl is a run-after handle: it creates an Argo dependency and
	// nothing else ("notify after apply, consuming nothing").
	EdgeControl EdgeKind = "control"
	// EdgeData connects two typed ports: it creates a dependency AND binds the
	// producer's output into the consumer's arguments.
	EdgeData EdgeKind = "data"
)

// Edge connects two node ports.
type Edge struct {
	ID   string   `json:"id"`
	Kind EdgeKind `json:"kind"`
	From Endpoint `json:"from"`
	To   Endpoint `json:"to"`
}

// Endpoint names a port on a node.
type Endpoint struct {
	NodeID string `json:"nodeId"`
	Port   string `json:"port"`
}

// StepTypesAnnotation maps each typed leaf template to its step type, since a leaf template name does not say which step type it came from.
const StepTypesAnnotation = "dagweave/step-types"
