package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/catalog/item"
)

func TestLoadHistoryTakesEachVersionsLastTemplate(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@dagweave.com"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(version, body string) string {
		t.Helper()
		d := filepath.Join(dir, "catalog", "echo")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(d, "metadata.yaml"), []byte("version: "+version+"\n"), 0o644)
		os.WriteFile(filepath.Join(d, "template.yaml"), []byte(body), 0o644)
		run("add", "-A")
		run("commit", "-qm", version+" "+body)
		return run("rev-parse", "HEAD")
	}
	run("init", "-q")
	commit("1.0.0", "first")
	commit("1.0.0", "digest bump")
	commit("1.1.0", "second")
	// The archive holds versions from before the first commit; history wins where both have one.
	os.MkdirAll(filepath.Join(dir, "archive", "echo"), 0o755)
	os.WriteFile(filepath.Join(dir, "archive", "echo", "0.9.0.yaml"), []byte("archived"), 0o644)
	os.WriteFile(filepath.Join(dir, "archive", "echo", "1.1.0.yaml"), []byte("stale"), 0o644)
	pinned := commit("2.0.0", "current")
	commit("3.0.0", "after the pin")

	old, err := loadHistory(dir, item.Bundle{CatalogSha: pinned, Items: []item.CatalogItem{{ID: "echo", Version: "2.0.0"}}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"0.9.0": "archived", "1.0.0": "digest bump", "1.1.0": "second"}
	if len(old["echo"]) != len(want) {
		t.Fatalf("got %v, want %v", old["echo"], want)
	}
	for v, body := range want {
		if old["echo"][v] != body {
			t.Errorf("%s: got %q, want %q", v, old["echo"][v], body)
		}
	}
	if _, err := loadHistory(dir, item.Bundle{CatalogSha: strings.Repeat("0", 40)}); err == nil {
		t.Error("a checkout without the pinned commit was accepted")
	}
}
