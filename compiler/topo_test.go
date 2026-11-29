package compiler

import "testing"

func TestSanitizeNameCollapsesSeparators(t *testing.T) {
	cases := map[string]string{
		"CI: build, test, deploy": "ci-build-test-deploy",
		"hello world":             "hello-world",
		"  leading/trailing  ":    "leading-trailing",
		"a---b":                   "a-b",
		":::":                     "workflow",
		"Already-Fine":            "already-fine",
	}
	for in, want := range cases {
		if got := sanitizeName(in); got != want {
			t.Errorf("sanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
}
