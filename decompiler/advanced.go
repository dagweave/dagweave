package decompiler

import (
	"bytes"
	"encoding/json"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	apiv1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/ir"
)

// advancedFromTemplate reverses compiler.applyTemplateAdvanced: it recovers a
// node's optional Advanced block from an imported Argo template, so Advanced
// settings round-trip through import. It returns nil when nothing Advanced is
// present, leaving plain templates with no Advanced block (unchanged).
//
// base is the template the node's blueprint emits for the reconstructed config,
// with NO Advanced applied. It is the reference for telling an Advanced-derived
// value apart from the blueprint's own template body: the forward mapping only
// ever appends container env on top of the body, so the recovered Advanced env is
// the suffix beyond base's env. Every other Advanced field is one no blueprint
// body sets, so its presence on the template (and absence from base) means it
// came from Advanced. Fields base already carries are left out, a wrong Advanced
// is worse than none.
func advancedFromTemplate(tmpl, base wfv1.Template) *ir.NodeAdvanced {
	a := &ir.NodeAdvanced{}

	ctr := templateContainer(&tmpl)
	baseCtr := templateContainer(&base)
	if ctr != nil {
		a.Resources = advancedResources(ctr.Resources)
		a.ContainerClaims = advancedContainerClaims(baseCtr, ctr)
		a.Env = advancedEnv(baseCtr, ctr)
		a.EnvFrom = advancedEnvFrom(baseCtr, ctr)
		a.VolumeMounts = advancedVolumeMounts(baseCtr, ctr)
		if ip := string(ctr.ImagePullPolicy); ip != "" && ip != baseImagePullPolicy(baseCtr) {
			a.ImagePullPolicy = ip
		}
	}

	// Template-level knobs. No blueprint body sets any of these, so a value on the
	// template that base lacks came from Advanced.
	if len(tmpl.NodeSelector) > 0 {
		sel := map[string]string{}
		for k, v := range tmpl.NodeSelector {
			if base.NodeSelector[k] != v {
				sel[k] = v
			}
		}
		if len(sel) > 0 {
			a.NodeSelector = sel
		}
	}
	if rs := tmpl.RetryStrategy; rs != nil && base.RetryStrategy == nil {
		if rs.Limit != nil {
			v := rs.Limit.IntValue()
			a.RetryLimit = &v
		}
		a.RetryPolicy = string(rs.RetryPolicy)
		if rs.Backoff != nil {
			a.RetryBackoffDuration = rs.Backoff.Duration
			a.RetryBackoffMaxDuration = rs.Backoff.MaxDuration
			if rs.Backoff.Factor != nil {
				v := rs.Backoff.Factor.IntValue()
				a.RetryBackoffFactor = &v
			}
		}
	}
	if m := tmpl.Memoize; m != nil && base.Memoize == nil {
		a.MemoizeKey = m.Key
		a.MemoizeMaxAge = m.MaxAge
		if m.Cache != nil && m.Cache.ConfigMap != nil {
			a.MemoizeCacheConfigMap = m.Cache.ConfigMap.Name
		}
	}
	if sync := tmpl.Synchronization; sync != nil && base.Synchronization == nil {
		a.Synchronization = synchronizationFromTyped(sync)
	}
	if tmpl.ActiveDeadlineSeconds != nil && base.ActiveDeadlineSeconds == nil {
		v := int64(tmpl.ActiveDeadlineSeconds.IntValue())
		a.ActiveDeadlineSeconds = &v
	}
	if tmpl.Timeout != "" && base.Timeout == "" {
		a.Timeout = tmpl.Timeout
	}
	if tmpl.PendingTimeout != "" && base.PendingTimeout == "" {
		a.PendingTimeout = tmpl.PendingTimeout
	}
	if tmpl.PodSpecPatch != "" && base.PodSpecPatch == "" {
		a.PodSpecPatch = tmpl.PodSpecPatch
	}
	if tmpl.PodResources != nil && base.PodResources == nil {
		a.PodResources = podResourcesFromTyped(tmpl.PodResources)
	}
	if len(tmpl.ResourceClaims) > 0 && len(base.ResourceClaims) == 0 {
		a.ResourceClaims = resourceClaimsFromTyped(tmpl.ResourceClaims)
	}
	if tmpl.Daemon != nil && base.Daemon == nil {
		a.Daemon = tmpl.Daemon
	}
	if len(tmpl.Sidecars) > 0 && len(base.Sidecars) == 0 {
		if b, err := yaml.Marshal(tmpl.Sidecars); err == nil {
			a.Sidecars = string(b)
		}
	}
	if len(tmpl.InitContainers) > 0 && len(base.InitContainers) == 0 {
		if b, err := yaml.Marshal(tmpl.InitContainers); err == nil {
			a.InitContainers = string(b)
		}
	}
	if tmpl.PriorityClassName != "" && base.PriorityClassName == "" {
		a.PriorityClassName = tmpl.PriorityClassName
	}
	if tmpl.SchedulerName != "" && base.SchedulerName == "" {
		a.SchedulerName = tmpl.SchedulerName
	}
	if len(tmpl.Tolerations) > 0 && len(base.Tolerations) == 0 {
		if b, err := yaml.Marshal(tmpl.Tolerations); err == nil {
			a.Tolerations = string(b)
		}
	}
	if tmpl.Affinity != nil && base.Affinity == nil {
		if b, err := yaml.Marshal(tmpl.Affinity); err == nil {
			a.Affinity = string(b)
		}
	}
	if tmpl.ServiceAccountName != "" && base.ServiceAccountName == "" {
		a.ServiceAccountName = tmpl.ServiceAccountName
	}
	if tmpl.SecurityContext != nil && base.SecurityContext == nil {
		if b, err := yaml.Marshal(tmpl.SecurityContext); err == nil {
			a.SecurityContext = string(b)
		}
	}
	if tmpl.Metrics != nil && base.Metrics == nil {
		if b, err := yaml.Marshal(tmpl.Metrics); err == nil {
			a.Metrics = string(b)
		}
	}
	m := tmpl.Metadata
	if len(m.Labels) > 0 || len(m.Annotations) > 0 {
		a.PodMetadata = &ir.PodMeta{Labels: m.Labels, Annotations: m.Annotations}
	}

	if isEmptyAdvanced(a) {
		return nil
	}
	return a
}

