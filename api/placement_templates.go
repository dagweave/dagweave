// Whether a namespace holds the WorkflowTemplates a run needs and dagweave will not
// install. The only way to know is to list the namespace through its connector,
// which can take 20 seconds or more, so the answers are kept for a short time and
// shared, and only the callers that may wait ever do.
package api

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/store"
)

// These are vars only so a test can shorten them.
var (
	// templateListingFresh is how long a listing, or a failure to get one, is used
	// before the namespace is read again.
	templateListingFresh = 30 * time.Second
	// templateListingKept is how long the last whole listing still counts while newer
	// ones are slow or fail. It is longer than connectorOfflineThreshold, so a
	// connector that dies turns offline before what it last said is dropped.
	templateListingKept = 2 * connectorOfflineThreshold
	// templateListingWait bounds starting a run and opening the picker. It leaves
	// room for one page to run into listResourcesTimeout.
	templateListingWait = 25 * time.Second
)

// templateListings is the last listing of each target, shared by every caller.
type templateListings struct {
	mu       sync.Mutex
	byTarget map[store.RunTarget]*templateListing
}

// templateListing is what is known of one namespace. whole means names is all of
// them, so a name that is not there is missing. Without it a missing name proves
// nothing.
type templateListing struct {
	names   map[string]bool
	whole   bool
	wholeAt time.Time
	readAt  time.Time
	// reading is closed when the listing in flight ends, and nil when there is none.
	reading chan struct{}
}

// templateNeeds is the WorkflowTemplates that have to be in the namespace before
// the run gets there, and the namespace Git puts the workflow itself in. It leaves
// out what ensureTemplatesInstalled will install, and cluster-scoped references,
// which needsBlocked answers for. Anything it cannot read is left out as well,
// because dispatch meets the same error and reports it.
func (s *Server) templateNeeds(run store.Run, ir []byte) (names []string, gitNamespace string) {
	l, linked, err := s.linkOf(run.WorkflowID, run.OwnerID)
	if err != nil {
		return nil, ""
	}
	// This one runs by reference, so its own template has to be there too.
	if linked && l.Kind == "WorkflowTemplate" {
		gitNamespace = irNamespace(ir)
		if l.Name != "" {
			names = append(names, l.Name)
		}
	}
	fromGit, err := s.gitLinkedTemplateNames(run.OwnerID)
	if err != nil {
		return names, gitNamespace
	}
	runIR, err := forceWorkflowKind(ir)
	if err != nil {
		return names, gitNamespace
	}
	manifest, err := compiler.Compile(runIR)
	if err != nil {
		return names, gitNamespace
	}
	for _, ref := range referencedTemplates(manifest) {
		// Argo fills in a name written as an expression while the run is going.
		if ref.clusterScope || strings.Contains(ref.name, "{{") {
			continue
		}
		if fromGit[ref.name] || s.templateNotHeld(run, ref.name) {
			names = append(names, ref.name)
		}
	}
	return names, gitNamespace
}

// templateNotHeld makes the lookup ensureTemplatesInstalled makes. A lookup that
// failed is not a template dagweave lacks.
func (s *Server) templateNotHeld(run store.Run, name string) bool {
	if s.Templates == nil {
		//failopen:allow templateNotHeld open=true 0326-the-error-that-became-an-answer.md -- with no registry dagweave installs nothing, so the namespace has to have it
		return true
	}
	_, err := s.Templates.GetTemplate(run.OwnerID, name)
	if errors.Is(err, store.ErrNotFound) && len(run.TeamIDs) > 0 {
		_, err = s.Templates.GetTeamTemplate(name, run.TeamIDs)
	}
	return errors.Is(err, store.ErrNotFound)
}

