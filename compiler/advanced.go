package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	apiv1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/ir"
)

// applyTemplateAdvanced layers a node's optional Advanced block onto its Argo
// template. It mirrors applySettings one level down: container-level knobs land
// on the pod container (tmpl.Container or tmpl.Script.Container, whichever is
// non-nil), template-level knobs on the template itself. A field is applied only
// when it carries a value. Nodes with no pod receive only the template-level
// knobs.
func applyTemplateAdvanced(tmpl *wfv1.Template, a *ir.NodeAdvanced) error {
	if a == nil {
		return nil
	}

	// Container-level: resolve the target container (plain or script).
	var ctr *apiv1.Container
	switch {
	case tmpl.Container != nil:
		ctr = tmpl.Container
	case tmpl.Script != nil:
		ctr = &tmpl.Script.Container
	}
	if ctr != nil {
		if a.Resources != nil {
			res, err := buildResources(a.Resources)
			if err != nil {
				return err
			}
			ctr.Resources = res
		}
		// After the assignment above, which replaces the whole struct.
		if claims := buildContainerClaims(a.ContainerClaims); claims != nil {
			ctr.Resources.Claims = claims
		}
		for _, e := range a.Env {
			ctr.Env = append(ctr.Env, apiv1.EnvVar{Name: e.Name, Value: e.Value})
		}
		for _, ef := range a.EnvFrom {
			src := apiv1.EnvFromSource{Prefix: ef.Prefix}
			if ef.ConfigMap != "" {
				src.ConfigMapRef = &apiv1.ConfigMapEnvSource{
					LocalObjectReference: apiv1.LocalObjectReference{Name: ef.ConfigMap},
				}
			}
			if ef.Secret != "" {
				src.SecretRef = &apiv1.SecretEnvSource{
					LocalObjectReference: apiv1.LocalObjectReference{Name: ef.Secret},
				}
			}
			ctr.EnvFrom = append(ctr.EnvFrom, src)
		}
		if a.ImagePullPolicy != "" {
			ctr.ImagePullPolicy = apiv1.PullPolicy(a.ImagePullPolicy)
		}
		for _, m := range a.VolumeMounts {
			if m.Name == "" {
				continue
			}
			ctr.VolumeMounts = append(ctr.VolumeMounts, apiv1.VolumeMount{
				Name:      m.Name,
				MountPath: m.MountPath,
				SubPath:   m.SubPath,
				ReadOnly:  m.ReadOnly,
			})
		}
	}

	// Template-level.
	if len(a.NodeSelector) > 0 {
		if tmpl.NodeSelector == nil {
			tmpl.NodeSelector = map[string]string{}
		}
		for k, v := range a.NodeSelector {
			tmpl.NodeSelector[k] = v
		}
	}
	if a.RetryLimit != nil || a.RetryPolicy != "" || a.RetryBackoffDuration != "" ||
		a.RetryBackoffFactor != nil || a.RetryBackoffMaxDuration != "" {
		rs := &wfv1.RetryStrategy{}
		if a.RetryLimit != nil {
			limit := intstr.FromInt(*a.RetryLimit)
			rs.Limit = &limit
		}
		if a.RetryPolicy != "" {
			rs.RetryPolicy = wfv1.RetryPolicy(a.RetryPolicy)
		}
		if a.RetryBackoffDuration != "" || a.RetryBackoffFactor != nil || a.RetryBackoffMaxDuration != "" {
			b := &wfv1.Backoff{Duration: a.RetryBackoffDuration, MaxDuration: a.RetryBackoffMaxDuration}
			if a.RetryBackoffFactor != nil {
				f := intstr.FromInt(*a.RetryBackoffFactor)
				b.Factor = &f
			}
			rs.Backoff = b
		}
		tmpl.RetryStrategy = rs
	}
	// Argo rejects a memoize missing either half, so an incomplete pair emits nothing.
	if a.MemoizeKey != "" && a.MemoizeCacheConfigMap != "" {
		tmpl.Memoize = &wfv1.Memoize{
			Key:    a.MemoizeKey,
			MaxAge: a.MemoizeMaxAge,
			Cache: &wfv1.Cache{
				ConfigMap: &apiv1.LocalObjectReference{Name: a.MemoizeCacheConfigMap},
			},
		}
	}
	if sync := buildSynchronization(a.Synchronization); sync != nil {
		tmpl.Synchronization = sync
	}
	if a.ActiveDeadlineSeconds != nil {
		d := intstr.FromInt(int(*a.ActiveDeadlineSeconds))
		tmpl.ActiveDeadlineSeconds = &d
	}
	if a.Timeout != "" {
		tmpl.Timeout = a.Timeout
	}
	if a.PendingTimeout != "" {
		tmpl.PendingTimeout = a.PendingTimeout
	}
	if a.PodSpecPatch != "" {
		tmpl.PodSpecPatch = a.PodSpecPatch
	}
	if a.PodResources != nil {
		res, err := buildResources(a.PodResources)
		if err != nil {
			return err
		}
		tmpl.PodResources = &res
	}
	if claims := buildResourceClaims(a.ResourceClaims); claims != nil {
		tmpl.ResourceClaims = claims
	}
	if a.Daemon != nil {
		tmpl.Daemon = a.Daemon
	}
	if a.Sidecars != "" {
		var sc []wfv1.UserContainer
		if err := parseYAMLControl("advanced sidecars", a.Sidecars, &sc); err != nil {
			return err
		}
		tmpl.Sidecars = sc
	}
	if a.InitContainers != "" {
		var ic []wfv1.UserContainer
		if err := parseYAMLControl("advanced initContainers", a.InitContainers, &ic); err != nil {
			return err
		}
		tmpl.InitContainers = ic
	}
	if a.PriorityClassName != "" {
		tmpl.PriorityClassName = a.PriorityClassName
	}
	if a.SchedulerName != "" {
		tmpl.SchedulerName = a.SchedulerName
	}
	if a.Tolerations != "" {
		var tol []apiv1.Toleration
		if err := parseYAMLControl("advanced tolerations", a.Tolerations, &tol); err != nil {
			return err
		}
		tmpl.Tolerations = tol
	}
	if a.Affinity != "" {
		var aff apiv1.Affinity
		if err := parseYAMLControl("advanced affinity", a.Affinity, &aff); err != nil {
			return err
		}
		tmpl.Affinity = &aff
	}
	if a.ServiceAccountName != "" {
		tmpl.ServiceAccountName = a.ServiceAccountName
	}
	if a.SecurityContext != "" {
		var sc apiv1.PodSecurityContext
		if err := parseYAMLControl("advanced securityContext", a.SecurityContext, &sc); err != nil {
			return err
		}
		tmpl.SecurityContext = &sc
	}
	if a.Metrics != "" {
		var m wfv1.Metrics
		if err := parseYAMLControl("advanced metrics", a.Metrics, &m); err != nil {
			return err
		}
		tmpl.Metrics = &m
	}
	if pm := a.PodMetadata; pm != nil {
		tmpl.Metadata = wfv1.Metadata{Labels: pm.Labels, Annotations: pm.Annotations}
	}
	return nil
}

