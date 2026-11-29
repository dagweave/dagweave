package ir

import "testing"

func TestValidate(t *testing.T) {
	valid := `{
		"workflowId": "wf-1",
		"name": "demo",
		"nodes": [
			{"id": "a", "typeId": "git-checkout", "config": {}, "position": {"x": 0, "y": 0}}
		],
		"edges": []
	}`
	if err := Validate([]byte(valid)); err != nil {
		t.Fatalf("valid IR rejected: %v", err)
	}

	// An unsaved workflow has no workflowId yet, it must still compile.
	unsaved := `{"name":"demo","nodes":[],"edges":[]}`
	if err := Validate([]byte(unsaved)); err != nil {
		t.Fatalf("unsaved IR (no workflowId) rejected: %v", err)
	}

	// The UI-only entry-trigger hint (dyb.6) must validate; the compiler decodes
	// past it (no Go field) so it never affects the manifest.
	withTrigger := `{"name":"demo","nodes":[],"edges":[],
		"trigger":{"kind":"manual","position":{"x":-280,"y":40}}}`
	if err := Validate([]byte(withTrigger)); err != nil {
		t.Fatalf("IR with a trigger hint rejected: %v", err)
	}
	badTrigger := `{"name":"demo","nodes":[],"edges":[],"trigger":{"kind":"bogus","position":{"x":0,"y":0}}}`
	if err := Validate([]byte(badTrigger)); err == nil {
		t.Error("trigger with an invalid kind should be rejected")
	}

	// Move to folder puts this in the document, and Parse validates before it decodes, so a schema without it stops a filed workflow compiling.
	withFolder := `{"name":"demo","nodes":[],"edges":[],"folder":"pipelines"}`
	if err := Validate([]byte(withFolder)); err != nil {
		t.Fatalf("IR carrying a folder rejected: %v", err)
	}

	cases := map[string]string{
		"missing name":     `{"workflowId":"w","nodes":[],"edges":[]}`,
		"bad edge kind":    `{"workflowId":"w","name":"n","nodes":[],"edges":[{"id":"e","kind":"wat","from":{"nodeId":"a","port":"o"},"to":{"nodeId":"b","port":"i"}}]}`,
		"unknown property": `{"workflowId":"w","name":"n","nodes":[],"edges":[],"junk":1}`,
	}
	for name, bad := range cases {
		if err := Validate([]byte(bad)); err == nil {
			t.Errorf("%s: expected rejection, got nil", name)
		}
	}
}
