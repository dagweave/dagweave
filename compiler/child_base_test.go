package compiler

import "testing"

func TestChildBaseStripsEveryHash(t *testing.T) {
	for name, want := range map[string]string{
		"run-container":                                 "run-container",
		"run-container-a1b2c3d4e5f6":                    "run-container",
		"run-container-a1b2c3d4e5f6-0123456789ab":       "run-container",
		"run-container-a1b2c3d4e5f6-0123456789ab-files": "run-container-a1b2c3d4e5f6-0123456789ab-files",
		"run-container-a1b2c3d4e5f":                     "run-container-a1b2c3d4e5f",
	} {
		if got := ChildBase(name); got != want {
			t.Errorf("ChildBase(%q) = %q, want %q", name, got, want)
		}
	}
}
