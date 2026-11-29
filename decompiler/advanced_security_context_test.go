// Kubernetes spells securityContext twice: once on the pod and once on a
// container, with different fields. Argo's template.securityContext is the pod
// one (the controller assigns it to pod.spec.securityContext), so a container
// securityContext typed into the Advanced control cannot be applied at all. The
// value round-trips either way, which is why these assert the field the label
// promises rather than that the string survives.

package decompiler

import (
	"encoding/json"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

// advancedSecurityIR is a one-node graph carrying the given advanced securityContext.
func advancedSecurityIR(t *testing.T, sc string) []byte {
	t.Helper()
	quoted, err := json.Marshal(sc)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(`{
	  "workflowId": "w-sc",
	  "name": "sc",
	  "nodes": [
	    {
	      "id": "run",
	      "typeId": "run-container",
	      "config": { "image": "busybox:1.36" },
	      "advanced": { "securityContext": ` + string(quoted) + ` },
	      "position": { "x": 0, "y": 0 }
	    }
	  ],
	  "edges": []
	}`)
}

// podTemplate returns the compiled manifest's single leaf (container) template.
func podTemplate(t *testing.T, out []byte) wfv1.Template {
	t.Helper()
	var w wfv1.Workflow
	if err := yaml.Unmarshal(out, &w); err != nil {
		t.Fatalf("unmarshal compiled output: %v", err)
	}
	for _, tmpl := range w.Spec.Templates {
		if tmpl.Container != nil {
			return tmpl
		}
	}
	t.Fatalf("compiled manifest has no container template:\n%s", out)
	return wfv1.Template{}
}

// TestAdvancedSecurityContextLandsOnThePod pins the promise the label makes.
func TestAdvancedSecurityContextLandsOnThePod(t *testing.T) {
	out, err := compiler.Compile(advancedSecurityIR(t, "fsGroup: 2000\nrunAsUser: 1000\n"))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	tmpl := podTemplate(t, out)
	if tmpl.SecurityContext == nil {
		t.Fatalf("advanced securityContext never reached template.securityContext:\n%s", out)
	}
	if tmpl.SecurityContext.FSGroup == nil || *tmpl.SecurityContext.FSGroup != 2000 {
		t.Errorf("template.securityContext.fsGroup = %v, want 2000:\n%s", tmpl.SecurityContext.FSGroup, out)
	}
	if tmpl.SecurityContext.RunAsUser == nil || *tmpl.SecurityContext.RunAsUser != 1000 {
		t.Errorf("template.securityContext.runAsUser = %v, want 1000:\n%s", tmpl.SecurityContext.RunAsUser, out)
	}
	// The container has a securityContext slot of its own; this control must not use it.
	if tmpl.Container.SecurityContext != nil {
		t.Errorf("advanced securityContext leaked onto the container: %+v:\n%s", tmpl.Container.SecurityContext, out)
	}
}

// Container-only keys in the advanced block fail the compile instead of vanishing.
func TestAdvancedSecurityContextRejectsContainerOnlyKeys(t *testing.T) {
	out, err := compiler.Compile(advancedSecurityIR(t, "privileged: true\nreadOnlyRootFilesystem: true\n"))
	if err == nil {
		t.Fatalf("container-only securityContext keys compiled cleanly and emitted:\n%s", out)
	}
	if !strings.Contains(err.Error(), "advanced securityContext") {
		t.Errorf("error %q does not name the control", err)
	}
	if !strings.Contains(err.Error(), "privileged") {
		t.Errorf("error %q does not name the key that missed", err)
	}
}
