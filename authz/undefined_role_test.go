package authz

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"
)

type undefinedRoleMembers struct{}

func (undefinedRoleMembers) Role(context.Context, string, string) (Role, error) {
	return RoleNone, fmt.Errorf("%w: team acme user u1 holds %q", ErrUndefinedRole, "member")
}

type ownedBy string

func (o ownedBy) OwnerTeam(context.Context, Object) (string, error) { return string(o), nil }

// A member row naming a role nobody defined is refused and logged with its team and user, not denied in silence.
func TestARoleNobodyDefinedIsRefusedAndSaid(t *testing.T) {
	for name, c := range map[string]Checker{
		"embedded": NewEmbedded(nil, undefinedRoleMembers{}, ownedBy("acme"), nil),
		"openfga":  NewFGA(&fakeFGA{}, undefinedRoleMembers{}, ownedBy("acme"), nil, true),
	} {
		var buf bytes.Buffer
		log.SetOutput(&buf)
		ok, err := c.Can(context.Background(), Subject{UserID: "u1"}, ActionWorkflowRun, Object{Type: "workflow"})
		log.SetOutput(os.Stderr)
		if ok || err != nil {
			t.Errorf("%s: Can = %v, %v; want a refusal, not an allow and not an outage", name, ok, err)
		}
		for _, want := range []string{"acme", "u1", "member"} {
			if !strings.Contains(buf.String(), want) {
				t.Errorf("%s: the log line %q does not name %s", name, buf.String(), want)
			}
		}
	}
}
