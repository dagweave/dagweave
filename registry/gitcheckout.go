package registry

import (
	_ "embed"
	"encoding/json"
	"fmt"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	apiv1 "k8s.io/api/core/v1"
)

func init() { register(gitCheckout{}) }

//go:embed schemas/git-checkout.config.json
var gitCheckoutSchema []byte

//go:embed changelogs/git-checkout.md
var gitCheckoutChangelog []byte

// gitCheckout clones a repo via Argo's native git input artifact and re-exports
// the working tree as an output artifact so downstream steps can consume it.
// It is its own task (own pod, own logs) for debuggability.
type gitCheckout struct{}

type gitCheckoutConfig struct {
	RepoURL  string `json:"repoUrl"`
	Revision string `json:"revision"`
	// GitSecret optionally names a k8s Secret (username/password keys) for
	// private repos. Empty means an anonymous clone of a public repo.
	GitSecret string `json:"gitSecret"`
}

func (gitCheckout) TypeID() string { return "git-checkout" }

func (gitCheckout) Label() string { return "Git checkout" }

func (gitCheckout) Version() string { return "1.0.0" }

func (gitCheckout) Description() string {
	return "Clone a git repository and export its working tree as an artifact."
}

func (gitCheckout) Changelog() []byte { return gitCheckoutChangelog }

func (gitCheckout) ConfigSchema() []byte { return gitCheckoutSchema }

func (gitCheckout) Ports() Ports {
	return Ports{Outputs: []Port{{Name: "repo", Type: PortArtifact}}}
}

func (gitCheckout) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, ConfigArguments validates strictly. We only need to know
	// whether this instance authenticates, which decides the template variant.
	var c gitCheckoutConfig
	_ = json.Unmarshal(config, &c)

	git := &wfv1.GitArtifact{
		Repo:     "{{inputs.parameters.repo-url}}",
		Revision: "{{inputs.parameters.revision}}",
	}
	params := []wfv1.Parameter{inputParam("repo-url"), inputParam("revision")}
	name := "git-checkout-public"
	if c.GitSecret != "" {
		name = "git-checkout"
		params = append(params, inputParam("git-secret"))
		git.UsernameSecret = secretSel("{{inputs.parameters.git-secret}}", "username")
		git.PasswordSecret = secretSel("{{inputs.parameters.git-secret}}", "password")
	}

	return wfv1.Template{
		Name: name,
		Inputs: wfv1.Inputs{
			Parameters: params,
			Artifacts: wfv1.Artifacts{{
				Name:             "source",
				Path:             "/work",
				ArtifactLocation: wfv1.ArtifactLocation{Git: git},
			}},
		},
		Outputs: wfv1.Outputs{
			Artifacts: wfv1.Artifacts{{Name: "repo", Path: "/work"}},
		},
		// The container is a no-op: Argo downloads the git input artifact into
		// /work before it runs, then uploads /work as the "repo" output.
		Container: &apiv1.Container{
			Image:   "alpine/git:2.45.2",
			Command: []string{"sh", "-c"},
			Args:    []string{"git -C /work log --oneline -1 || true"},
		},
	}
}

func (gitCheckout) ConfigArguments(config json.RawMessage) (wfv1.Arguments, error) {
	var c gitCheckoutConfig
	if err := decodeConfig(config, &c); err != nil {
		return wfv1.Arguments{}, fmt.Errorf("git-checkout config: %w", err)
	}
	if c.RepoURL == "" || c.Revision == "" {
		return wfv1.Arguments{}, fmt.Errorf("git-checkout: repoUrl and revision are required")
	}
	params := []wfv1.Parameter{
		param("repo-url", c.RepoURL),
		param("revision", c.Revision),
	}
	if c.GitSecret != "" {
		params = append(params, param("git-secret", c.GitSecret))
	}
	return wfv1.Arguments{Parameters: params}, nil
}

func (gitCheckout) TemplateNames() []string {
	return []string{"git-checkout", "git-checkout-public"}
}

// Matches recognizes a checkout container: one that pulls its working tree from
// a native git input artifact. That git artifact is the discriminator against the
// other container blueprints (run-container, git-commit-push), so it scores as a
// specialized container. When the git repo/revision are literals in the artifact
// (a foreign template), ConfigFromArguments reads them; dagweave's own git-checkout
// is name-matched and never reaches here.
func (gitCheckout) Matches(tmpl wfv1.Template) (int, bool) {
	if tmpl.Container == nil {
		return 0, false
	}
	for _, a := range tmpl.Inputs.Artifacts {
		if a.Git != nil {
			return scoreSpecialContainer, true
		}
	}
	return 0, false
}

func (gitCheckout) ConfigFromArguments(tmpl wfv1.Template, args wfv1.Arguments) (json.RawMessage, error) {
	repoURL, ok := paramValue(args, "repo-url")
	if !ok {
		return nil, fmt.Errorf("git-checkout: missing repo-url parameter")
	}
	revision, ok := paramValue(args, "revision")
	if !ok {
		return nil, fmt.Errorf("git-checkout: missing revision parameter")
	}
	c := gitCheckoutConfig{RepoURL: repoURL, Revision: revision}
	// The public variant authenticates with no secret; the default carries one.
	if tmpl.Inputs.GetParameterByName("git-secret") != nil {
		secret, ok := paramValue(args, "git-secret")
		if !ok {
			return nil, fmt.Errorf("git-checkout: missing git-secret parameter")
		}
		c.GitSecret = secret
	}
	return json.Marshal(c)
}
