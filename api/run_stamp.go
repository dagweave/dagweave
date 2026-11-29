// The run stamp: annotations and labels under dagweave.com/ that say who or
// what started a run, written onto the Workflow at dispatch. No caller can set
// or override them. The compiler strips the prefix from every manifest, the
// run endpoint refuses it in a caller's annotations, and the connector refuses
// any it was not sent beside the manifest. That is what lets an admission
// policy on the user's cluster trust dagweave.com/triggered-by.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/store"
)

// The keys of the run stamp. Users read them in the cluster admission-policy docs.
const (
	stampTriggeredBy      = compiler.ReservedMetadataPrefix + "triggered-by"
	stampTriggeredByKind  = compiler.ReservedMetadataPrefix + "triggered-by-kind"
	stampTriggeredByID    = compiler.ReservedMetadataPrefix + "triggered-by-id"
	stampTriggeredByEmail = compiler.ReservedMetadataPrefix + "triggered-by-email"
	stampImpersonatedBy   = compiler.ReservedMetadataPrefix + "impersonated-by"
	stampTriggerType      = compiler.ReservedMetadataPrefix + "trigger-type"
	stampTriggerID        = compiler.ReservedMetadataPrefix + "trigger-id"
	stampRunID            = compiler.ReservedMetadataPrefix + "run-id"
	stampTeam             = compiler.ReservedMetadataPrefix + "team"
)

// The principal kinds dagweave can name. Team tokens and OIDC identities join
// this list as they arrive; the stamp format does not change for them.
const (
	principalUser     = "user"
	principalAPIToken = "api-token"
	principalTrigger  = "trigger"
	principalSystem   = "system"
)

// runPrincipal is who or what started a run, stored on the row as TriggeredBy.
// Name is what triggered-by shows: an email, a token's name, a trigger id.
// Email is the person behind a token, when there is one.
type runPrincipal struct {
	Kind           string `json:"kind"`
	ID             string `json:"id,omitempty"`
	Name           string `json:"name,omitempty"`
	Email          string `json:"email,omitempty"`
	ImpersonatedBy string `json:"impersonatedBy,omitempty"`
}

// principalOf is the caller behind a request. A token beats the user it acts
// for, because the token is what a service holds and what a policy names.
func principalOf(r *http.Request) *runPrincipal {
	u, hasUser := userFromContext(r.Context())
	if t, ok := apiTokenFromContext(r.Context()); ok {
		return &runPrincipal{Kind: principalAPIToken, ID: t.ID, Name: t.Name, Email: u.Email}
	}
	if !hasUser {
		return nil
	}
	p := &runPrincipal{Kind: principalUser, ID: u.ID, Name: u.Email, Email: u.Email}
	if imp, ok := impersonationFromContext(r.Context()); ok {
		p.ImpersonatedBy = imp.realAdminEmail
	}
	return p
}

// fallbackPrincipal is the principal of a dispatch no request stands behind.
func fallbackPrincipal(actorID, triggerID string) runPrincipal {
	switch {
	case actorID != "":
		return runPrincipal{Kind: principalUser, ID: actorID, Name: actorID}
	case triggerID != "":
		return runPrincipal{Kind: principalTrigger, ID: triggerID, Name: triggerID}
	}
	return runPrincipal{Kind: principalSystem}
}

// decodePrincipal reads the row's TriggeredBy; a row from before the column
// existed gets the principal its actor and trigger imply.
func decodePrincipal(run store.Run) runPrincipal {
	var p runPrincipal
	if len(run.TriggeredBy) > 0 && json.Unmarshal(run.TriggeredBy, &p) == nil && p.Kind != "" {
		return p
	}
	return fallbackPrincipal(run.ActorID, run.TriggerID)
}

// runTriggerType is the stamp's trigger-type: the run's source, except that a
// manual run started with a token instead of a session is "api".
func runTriggerType(run store.Run, p runPrincipal) string {
	if run.Source == "manual" && p.Kind == principalAPIToken {
		return "api"
	}
	return run.Source
}