// buildSynchronization maps a step's lock onto Argo's template.synchronization,
// the same pair applySettings emits one level up and with the same guards: Argo
// wants a configMap and a key for a semaphore and a name for a mutex, so a
// half-filled control emits nothing rather than a block it will reject.
func buildSynchronization(s *ir.Synchronization) *wfv1.Synchronization {
	if s == nil {
		return nil
	}
	out := &wfv1.Synchronization{}
	if s.Semaphore != nil && s.Semaphore.ConfigMap != "" && s.Semaphore.Key != "" {
		out.Semaphores = append(out.Semaphores, &wfv1.SemaphoreRef{
			ConfigMapKeyRef: &apiv1.ConfigMapKeySelector{
				LocalObjectReference: apiv1.LocalObjectReference{Name: s.Semaphore.ConfigMap},
				Key:                  s.Semaphore.Key,
			},
		})
	}
	if s.Mutex != nil && s.Mutex.Name != "" {
		out.Mutexes = append(out.Mutexes, &wfv1.Mutex{Name: s.Mutex.Name})
	}
	if len(out.Semaphores) == 0 && len(out.Mutexes) == 0 {
		return nil
	}
	return out
}

// buildResources maps the IR resource quantities onto a Kubernetes
// ResourceRequirements. Empty quantities are skipped so the maps stay minimal.
// A malformed quantity (e.g. "512MB" instead of "512Mi") returns an error rather
// than panicking: Compile runs inside HTTP handlers with no recover, so a
// resource.MustParse panic here would 500 the whole preview/save/run request
// instead of surfacing the typo as a validation error.
func buildResources(r *ir.Resources) (apiv1.ResourceRequirements, error) {
	req := apiv1.ResourceRequirements{}
	set := func(list *apiv1.ResourceList, name apiv1.ResourceName, raw, field string) error {
		if raw == "" {
			return nil
		}
		q, err := resource.ParseQuantity(raw)
		if err != nil {
			return fmt.Errorf("advanced resources: invalid %s quantity %q: %w", field, raw, err)
		}
		if *list == nil {
			*list = apiv1.ResourceList{}
		}
		(*list)[name] = q
		return nil
	}
	if err := set(&req.Requests, apiv1.ResourceCPU, r.CPURequest, "cpuRequest"); err != nil {
		return req, err
	}
	if err := set(&req.Requests, apiv1.ResourceMemory, r.MemoryRequest, "memoryRequest"); err != nil {
		return req, err
	}
	if err := set(&req.Limits, apiv1.ResourceCPU, r.CPULimit, "cpuLimit"); err != nil {
		return req, err
	}
	if err := set(&req.Limits, apiv1.ResourceMemory, r.MemoryLimit, "memoryLimit"); err != nil {
		return req, err
	}
	return req, nil
}

