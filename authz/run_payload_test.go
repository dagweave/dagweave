// run:artifacts and run:logs guard the bytes a run points at, and run:read guards
// the row. The cases here are the two directions the split can fail in: widened,
// so a payload grant carries the run with it, and tightened, so a viewer loses
// its logs.
package authz

import (
	"context"
	"strings"
	"testing"
)

// run is the object under test: a run owned by team "t1".
var run = Object{Type: "run", ID: "r1"}

// payloadActions pairs each payload action with the tuple relation that carries it alone.
var payloadActions = map[Action]string{
	ActionRunArtifacts: RelationArtifactViewer,
	ActionRunLogs:      RelationLogViewer,
}

// The tightening guard. Every role that reads a run keeps reading its artifacts
// and its logs. Drop either entry from a roleCaps row and this is what says so.
func TestRunPayloadsFollowRunRead(t *testing.T) {
	owners := fakeOwners{run: "t1"}
	for _, role := range []Role{RoleViewer, RoleEditor, RoleAdmin, RoleOwner, RoleNone} {
		c := newChecker(fakeMembers{"t1": {"u1": role}}, owners, memTuples{})
		read, err := c.Can(context.Background(), Subject{UserID: "u1"}, ActionRunRead, run)
		if err != nil {
			t.Fatalf("role %q: Can(run:read): %v", role, err)
		}
		for act := range payloadActions {
			got, err := c.Can(context.Background(), Subject{UserID: "u1"}, act, run)
			if err != nil {
				t.Fatalf("role %q: Can(%s): %v", role, act, err)
			}
			if got != read {
				t.Fatalf("role %q: %s = %v but run:read = %v; the split was meant to cost no existing grant anything",
					role, act, got, read)
			}
		}
	}
}

// Same answer today, different capability, so they can be separated later.
// Sharing capRead would make them names for run:read and nothing more.
func TestRunPayloadCapabilitiesAreTheirOwn(t *testing.T) {
	arts, logs := actionCapability(ActionRunArtifacts), actionCapability(ActionRunLogs)
	if arts == capRead || logs == capRead {
		t.Fatal("a run payload action resolved to capRead, so run:read is the only gate there has ever been")
	}
	if arts == logs {
		t.Fatal("run:artifacts and run:logs share a capability, so no role table can ever hold one without the other")
	}
	if arts == capNone || logs == capNone {
		t.Fatal("a run payload action fell through actionCapability to capNone, which no role holds and every caller is refused")
	}
}

// The widening guard, and the reason the relations exist: a tuple handing somebody
// one payload must not hand them the run row or the other payload with it.
func TestRunPayloadTupleCarriesOnlyItsOwnPayload(t *testing.T) {
	ctx := context.Background()
	for act, relation := range payloadActions {
		tuples := memTuples{}
		// u1 holds no role in t1, so the tuple is the only thing that can let anything through.
		c := newChecker(fakeMembers{"t1": {}}, fakeOwners{run: "t1"}, tuples)
		if err := tuples.Put(ctx, run, relation, Subject{UserID: "u1"}); err != nil {
			t.Fatalf("put %s: %v", relation, err)
		}

		if got, _ := c.Can(ctx, Subject{UserID: "u1"}, act, run); !got {
			t.Fatalf("a %s tuple did not grant %s, so the relation grants nothing at all", relation, act)
		}
		if got, _ := c.Can(ctx, Subject{UserID: "u1"}, ActionRunRead, run); got {
			t.Fatalf("a %s tuple carried run:read with it; being handed one file is not being shown the run", relation)
		}
		for other := range payloadActions {
			if other == act {
				continue
			}
			if got, _ := c.Can(ctx, Subject{UserID: "u1"}, other, run); got {
				t.Fatalf("a %s tuple granted %s; the two payloads are separate doors", relation, other)
			}
		}
	}
}

// A run payload read is a read. The GlobalOwner short-circuit answers reads and
// refuses everything else, so leaving these out of it would refuse them there and
// only there, a gap that goes unnoticed until a user hits it.
func TestRunPayloadsAreReadsOnAGlobalOwnerObject(t *testing.T) {
	c := newChecker(fakeMembers{}, fakeOwners{}, memTuples{})
	for _, act := range []Action{ActionRunRead, ActionRunArtifacts, ActionRunLogs} {
		got, err := c.Can(context.Background(), Subject{UserID: "u1"}, act, run)
		if err != nil {
			t.Fatalf("%s: Can: %v", act, err)
		}
		if !got {
			t.Fatalf("%s was refused on a GlobalOwner object, where every read passes", act)
		}
	}
}

// The fine-grained backend decides these against the run, not the team: the "or
// viewer" in model.fga is what makes them free today and narrowable in a model an
// operator deploys, and a team-scoped check would throw that away.
func TestRunPayloadFGARelationsAreDefinedOnTheRun(t *testing.T) {
	for act, want := range payloadActions {
		objRel, teamRel, teamScoped := fgaRelation(act)
		if teamScoped {
			t.Fatalf("%s is team-scoped, so the run's own relations never decide it", act)
		}
		if objRel != want {
			t.Fatalf("%s checks object relation %q, want %q", act, objRel, want)
		}
		if teamRel != "can_read" {
			t.Fatalf("%s falls back to team relation %q on a collection check, want can_read to match run:read", act, teamRel)
		}
		// A relation the model never defines is a Check that errors on every call.
		if !strings.Contains(ModelDSL, "define "+objRel+":") {
			t.Fatalf("model.fga defines no %q, so %s cannot be checked under RBAC_BACKEND=fga", objRel, act)
		}
	}
}
