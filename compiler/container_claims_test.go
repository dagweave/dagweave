// A pod claim reserves a device; only container.resources.claims hands it over.

package compiler

import (
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"
)

// containerClaimNames reads back the names the compiled leaf's container asks for.
func containerClaimNames(t *testing.T, out []byte) []string {
	t.Helper()
	var wf wfv1.Workflow
	if err := yaml.Unmarshal(out, &wf); err != nil {
		t.Fatalf("parse compiled YAML: %v", err)
	}
	for _, tmpl := range wf.Spec.Templates {
		if tmpl.Container == nil {
			continue
		}
		var names []string
		for _, c := range tmpl.Container.Resources.Claims {
			names = append(names, c.Name)
		}
		return names
	}
	t.Fatalf("no container template in:\n%s", out)
	return nil
}

const containerClaimsIR = `{
  "workflowId": "w-cc",
  "name": "cc",
  "settings": {
    "resourceClaims": [
      { "name": "accelerator", "resourceClaimTemplateName": "example-device-claim-template" }
    ]
  },
  "nodes": [
    {
      "id": "run",
      "typeId": "run-container",
      "config": { "image": "busybox:1.36" },
      "advanced": { "containerClaims": ["accelerator"] },
      "position": { "x": 0, "y": 0 }
    }
  ],
  "edges": []
}`

func TestAuthoredContainerClaimsReachTheContainer(t *testing.T) {
	out, err := Compile([]byte(containerClaimsIR))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	got := containerClaimNames(t, out)
	if len(got) != 1 || got[0] != "accelerator" {
		t.Errorf("container claims = %v, want [accelerator]; the pod reserves the device and runs without it:\n%s", got, out)
	}
}

// The container-level list is what hands the device over, so it has to survive a
// node that also sets CPU/memory, where the compiler replaces the whole resources struct.
func TestContainerClaimsSurviveAResourcesBlock(t *testing.T) {
	withCPU := strings.Replace(
		containerClaimsIR,
		`"advanced": { "containerClaims": ["accelerator"] }`,
		`"advanced": { "containerClaims": ["accelerator"], "resources": { "cpuRequest": "250m" } }`,
		1,
	)
	out, err := Compile([]byte(withCPU))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if got := containerClaimNames(t, out); len(got) != 1 || got[0] != "accelerator" {
		t.Errorf("setting CPU wiped the container's claim, so the device is reserved and unused:\n%s", out)
	}
	if !strings.Contains(string(out), "cpu: 250m") {
		t.Errorf("the CPU request never reached the YAML:\n%s", out)
	}
}

// Advanced is template-scoped in Argo, so two steps asking for different devices
// must not share an emitted template and one of them get the wrong one.
func TestContainerClaimsVaryTemplateName(t *testing.T) {
	two := strings.Replace(
		containerClaimsIR,
		`"advanced": { "containerClaims": ["accelerator"] },
      "position": { "x": 0, "y": 0 }
    }`,
		`"advanced": { "containerClaims": ["accelerator"] },
      "position": { "x": 0, "y": 0 }
    },
    {
      "id": "run2",
      "typeId": "run-container",
      "config": { "image": "busybox:1.36" },
      "advanced": { "containerClaims": ["other"] },
      "position": { "x": 0, "y": 200 }
    }`,
		1,
	)
	two = strings.Replace(two,
		`{ "name": "accelerator", "resourceClaimTemplateName": "example-device-claim-template" }`,
		`{ "name": "accelerator", "resourceClaimTemplateName": "example-device-claim-template" },
      { "name": "other", "resourceClaimTemplateName": "other-device-claim-template" }`,
		1)
	out, err := Compile([]byte(two))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if n := strings.Count(string(out), "claims:"); n != 2 {
		t.Errorf("want a template each, got %d container claim blocks:\n%s", n, out)
	}
}

// A nameless entry is one Kubernetes rejects the pod for, so it never gets as far
// as the YAML.
func TestBlankContainerClaimIsRejected(t *testing.T) {
	blank := strings.Replace(
		containerClaimsIR,
		`"containerClaims": ["accelerator"]`,
		`"containerClaims": [""]`,
		1,
	)
	if _, err := Compile([]byte(blank)); err == nil {
		t.Error("a blank claim name compiled, so a pod Kubernetes rejects can be authored")
	}
}