// withoutClaimedArgo41 returns tmpl with the Argo 4.1 template keys cleared that
// the recovered Advanced block will write back on compile. The faithfulness gate
// compares against a blueprint body with no Advanced applied, so without this a
// field that round-trips perfectly still reads as a mismatch and forces the leaf
// to stay a read-only passthrough. Only keys a really claimed are cleared: an
// unclaimed one (a budget ir.Resources cannot hold) is still a real difference.
func withoutClaimedArgo41(tmpl wfv1.Template, a *ir.NodeAdvanced) wfv1.Template {
	if a == nil {
		return tmpl
	}
	if a.PendingTimeout != "" {
		tmpl.PendingTimeout = ""
	}
	if a.PodResources != nil {
		tmpl.PodResources = nil
	}
	if len(a.ResourceClaims) > 0 {
		tmpl.ResourceClaims = nil
	}
	return tmpl
}

// templateContainer resolves the pod container the compiler's container-level
// knobs land on: the plain container or, failing that, the script's container.
// Mirrors applyTemplateAdvanced's resolution exactly.
func templateContainer(t *wfv1.Template) *apiv1.Container {
	switch {
	case t.Container != nil:
		return t.Container
	case t.Script != nil:
		return &t.Script.Container
	}
	return nil
}

func baseImagePullPolicy(baseCtr *apiv1.Container) string {
	if baseCtr == nil {
		return ""
	}
	return string(baseCtr.ImagePullPolicy)
}

// advancedResources reverses buildResources: it reads the container's CPU/memory
// requests and limits back into ir.Resources as quantity strings. No blueprint
// body sets container resources, so any that are present came from Advanced.
// Returns nil when none are set.
func advancedResources(rr apiv1.ResourceRequirements) *ir.Resources {
	r := &ir.Resources{}
	if q, ok := rr.Requests[apiv1.ResourceCPU]; ok {
		r.CPURequest = q.String()
	}
	if q, ok := rr.Requests[apiv1.ResourceMemory]; ok {
		r.MemoryRequest = q.String()
	}
	if q, ok := rr.Limits[apiv1.ResourceCPU]; ok {
		r.CPULimit = q.String()
	}
	if q, ok := rr.Limits[apiv1.ResourceMemory]; ok {
		r.MemoryLimit = q.String()
	}
	if *r == (ir.Resources{}) {
		return nil
	}
	return r
}

