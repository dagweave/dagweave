package compiler

import (
	"encoding/json"
	"strings"
	"testing"
)

func advancedIR(t *testing.T, field, value string) []byte {
	t.Helper()
	quoted, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(`{
	  "workflowId": "w-yc",
	  "name": "yc",
	  "nodes": [
	    {
	      "id": "run",
	      "typeId": "run-container",
	      "config": { "image": "busybox:1.36" },
	      "advanced": { "` + field + `": ` + string(quoted) + ` },
	      "position": { "x": 0, "y": 0 }
	    }
	  ],
	  "edges": []
	}`)
}

func settingsIR(t *testing.T, field, value string) []byte {
	t.Helper()
	quoted, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(`{
	  "workflowId": "w-yc",
	  "name": "yc",
	  "nodes": [
	    {
	      "id": "run",
	      "typeId": "run-container",
	      "config": { "image": "busybox:1.36" },
	      "position": { "x": 0, "y": 0 }
	    }
	  ],
	  "edges": [],
	  "settings": { "` + field + `": ` + string(quoted) + ` }
	}`)
}

// Every free-text YAML control, with one value per loss path.
var yamlControlCases = []struct {
	name     string
	build    func(*testing.T, string, string) []byte
	field    string
	label    string
	unparsed string
	wrong    string
	witness  string
}{
	{"advanced sidecars", advancedIR, "sidecars", "advanced sidecars",
		"- name: [oops\n", "- nmae: log\n  image: busybox\n", "nmae"},
	{"advanced initContainers", advancedIR, "initContainers", "advanced initContainers",
		"- name: [oops\n", "- nmae: init\n  image: busybox\n", "nmae"},
	{"advanced tolerations", advancedIR, "tolerations", "advanced tolerations",
		"- key: [oops\n", "- key: gpu\n  effet: NoSchedule\n", "effet"},
	{"advanced affinity", advancedIR, "affinity", "advanced affinity",
		"nodeAffinity: [oops\n", "nodeAffinities: {}\n", "nodeAffinities"},
	{"advanced securityContext", advancedIR, "securityContext", "advanced securityContext",
		"fsGroup: [oops\n", "privileged: true\nreadOnlyRootFilesystem: true\n", "privileged"},
	{"advanced metrics", advancedIR, "metrics", "advanced metrics",
		"prometheus: [oops\n", "promethues: []\n", "promethues"},
	{"settings dagMetrics", settingsIR, "dagMetrics", "settings dagMetrics",
		"prometheus: [oops\n", "promethues: []\n", "promethues"},
	{"settings synchronization", settingsIR, "synchronization", "settings synchronization",
		"semaphores: [oops\n", "semaphore: {}\n", "semaphore"},
	{"settings templateDefaults", settingsIR, "templateDefaults", "settings templateDefaults",
		"retryStrategy: [oops\n", "retrySrategy: {}\n", "retrySrategy"},
	{"settings metrics", settingsIR, "metrics", "settings metrics",
		"prometheus: [oops\n", "promethues: []\n", "promethues"},
}

// Loss path one: it never parsed, so the old code skipped the branch and said nothing.
func TestYAMLControlRejectsUnparseable(t *testing.T) {
	for _, tc := range yamlControlCases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Compile(tc.build(t, tc.field, tc.unparsed))
			if err == nil {
				t.Fatalf("unparseable %s compiled cleanly and emitted:\n%s", tc.field, out)
			}
			if !strings.Contains(err.Error(), tc.label) {
				t.Errorf("error %q does not name the control %q", err, tc.label)
			}
		})
	}
}

// Loss path two: it parsed, the keys missed the type, and prune deleted what came back.
func TestYAMLControlRejectsWrongShape(t *testing.T) {
	for _, tc := range yamlControlCases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Compile(tc.build(t, tc.field, tc.wrong))
			if err == nil {
				t.Fatalf("wrong-shaped %s compiled cleanly and emitted:\n%s", tc.field, out)
			}
			if !strings.Contains(err.Error(), tc.label) {
				t.Errorf("error %q does not name the control %q", err, tc.label)
			}
			if !strings.Contains(err.Error(), tc.witness) {
				t.Errorf("error %q does not name the key %q that missed", err, tc.witness)
			}
		})
	}
}

// A shape the target type understands still reaches the manifest.
func TestYAMLControlAcceptsRightShape(t *testing.T) {
	out, err := Compile(advancedIR(t, "tolerations", "- key: gpu\n  effect: NoSchedule\n"))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if !strings.Contains(string(out), "effect: NoSchedule") {
		t.Errorf("valid tolerations never reached the manifest:\n%s", out)
	}
}

// The rejection is new behaviour for workflows saved before the strict decode, so the error has to say the value was being thrown away all along.
func TestYAMLControlErrorExplainsTheSilentDrop(t *testing.T) {
	_, err := Compile(advancedIR(t, "metrics", "promethues: []\n"))
	if err == nil {
		t.Fatal("wrong-shaped metrics compiled cleanly")
	}
	if !strings.Contains(err.Error(), "used to discard a value it could not read") {
		t.Errorf("error %q does not say the value was previously dropped", err)
	}
}
