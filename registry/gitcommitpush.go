package registry

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	apiv1 "k8s.io/api/core/v1"
)

func init() { register(gitCommitPush{}) }

//go:embed schemas/git-commit-push.config.json
var gitCommitPushSchema []byte

//go:embed changelogs/git-commit-push.md
var gitCommitPushChangelog []byte

// gitCommitPush commits a working tree passed in as an artifact and pushes it
// back to the repo it was cloned from. There is no native Argo git-push, so this
// is a config-driven container blueprint, the user never writes the git commands.
type gitCommitPush struct{}

type gitCommitPushConfig struct {
	CommitMessage string `json:"commitMessage"`
	AuthorName    string `json:"authorName"`
	AuthorEmail   string `json:"authorEmail"`
	Branch        string `json:"branch"`
	// GitSecret names a k8s Secret with "username" and "password" keys.
	GitSecret string `json:"gitSecret"`
}

// pushScript commits and pushes /work. Argo substitutes the {{inputs.parameters}}
// tokens before the pod runs; $GIT_USER / $GIT_PASSWORD come from the Secret env.
const pushScript = `set -e
cd /work
git config user.name "{{inputs.parameters.author-name}}"
git config user.email "{{inputs.parameters.author-email}}"
git add -A
git commit -m "{{inputs.parameters.commit-message}}" || echo "nothing new to commit, pushing what is already committed"
git config credential.helper '!f() { echo "username=${GIT_USER}"; echo "password=${GIT_PASSWORD}"; }; f'
git push origin HEAD:refs/heads/{{inputs.parameters.branch}}
`

func (gitCommitPush) TypeID() string { return "git-commit-push" }

func (gitCommitPush) Label() string { return "Git commit & push" }

func (gitCommitPush) Version() string { return "1.0.0" }

func (gitCommitPush) Description() string {
	return "Commit a working-tree artifact and push it back to its git remote."
}

func (gitCommitPush) Changelog() []byte { return gitCommitPushChangelog }

func (gitCommitPush) ConfigSchema() []byte { return gitCommitPushSchema }

func (gitCommitPush) Ports() Ports {
	return Ports{Inputs: []Port{{Name: "repo", Type: PortArtifact}}}
}

func (gitCommitPush) Template(json.RawMessage) wfv1.Template {
	return wfv1.Template{
		Name: "git-commit-push",
		Inputs: wfv1.Inputs{
			Parameters: []wfv1.Parameter{
				inputParam("commit-message"),
				inputParam("author-name"),
				inputParam("author-email"),
				inputParam("branch"),
				inputParam("git-secret"),
			},
			Artifacts: wfv1.Artifacts{{Name: "repo", Path: "/work"}},
		},
		Container: &apiv1.Container{
			Image:   "alpine/git:2.45.2",
			Command: []string{"sh", "-c"},
			Args:    []string{pushScript},
			Env: []apiv1.EnvVar{
				{Name: "GIT_USER", ValueFrom: secretEnv("{{inputs.parameters.git-secret}}", "username")},
				{Name: "GIT_PASSWORD", ValueFrom: secretEnv("{{inputs.parameters.git-secret}}", "password")},
			},
		},
	}
}

func (gitCommitPush) ConfigArguments(config json.RawMessage) (wfv1.Arguments, error) {
	var c gitCommitPushConfig
	if err := decodeConfig(config, &c); err != nil {
		return wfv1.Arguments{}, fmt.Errorf("git-commit-push config: %w", err)
	}
	if c.CommitMessage == "" || c.Branch == "" || c.GitSecret == "" {
		return wfv1.Arguments{}, fmt.Errorf("git-commit-push: commitMessage, branch and gitSecret are required")
	}
	return wfv1.Arguments{Parameters: []wfv1.Parameter{
		param("commit-message", c.CommitMessage),
		param("author-name", c.AuthorName),
		param("author-email", c.AuthorEmail),
		param("branch", c.Branch),
		param("git-secret", c.GitSecret),
	}}, nil
}

func (gitCommitPush) TemplateNames() []string { return []string{"git-commit-push"} }

// Matches recognizes a commit-and-push container by its baked push script, the
// `git add`/`git push origin HEAD:` body this blueprint emits. That script is the
// discriminator against the other container blueprints, so it scores as a
// specialized container. dagweave's own git-commit-push is name-matched and never
// reaches here; a foreign push container whose arguments don't fit this node's
// config falls back to a raw node in the decompiler.
func (gitCommitPush) Matches(tmpl wfv1.Template) (int, bool) {
	if tmpl.Container == nil {
		return 0, false
	}
	for _, a := range tmpl.Container.Args {
		if strings.Contains(a, "git add -A") && strings.Contains(a, "git push origin HEAD:") {
			return scoreSpecialContainer, true
		}
	}
	return 0, false
}

func (gitCommitPush) ConfigFromArguments(_ wfv1.Template, args wfv1.Arguments) (json.RawMessage, error) {
	commitMessage, ok := paramValue(args, "commit-message")
	if !ok {
		return nil, fmt.Errorf("git-commit-push: missing commit-message parameter")
	}
	branch, ok := paramValue(args, "branch")
	if !ok {
		return nil, fmt.Errorf("git-commit-push: missing branch parameter")
	}
	secret, ok := paramValue(args, "git-secret")
	if !ok {
		return nil, fmt.Errorf("git-commit-push: missing git-secret parameter")
	}
	authorName, _ := paramValue(args, "author-name")
	authorEmail, _ := paramValue(args, "author-email")
	return json.Marshal(gitCommitPushConfig{
		CommitMessage: commitMessage,
		AuthorName:    authorName,
		AuthorEmail:   authorEmail,
		Branch:        branch,
		GitSecret:     secret,
	})
}
