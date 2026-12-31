// Owner-scoped reads that also produce the authz.Object naming what they read.
// The id in an authz.Object is not an ownership check (the checker reads it for
// repos alone), so the read beside the authorize call is the whole cross-team
// boundary, and a route that forgot it would be guarded in appearance only. These
// pair the two: the read is the only thing that mints an Object carrying an id, so
// an id no read returned cannot reach a Can().
package store

import (
	"encoding/json"

	"github.com/dagweave/dagweave/authz"
)

// Object type names, matching authz/model.fga.
const (
	objWorkflow  = "workflow"
	objRun       = "run"
	objTemplate  = "template"
	objConnector = "connector"
	objTrigger   = "trigger"
	objSource    = "source"
	objSASpec    = "saspec"
)

// OwnedWorkflow reads the workflow under owner and returns it with the object that
// names it. An id belonging to another team reads as ErrNotFound, so the error is
// the same one the handler already surfaced and no id can be probed.
func OwnedWorkflow(s Store, id, owner string) (json.RawMessage, authz.Object, error) {
	ir, err := s.Get(id, owner)
	if err != nil {
		return nil, authz.Object{}, err
	}
	return ir, authz.VerifiedObject(objWorkflow, id), nil
}

// OwnedRun reads the run under owner and returns it with the object that names it.
func OwnedRun(s RunStore, id, owner string) (Run, authz.Object, error) {
	run, err := s.GetRun(id, owner)
	if err != nil {
		return Run{}, authz.Object{}, err
	}
	return run, authz.VerifiedObject(objRun, id), nil
}

// OwnedTemplate reads the template body under owner and returns it with the object
// that names it. A minted name is unique only per owner, so the object carries the
// row's id and keeps the name as its label.
func OwnedTemplate(s TemplateStore, name, owner string) (json.RawMessage, authz.Object, error) {
	id, body, err := s.GetTemplateRef(owner, name)
	if err != nil {
		return nil, authz.Object{}, err
	}
	return body, templateObject(id, name), nil
}

// OwnedConnector reads the connector under owner and returns it with the object
// that names it. GetConnector is the owner-scoped read; GetConnectorByID is not and
// mints nothing.
func OwnedConnector(s ConnectorStore, id, owner string) (Connector, authz.Object, error) {
	c, err := s.GetConnector(id, owner)
	if err != nil {
		return Connector{}, authz.Object{}, err
	}
	return c, authz.VerifiedObject(objConnector, id), nil
}

// OwnedTrigger reads the trigger under owner and returns it with the object that names it.
func OwnedTrigger(s TriggerStore, id, owner string) (Trigger, authz.Object, error) {
	t, err := s.GetTrigger(id, owner)
	if err != nil {
		return Trigger{}, authz.Object{}, err
	}
	return t, authz.VerifiedObject(objTrigger, id), nil
}

// OwnedSource reads the source under owner and returns it with the object that names it.
func OwnedSource(s SourceStore, id, owner string) (Source, authz.Object, error) {
	src, err := s.GetSource(id, owner)
	if err != nil {
		return Source{}, authz.Object{}, err
	}
	return src, authz.VerifiedObject(objSource, id), nil
}

// OwnedSASpec reads the run-identity spec under owner and returns it with the object that names it.
func OwnedSASpec(s SASpecStore, id, owner string) (SASpec, authz.Object, error) {
	sp, err := s.GetSASpec(id, owner)
	if err != nil {
		return SASpec{}, authz.Object{}, err
	}
	return sp, authz.VerifiedObject(objSASpec, id), nil
}

// OwnedTeamTemplate is the shared read: a template another team the caller belongs
// to published team-visible. Membership of that team is the
// ownership proof, so teamIDs has to be the caller's own list and never a set read
// off the request.
func OwnedTeamTemplate(s TemplateStore, name string, teamIDs []string) (json.RawMessage, authz.Object, error) {
	id, body, err := s.GetTeamTemplateRef(name, teamIDs)
	if err != nil {
		return nil, authz.Object{}, err
	}
	return body, templateObject(id, name), nil
}

func templateObject(id, name string) authz.Object {
	obj := authz.VerifiedObject(objTemplate, id)
	obj.Name = name
	return obj
}

// WorkflowObject names the workflow this run executed. The run itself reached the
// caller through an owner-scoped read and WorkflowID is a column on that row, not
// anything the request supplied, so the workflow is the same owner's whether or not
// it still exists. That last part is why this is not a second OwnedWorkflow read:
// cancelling a queued run whose workflow has since been deleted has to keep
// working, and a read would refuse it.
func (r Run) WorkflowObject() authz.Object {
	return authz.VerifiedObject(objWorkflow, r.WorkflowID)
}

// OwnedRunForNodeLogs is OwnedRun through the node-logs read, which returns one
// node's half of the run rather than the whole row.
func OwnedRunForNodeLogs(s RunStore, id, owner, nodeID string) (Run, authz.Object, error) {
	run, err := s.GetRunForNodeLogs(id, owner, nodeID)
	if err != nil {
		return Run{}, authz.Object{}, err
	}
	return run, authz.VerifiedObject(objRun, id), nil
}
