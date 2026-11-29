// Package git is the write path: it commits compiled YAML into the user's own
// repo, either directly or via a pull request. It is abstracted behind Publisher
// so GitLab (etc.) can be added later without touching the compiler or API.
package git

import (
	"context"
	"errors"
	"strings"
)

// Mode selects direct commit vs. pull request.
type Mode string

const (
	ModeCommit Mode = "commit"
	ModePR     Mode = "pr"
)

// Request describes one publish action.
type Request struct {
	Repo    string // "owner/name"
	Path    string // file path in the repo, e.g. "workflows/hello.yaml"
	Branch  string // base branch, e.g. "main"
	Mode    Mode
	Message string // commit message; a default is used if empty
	Token   string // the user's credential; never stored server-side
}

// Result reports where the change landed (a PR URL, or a commit URL).
type Result struct {
	URL string `json:"url"`
}

// File is one file in a multi-file publish: its repo path and content.
type File struct {
	Path    string
	Content []byte
}

// Publisher writes compiled YAML into a repo.
type Publisher interface {
	// Publish writes a single file (the megaworkflow form).
	Publish(ctx context.Context, req Request, content []byte) (Result, error)
	// PublishFiles writes several files in one atomic commit: the decomposed
	// bundle, the root workflow plus one file per versioned WorkflowTemplate.
	// req.Path is ignored in favour of each File's own Path.
	PublishFiles(ctx context.Context, req Request, files []File) (Result, error)
}

// splitRepo splits "owner/name" into its parts.
func splitRepo(repo string) (owner, name string, err error) {
	parts := strings.SplitN(strings.TrimSpace(repo), "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", errors.New(`repo must be "owner/name"`)
	}
	return parts[0], parts[1], nil
}

func (r Request) message() string {
	if strings.TrimSpace(r.Message) != "" {
		return r.Message
	}
	return "Update workflow " + r.Path
}