// buildResourceClaims maps the IR's declared devices onto Kubernetes pod resource
// claims. Argo wants exactly one of the two references per entry, so an empty one
// stays nil rather than being written as the empty string. A nameless row is a
// half-filled edit and is skipped; nil comes back when nothing survives.
func buildResourceClaims(claims []ir.ResourceClaim) []apiv1.PodResourceClaim {
	var out []apiv1.PodResourceClaim
	for _, c := range claims {
		if c.Name == "" {
			continue
		}
		pc := apiv1.PodResourceClaim{Name: c.Name}
		if c.ResourceClaimName != "" {
			name := c.ResourceClaimName
			pc.ResourceClaimName = &name
		}
		if c.ResourceClaimTemplateName != "" {
			name := c.ResourceClaimTemplateName
			pc.ResourceClaimTemplateName = &name
		}
		out = append(out, pc)
	}
	return out
}

// buildContainerClaims names, on the container, the pod claims it should be given.
// Kubernetes hands a device to a container only through this list, so a pod claim
// nobody names here is reserved and unused. An empty row is a half-filled edit and
// is skipped; nil comes back when nothing survives. Request is left unset, which
// means the whole claim.
func buildContainerClaims(names []string) []apiv1.ResourceClaim {
	var out []apiv1.ResourceClaim
	for _, n := range names {
		if n == "" {
			continue
		}
		out = append(out, apiv1.ResourceClaim{Name: n})
	}
	return out
}

// advancedHash content-hashes an Advanced block so a template carrying it gets a
// distinct name. Advanced settings are template-scoped in Argo, so two instances
// of the same node type with different Advanced blocks must not share an emitted
// template. Mirrors the content-hash naming registry/run-container uses for
// config-varying bodies.
func advancedHash(a *ir.NodeAdvanced) string {
	key, _ := json.Marshal(a)
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:])[:12]
}

// Strict: an unknown key means the paste is the wrong shape, not empty.
func parseYAMLControl(label, raw string, out any) error {
	// Imports get here as yaml.Marshal output of this same type, so strict never trips.
	if err := yaml.UnmarshalStrict([]byte(raw), out); err != nil {
		return fmt.Errorf("%s: %w; this control used to discard a value it could not read instead of reporting it, so check the flagged key against the Argo field it sets", label, err)
	}
	return nil
}