// advancedContainerClaims reverses buildContainerClaims: the names the container
// asks its pod's devices for. Claims the blueprint body already carries verbatim
// are left out, or the same name would be held twice and detaching the device on
// the canvas would look like it did nothing. A claim narrowed to one request keeps
// its name and loses the narrowing, because ir holds names only. Dropping the name
// too would leave the pod claim reserved but unused.
func advancedContainerClaims(baseCtr, ctr *apiv1.Container) []string {
	inBase := map[string]bool{}
	if baseCtr != nil {
		for _, c := range baseCtr.Resources.Claims {
			inBase[c.Name] = true
		}
	}
	var out []string
	for _, c := range ctr.Resources.Claims {
		if c.Name == "" || inBase[c.Name] {
			continue
		}
		out = append(out, c.Name)
	}
	return out
}

// podResourcesFromTyped maps a pod-level budget onto the IR, or returns nil when
// ir.Resources cannot hold it exactly: a GPU or ephemeral-storage entry, or a
// resource claim, has nowhere to go and modelling half of it would drop the rest.
// Callers treat nil as "not modelled" and leave the key to the extras rescue.
func podResourcesFromTyped(rr *apiv1.ResourceRequirements) *ir.Resources {
	if rr == nil || len(rr.Claims) > 0 {
		return nil
	}
	for _, list := range []apiv1.ResourceList{rr.Requests, rr.Limits} {
		for name := range list {
			if name != apiv1.ResourceCPU && name != apiv1.ResourceMemory {
				return nil
			}
		}
	}
	return advancedResources(*rr)
}

// resourceClaimsFromTyped maps a pod's declared devices onto the IR, or returns
// nil when ir.ResourceClaim cannot hold them exactly: it keeps the two references
// as plain strings, so an entry that writes one as the empty string would come
// back out as an absent key. Callers treat nil as "not modelled" and leave the
// whole list to the extras rescue.
func resourceClaimsFromTyped(claims []apiv1.PodResourceClaim) []ir.ResourceClaim {
	var out []ir.ResourceClaim
	for _, c := range claims {
		if c.Name == "" {
			return nil
		}
		rc := ir.ResourceClaim{Name: c.Name}
		if c.ResourceClaimName != nil {
			if *c.ResourceClaimName == "" {
				return nil
			}
			rc.ResourceClaimName = *c.ResourceClaimName
		}
		if c.ResourceClaimTemplateName != nil {
			if *c.ResourceClaimTemplateName == "" {
				return nil
			}
			rc.ResourceClaimTemplateName = *c.ResourceClaimTemplateName
		}
		out = append(out, rc)
	}
	return out
}

// synchronizationFromTyped reverses buildSynchronization: the lock a template
// takes for the length of its own step. It mirrors the settings read one level up,
// including the rebuild-and-compare, so a block those two controls cannot reproduce
// exactly is claimed by neither. A second entry of either kind, a namespace or the
// database form leaves the leaf a passthrough carrying the key verbatim.
func synchronizationFromTyped(sync *wfv1.Synchronization) *ir.Synchronization {
	out := &ir.Synchronization{}
	if ref := firstSemaphore(sync); ref != nil && ref.ConfigMapKeyRef != nil {
		out.Semaphore = &ir.Semaphore{
			ConfigMap: ref.ConfigMapKeyRef.Name,
			Key:       ref.ConfigMapKeyRef.Key,
		}
	}
	if m := firstMutex(sync); m != nil && m.Name != "" {
		out.Mutex = &ir.Mutex{Name: m.Name}
	}
	if out.Semaphore == nil && out.Mutex == nil {
		return nil
	}
	var rebuilt wfv1.Synchronization
	if out.Semaphore != nil {
		rebuilt.Semaphores = []*wfv1.SemaphoreRef{{
			ConfigMapKeyRef: &apiv1.ConfigMapKeySelector{
				LocalObjectReference: apiv1.LocalObjectReference{Name: out.Semaphore.ConfigMap},
				Key:                  out.Semaphore.Key,
			},
		}}
	}
	if out.Mutex != nil {
		rebuilt.Mutexes = []*wfv1.Mutex{{Name: out.Mutex.Name}}
	}
	got, err := json.Marshal(sync)
	if err != nil {
		return nil
	}
	want, err := json.Marshal(&rebuilt)
	if err != nil || !bytes.Equal(got, want) {
		return nil
	}
	return out
}

