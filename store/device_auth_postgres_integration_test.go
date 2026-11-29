//go:build pg_integration

package store

import (
	"errors"
	"testing"
	"time"
)

// A login is decided once and collected once, and both rules live in a WHERE clause.
func TestPostgresDeviceAuthIntegration(t *testing.T) {
	p := startPostgres(t)

	code, user, err := p.CreateDeviceAuth("bobs-laptop", time.Minute)
	if err != nil {
		t.Fatalf("CreateDeviceAuth: %v", err)
	}
	d, err := p.ClaimDeviceAuth(HashToken(code))
	if err != nil || d.Status != DeviceAuthPending || d.MachineName != "bobs-laptop" {
		t.Fatalf("claim before approval = %+v (err %v), want pending", d, err)
	}
	if err := p.DecideDeviceAuth(user, DeviceAuthApproved, "bob", "acme"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if err := p.DecideDeviceAuth(user, DeviceAuthDenied, "bob", "acme"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a second decision = %v, want ErrNotFound", err)
	}
	d, err = p.ClaimDeviceAuth(HashToken(code))
	if err != nil || d.Status != DeviceAuthApproved || d.UserID != "bob" || d.TeamID != "acme" {
		t.Fatalf("claim after approval = %+v (err %v), want approved for bob in acme", d, err)
	}
	if d, _ = p.ClaimDeviceAuth(HashToken(code)); d.Status != DeviceAuthSpent {
		t.Fatalf("a second claim read %q, want spent", d.Status)
	}

	stale, staleUser, err := p.CreateDeviceAuth("old", -time.Second)
	if err != nil {
		t.Fatalf("CreateDeviceAuth: %v", err)
	}
	if err := p.DecideDeviceAuth(staleUser, DeviceAuthApproved, "bob", "acme"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("approving an expired login = %v, want ErrNotFound", err)
	}
	if d, err := p.ClaimDeviceAuth(HashToken(stale)); err != nil || !d.Expired(time.Now()) {
		t.Fatalf("an expired login read %+v (err %v)", d, err)
	}
	if _, err := p.ClaimDeviceAuth(HashToken("nothing")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown code = %v, want ErrNotFound", err)
	}
}

func TestPostgresRenewMachineIntegration(t *testing.T) {
	p := startPostgres(t)
	id, first, err := p.CreateMachine("acme", "bob", "bobs-laptop")
	if err != nil {
		t.Fatalf("CreateMachine: %v", err)
	}
	if err := p.BindEnrollment(id, make([]byte, 32), "bobs-laptop", "v1"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	second, err := p.RenewMachine(id)
	if err != nil || second == first {
		t.Fatalf("RenewMachine = %q (err %v)", second, err)
	}
	c, err := p.GetConnectorByTokenHash(HashToken(second))
	if err != nil || c.ID != id || c.Enrolled || len(c.PublicKey) != 0 {
		t.Fatalf("renewed row = %+v (err %v), want it pending with no key", c, err)
	}
	cluster, _, _ := p.CreateConnector("acme", "prod")
	if _, err := p.RenewMachine(cluster); !errors.Is(err, ErrNotFound) {
		t.Fatalf("renewing a cluster = %v, want ErrNotFound", err)
	}
}

func TestPostgresRevokeMachinesIntegration(t *testing.T) {
	p := startPostgres(t)
	mine, _, err := p.CreateMachine("acme", "bob", "bobs-laptop")
	if err != nil {
		t.Fatalf("CreateMachine: %v", err)
	}
	other, _, _ := p.CreateMachine("acme", "alice", "alices-laptop")
	cluster, _, _ := p.CreateConnector("acme", "prod")

	c, err := p.GetConnectorByID(mine)
	if err != nil || c.Kind != ConnectorKindLocal || c.OwnerUserID != "bob" {
		t.Fatalf("machine reads back as %+v (err %v)", c, err)
	}
	ids, err := p.RevokeMachines("acme", "bob")
	if err != nil || len(ids) != 1 || ids[0] != mine {
		t.Fatalf("RevokeMachines = %v (err %v), want only bob's", ids, err)
	}
	for _, id := range []string{other, cluster} {
		if _, err := p.GetConnectorByID(id); err != nil {
			t.Fatalf("revoking bob's machines took %s: %v", id, err)
		}
	}
}
