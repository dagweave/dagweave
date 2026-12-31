package compiler

import (
	"regexp"
	"slices"
	"strings"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"
)

var manifestDependsName = regexp.MustCompile(`[A-Za-z0-9_-]+`)

// StepsAfter names the steps of a submitted manifest that depend, directly or not, on any of the
// waiting ones, in the order the manifest lists them. Nil means it can't be worked out.
func StepsAfter(manifest string, waiting []string) []string {
	var wf wfv1.Workflow
	if yaml.Unmarshal([]byte(manifest), &wf) != nil {
		return nil
	}
	var out []string
	for _, t := range wf.Spec.Templates {
		if t.DAG == nil {
			continue
		}
		after := map[string]bool{}
		for grew := true; grew; {
			grew = false
			for _, task := range t.DAG.Tasks {
				if after[task.Name] {
					continue
				}
				needs := append(manifestDependsName.FindAllString(task.Depends, -1), task.Dependencies...)
				if slices.ContainsFunc(needs, func(n string) bool { return after[n] || slices.Contains(waiting, n) }) {
					after[task.Name], grew = true, true
				}
			}
		}
		for _, task := range t.DAG.Tasks {
			if after[task.Name] && !slices.Contains(waiting, task.Name) {
				out = append(out, task.Name)
			}
		}
	}
	return out
}

// Step is one step of a submitted manifest: its task name, its image and the first line of its command.
// Image and command are empty when the manifest does not hold them inline.
type Step struct {
	Name    string `json:"name"`
	Image   string `json:"image,omitempty"`
	Command string `json:"command,omitempty"`
}

// Description is what the manifest's author says it does, in the annotation Argo's own UI reads.
func Description(manifest string) string {
	var wf wfv1.Workflow
	if yaml.Unmarshal([]byte(manifest), &wf) != nil {
		return ""
	}
	return strings.TrimSpace(wf.Annotations["workflows.argoproj.io/description"])
}

// StepDetails describes the named steps of a manifest, in the order given. A workflow parameter in a
// command reads as the run's value for it, else the manifest's own; one with neither stays as written.
func StepDetails(manifest string, names []string, params map[string]string) []Step {
	var wf wfv1.Workflow
	if yaml.Unmarshal([]byte(manifest), &wf) != nil {
		return nil
	}
	templates := map[string]wfv1.Template{}
	for _, t := range wf.Spec.Templates {
		templates[t.Name] = t
	}
	uses := map[string]string{}
	for _, t := range wf.Spec.Templates {
		if t.DAG != nil {
			for _, task := range t.DAG.Tasks {
				uses[task.Name] = task.Template
			}
		}
	}
	var values []string
	for _, p := range wf.Spec.Arguments.Parameters {
		if v, ok := params[p.Name]; ok {
			values = append(values, "{{workflow.parameters."+p.Name+"}}", v)
		} else if p.Value != nil {
			values = append(values, "{{workflow.parameters."+p.Name+"}}", p.Value.String())
		}
	}
	fill := strings.NewReplacer(values...)
	out := make([]Step, 0, len(names))
	for _, name := range names {
		step := Step{Name: name}
		t := templates[uses[name]]
		if c := t.Script; c != nil {
			step.Image, step.Command = c.Image, fill.Replace(firstLine(c.Source))
		} else if c := t.Container; c != nil {
			words := append(slices.Clone(c.Command), c.Args...)
			// "sh -c script" reads as the script.
			if i := slices.Index(words, "-c"); i == 1 && i+1 < len(words) {
				words = words[i+1:]
			}
			step.Image, step.Command = c.Image, fill.Replace(firstLine(strings.Join(words, " ")))
		}
		out = append(out, step)
	}
	return out
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}
