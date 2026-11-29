package api

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
)

// A refusal quotes the label the token screen shows, so the two lists have to agree.
func TestScopeLabelsMatchTheTokenScreens(t *testing.T) {
	src, err := os.ReadFile("../web/src/tokenParts.tsx")
	if err != nil {
		t.Fatal(err)
	}
	web := map[string]string{}
	for _, m := range regexp.MustCompile(`\{ value: "([^"]+)", label: "([^"]+)" \}`).FindAllStringSubmatch(string(src), -1) {
		web[m[1]] = m[2]
	}
	if len(web) != len(apiScopeList) {
		t.Fatalf("tokenParts.tsx labels %d scopes, the API has %d", len(web), len(apiScopeList))
	}
	for _, s := range apiScopeList {
		if apiScopeLabels[s] != web[s] {
			t.Errorf("%s is %q here and %q on the token screen", s, apiScopeLabels[s], web[s])
		}
	}
}

// A GitHub token's scopes come off its trust rule, which Edit scopes can't reach.
func TestAGitHubTokenIsSentToItsTrustRule(t *testing.T) {
	msg := errScopeMissing(auth.APIToken{Kind: auth.APITokenKindGitHub}, scopeRunsWrite).Error()
	for _, want := range []string{scopeRunsWrite, "Start and stop runs", "GitHub Actions"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q doesn't say %q", msg, want)
		}
	}
	if strings.Contains(msg, "Edit scopes") {
		t.Errorf("%q sends a GitHub token to Edit scopes, which it doesn't have", msg)
	}
}

// tools/list drops what a token can't call. The instructions say what was dropped and how to get it back.
func TestMCPInstructionsNameTheScopesATokenLacks(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")

	instructions := func(token string) string {
		t.Helper()
		resp := decodeRPC(t, f.rpc(t, token, "initialize", map[string]any{"protocolVersion": mcpVersion}))
		res, ok := resp.Result.(map[string]any)
		if !ok {
			t.Fatalf("initialize result %v is not an object", resp.Result)
		}
		return res["instructions"].(string)
	}

	reader := f.mint(t, sess, scopeRunsRead, scopeWorkflowsRead)
	got := instructions(reader.Token)
	for _, want := range []string{
		scopeRunsLogs + ` ("Read step logs"): dagweave_get_node_logs`,
		"dagweave_delete_workflow",
		"API tokens, Edit scopes",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("instructions for a read-only token don't say %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "dagweave_list_runs") {
		t.Errorf("instructions call a tool the token holds hidden:\n%s", got)
	}

	all := f.mint(t, sess, allScopes()...)
	if got := instructions(all.Token); got != mcpInstructions {
		t.Errorf("a token with every scope was told tools are hidden:\n%s", got)
	}
}