// advancedEnv recovers the literal env vars Advanced appended on top of the
// blueprint body. The forward mapping appends, so Advanced env is the suffix of
// the container env beyond what base already carries. Entries sourced from a
// Secret/ConfigMap (ValueFrom) can't be a literal name/value pair, so they are
// skipped rather than misrepresented.
func advancedEnv(baseCtr, ctr *apiv1.Container) []ir.EnvVar {
	baseN := 0
	if baseCtr != nil {
		baseN = len(baseCtr.Env)
	}
	if len(ctr.Env) <= baseN {
		return nil
	}
	var out []ir.EnvVar
	for _, e := range ctr.Env[baseN:] {
		if e.ValueFrom != nil {
			continue
		}
		out = append(out, ir.EnvVar{Name: e.Name, Value: e.Value})
	}
	return out
}

// advancedEnvFrom recovers the envFrom sources Advanced appended, as the suffix
// beyond base (no blueprint body sets envFrom, so base is empty in practice).
func advancedEnvFrom(baseCtr, ctr *apiv1.Container) []ir.EnvFromRef {
	baseN := 0
	if baseCtr != nil {
		baseN = len(baseCtr.EnvFrom)
	}
	if len(ctr.EnvFrom) <= baseN {
		return nil
	}
	var out []ir.EnvFromRef
	for _, ef := range ctr.EnvFrom[baseN:] {
		ref := ir.EnvFromRef{Prefix: ef.Prefix}
		if ef.ConfigMapRef != nil {
			ref.ConfigMap = ef.ConfigMapRef.Name
		}
		if ef.SecretRef != nil {
			ref.Secret = ef.SecretRef.Name
		}
		out = append(out, ref)
	}
	return out
}

// advancedVolumeMounts recovers the volume mounts Advanced appended on top of the
// blueprint body, as the suffix of the container's mounts beyond what base
// carries (no blueprint body sets volumeMounts, so base is empty in practice).
func advancedVolumeMounts(baseCtr, ctr *apiv1.Container) []ir.VolumeMount {
	baseN := 0
	if baseCtr != nil {
		baseN = len(baseCtr.VolumeMounts)
	}
	if len(ctr.VolumeMounts) <= baseN {
		return nil
	}
	var out []ir.VolumeMount
	for _, m := range ctr.VolumeMounts[baseN:] {
		out = append(out, ir.VolumeMount{
			Name:      m.Name,
			MountPath: m.MountPath,
			SubPath:   m.SubPath,
			ReadOnly:  m.ReadOnly,
		})
	}
	return out
}

func isEmptyAdvanced(a *ir.NodeAdvanced) bool {
	return a.Resources == nil && a.PodResources == nil && len(a.ResourceClaims) == 0 &&
		len(a.ContainerClaims) == 0 &&
		len(a.NodeSelector) == 0 && len(a.Env) == 0 &&
		len(a.EnvFrom) == 0 && a.RetryLimit == nil && a.RetryPolicy == "" &&
		a.RetryBackoffDuration == "" && a.RetryBackoffFactor == nil &&
		a.RetryBackoffMaxDuration == "" && a.MemoizeKey == "" &&
		a.MemoizeMaxAge == "" && a.MemoizeCacheConfigMap == "" &&
		a.Synchronization == nil && a.ActiveDeadlineSeconds == nil &&
		a.Timeout == "" && a.PendingTimeout == "" && a.ImagePullPolicy == "" && a.PodSpecPatch == "" &&
		len(a.VolumeMounts) == 0 && a.Daemon == nil &&
		a.Sidecars == "" && a.InitContainers == "" &&
		a.PriorityClassName == "" && a.SchedulerName == "" &&
		a.Tolerations == "" && a.Affinity == "" &&
		a.ServiceAccountName == "" && a.SecurityContext == "" && a.Metrics == "" &&
		a.PodMetadata == nil
}
