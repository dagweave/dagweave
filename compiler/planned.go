package compiler

import (
	"regexp"
	"slices"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"
)

// PlannedStep is a step the entrypoint names. Pause marks a Suspend step, which runs no pod.
type PlannedStep struct {
	Name  string `json:"name"`
	Pause bool   `json:"pause,omitempty"`
}

// dependsOnSuccess matches a depends expression that is met once the steps before it succeed. A negation or
// any other result ("a.Failed", "a.Skipped") may never be met.
var dependsOnSuccess = regexp.MustCompile(`^([A-Za-z0-9_-]+(\.Succeeded)?|&&|\|\||[()\s])*$`)

// PlannedSteps lists the entrypoint's steps in the order they can start, so a live run can be counted
// against them. Open means a loop, condition, hook, nested step or a wait for anything but success leaves
// the total unknown.
func PlannedSteps(manifest string) (steps []PlannedStep, open bool) {
	var wf wfv1.Workflow
	if yaml.Unmarshal([]byte(manifest), &wf) != nil {
		return nil, false
	}
	templates := map[string]wfv1.Template{}
	for _, t := range wf.Spec.Templates {
		templates[t.Name] = t
	}
	open = wf.Spec.OnExit != "" || len(wf.Spec.Hooks) > 0
	add := func(name, template string, ref *wfv1.TemplateRef, inline *wfv1.Template, varies bool) {
		t := templates[template]
		if inline != nil {
			t = *inline
		}
		open = open || varies || ref != nil || t.DAG != nil || len(t.Steps) > 0
		steps = append(steps, PlannedStep{Name: name, Pause: t.Suspend != nil})
	}
	entry := templates[wf.Spec.Entrypoint]
	for _, group := range entry.Steps {
		for _, s := range group.Steps {
			add(s.Name, s.Template, s.TemplateRef, s.Inline,
				s.When != "" || s.WithParam != "" || len(s.WithItems) > 0 || s.WithSequence != nil || len(s.Hooks) > 0 || s.OnExit != "")
		}
	}
	if entry.DAG != nil {
		left := slices.Clone(entry.DAG.Tasks)
		placed := map[string]bool{}
		for len(left) > 0 {
			var ready, waiting []wfv1.DAGTask
			for _, task := range left {
				needs := append(manifestDependsName.FindAllString(task.Depends, -1), task.Dependencies...)
				// A depends expression also names results ("a.Failed"), which are no task.
				if slices.ContainsFunc(needs, func(n string) bool {
					return !placed[n] && slices.ContainsFunc(left, func(o wfv1.DAGTask) bool { return o.Name == n && n != task.Name })
				}) {
					waiting = append(waiting, task)
				} else {
					ready = append(ready, task)
				}
			}
			if len(ready) == 0 {
				ready, waiting = waiting, nil
			}
			for _, task := range ready {
				placed[task.Name] = true
				add(task.Name, task.Template, task.TemplateRef, task.Inline,
					!dependsOnSuccess.MatchString(task.Depends) || task.When != "" || task.WithParam != "" || len(task.WithItems) > 0 || task.WithSequence != nil || len(task.Hooks) > 0 || task.OnExit != "")
			}
			left = waiting
		}
	}
	if len(steps) == 0 {
		return nil, false
	}
	return steps, open
}