// namespaceBlocked rules out the namespaces that cannot hold the run's templates
// whatever a listing would say.
func (s *Server) namespaceBlocked(owner string, needs runNeeds, t store.RunTarget) string {
	if needs.gitNamespace != "" && needs.gitNamespace != t.Namespace {
		return clusterNoTemplate
	}
	if len(needs.templates) == 0 {
		return ""
	}
	// Each run here gets a namespace of its own, made empty.
	if sc, ok, err := s.ephemeralScope(owner, t.ConnectorID, t.ArgoInstanceID, t.Namespace); err == nil && ok && sc.EphemeralMode == store.EphemeralNSPerRun {
		return clusterNoTemplate
	}
	return ""
}

// templatesBlocked answers from the last listing and never waits. Only a whole
// listing without the template rules a namespace out.
func (s *Server) templatesBlocked(needs runNeeds, t store.RunTarget) string {
	if len(needs.templates) == 0 {
		return ""
	}
	last := s.readTemplates(t)
	if time.Since(last.readAt) >= templateListingKept {
		// With no queue there is nowhere to wait for the answer.
		if s.Queue == nil {
			return ""
		}
		return clusterTemplatesUnread
	}
	if !last.whole {
		return ""
	}
	for _, name := range needs.templates {
		if !last.names[name] {
			return clusterNoTemplate
		}
	}
	return ""
}

// awaitTemplates waits for the listings a placement is about to read, for no longer
// than templateListingWait in all. It asks every target at once and then waits for
// them in order. With untilOne it stops at the first target that can take the run,
// so a slow lower choice does not hold up a start.
func (s *Server) awaitTemplates(run store.Run, needs runNeeds, targets []store.RunTarget, untilOne bool) {
	if len(needs.templates) == 0 {
		return
	}
	var asked []store.RunTarget
	var reading []chan struct{}
	for _, t := range targets {
		if s.targetBlocked(run, needs, t) == "" {
			asked = append(asked, t)
			reading = append(reading, s.readTemplates(t).reading)
		}
	}
	timer := time.NewTimer(templateListingWait)
	defer timer.Stop()
	for i, t := range asked {
		if reading[i] != nil {
			select {
			case <-reading[i]:
			case <-timer.C:
				return
			}
		}
		if untilOne && s.templatesBlocked(needs, t) == "" {
			return
		}
	}
}

// readTemplates returns what is known of a target, and starts a listing in the
// background when that is not fresh and none is in flight.
func (s *Server) readTemplates(t store.RunTarget) templateListing {
	l := &s.templateListings
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.byTarget[t]
	if e == nil {
		e = &templateListing{}
	}
	if e.reading == nil && time.Since(e.readAt) >= templateListingFresh {
		for old, o := range l.byTarget {
			if o.reading == nil && time.Since(o.readAt) >= templateListingKept {
				delete(l.byTarget, old)
			}
		}
		if l.byTarget == nil {
			l.byTarget = map[store.RunTarget]*templateListing{}
		}
		l.byTarget[t] = e
		e.reading = make(chan struct{})
		go s.fetchTemplates(t, e)
	}
	return *e
}

// fetchTemplates reads one namespace into e. A listing that failed or was cut short
// shows nothing missing, so it does not undo a recent whole one.
func (s *Server) fetchTemplates(t store.RunTarget, e *templateListing) {
	list, err := s.listClusterResources(context.Background(), t.ConnectorID, t.ArgoInstanceID, t.Namespace)
	if err != nil {
		log.Printf("placement: list the WorkflowTemplates in %s on connector %s: %v", t.Namespace, t.ConnectorID, err)
	}
	names := map[string]bool{}
	for _, it := range list.items {
		if it.GetKind() == "WorkflowTemplate" {
			names[it.GetName()] = true
		}
	}

	l := &s.templateListings
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	switch {
	case err == nil && !list.truncated():
		e.whole, e.wholeAt = true, now
	case e.whole && now.Sub(e.wholeAt) < templateListingKept:
		for name := range e.names {
			names[name] = true
		}
	default:
		e.whole = false
	}
	e.names, e.readAt = names, now
	close(e.reading)
	e.reading = nil
}