// runStamp is the annotations and labels that go onto a run's Workflow. Labels
// carry only what is short and selectable, and only when the value is a legal
// label value; the annotations carry everything.
func runStamp(run store.Run) (annotations, labels map[string]string) {
	p := decodePrincipal(run)
	name := p.Name
	if name == "" {
		name = p.ID
	}
	triggeredBy := p.Kind
	if name != "" {
		triggeredBy += ":" + name
	}
	annotations = map[string]string{
		stampTriggeredBy:     triggeredBy,
		stampTriggeredByKind: p.Kind,
		stampTriggerType:     runTriggerType(run, p),
		stampRunID:           run.ID,
		stampTeam:            run.OwnerID,
	}
	for k, v := range map[string]string{
		stampTriggeredByID:    p.ID,
		stampTriggeredByEmail: p.Email,
		stampImpersonatedBy:   p.ImpersonatedBy,
		stampTriggerID:        run.TriggerID,
	} {
		if v != "" {
			annotations[k] = v
		}
	}
	labels = map[string]string{}
	for _, k := range []string{stampRunID, stampTeam, stampTriggerType, stampTriggeredByKind} {
		if v := annotations[k]; v != "" && len(validation.IsValidLabelValue(v)) == 0 {
			labels[k] = v
		}
	}
	return annotations, labels
}

// Limits on a caller's own annotations. Kubernetes allows far more; these keep
// a run row and a Workflow object from becoming somebody's key-value store.
const (
	maxRunAnnotations          = 20
	maxRunAnnotationValueBytes = 1024
)

// Key domains a caller may not annotate a run under: dagweave's own, and the
// ones Kubernetes and Argo read meaning into.
var refusedAnnotationDomains = []string{"dagweave.com", "dagweave.io", "kubernetes.io", "k8s.io", "argoproj.io"}

// checkRunAnnotations refuses a caller's annotations that are malformed, over
// the limits, or in a domain the caller does not own. A refusal names the key.
func checkRunAnnotations(in map[string]string) error {
	if len(in) > maxRunAnnotations {
		return fmt.Errorf("at most %d annotations per run", maxRunAnnotations)
	}
	for k, v := range in {
		if errs := validation.IsQualifiedName(k); len(errs) > 0 {
			return fmt.Errorf("annotation %q is not a valid Kubernetes annotation key: %s", k, strings.Join(errs, "; "))
		}
		if len(v) > maxRunAnnotationValueBytes {
			return fmt.Errorf("annotation %q is longer than %d bytes", k, maxRunAnnotationValueBytes)
		}
		if domain, _, ok := strings.Cut(k, "/"); ok {
			for _, refused := range refusedAnnotationDomains {
				if domain == refused || strings.HasSuffix(domain, "."+refused) {
					return fmt.Errorf("annotation %q is under %s/, which only dagweave or the cluster may set", k, refused)
				}
			}
		}
	}
	return nil
}

// errNotAWorkflow is a manifest the stamp has no metadata to write onto.
var errNotAWorkflow = errors.New("run manifest has no metadata to stamp")

// stampRunManifest writes the caller's annotations and then the stamp onto the
// manifest's own metadata, the stamp last so it wins. The connector writes the
// same stamp again; it is in the manifest too so a connector older than the
// stamp still puts it on the Workflow.
func stampRunManifest(manifest []byte, stampAnnotations, stampLabels, callerAnnotations map[string]string) ([]byte, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		return nil, err
	}
	meta, ok := doc["metadata"].(map[string]any)
	if !ok {
		return nil, errNotAWorkflow
	}
	annotations, _ := meta["annotations"].(map[string]any)
	if annotations == nil {
		annotations = map[string]any{}
	}
	for _, m := range []map[string]string{callerAnnotations, stampAnnotations} {
		for k, v := range m {
			annotations[k] = v
		}
	}
	meta["annotations"] = annotations
	if len(stampLabels) > 0 {
		labels, _ := meta["labels"].(map[string]any)
		if labels == nil {
			labels = map[string]any{}
		}
		for k, v := range stampLabels {
			labels[k] = v
		}
		meta["labels"] = labels
	}
	return yaml.Marshal(doc)
}

// runAnnotationsOf decodes the caller's annotations off the row.
func runAnnotationsOf(run store.Run) map[string]string {
	var m map[string]string
	if len(run.Annotations) > 0 {
		_ = json.Unmarshal(run.Annotations, &m)
	}
	return m
}

// runMetadataView is every annotation the run's Workflow carries from dagweave,
// the caller's and the stamp's, for the run detail. Keys sorted by the encoder.
func runMetadataView(run store.Run) map[string]string {
	if run.Adopted {
		return nil
	}
	stamp, _ := runStamp(run)
	out := runAnnotationsOf(run)
	if out == nil {
		out = map[string]string{}
	}
	for k, v := range stamp {
		out[k] = v
	}
	return out
}
