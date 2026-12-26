package main

import (
	"fmt"
	"log"
	"strings"
)

// Four people in the Demo team with different roles, and one newcomer whose own
// team is empty, for someone trying the app for the first time.
func accountsAndTeams(c *client, adminEmail, adminPassword string) error {
	for _, a := range append(accounts, account{Email: newcomer, Password: "dagweave-demo"}) {
		anon := newClient(c.base, "")
		err := anon.do("POST", "/api/auth/signup", map[string]string{"email": a.Email, "password": a.Password}, nil)
		if err != nil && !strings.Contains(err.Error(), "409") {
			return fmt.Errorf("sign up %s: %w", a.Email, err)
		}
	}
	admin := newClient(c.base, "")
	if err := admin.do("POST", "/api/auth/login", map[string]string{"email": adminEmail, "password": adminPassword}, nil); err != nil {
		return fmt.Errorf("log in as %s: %w", adminEmail, err)
	}
	var teams struct {
		Teams []struct{ ID, Name string }
	}
	if err := admin.do("GET", "/api/teams", nil, &teams); err != nil {
		return err
	}
	var demo string
	for _, t := range teams.Teams {
		if t.Name == "Demo" {
			demo = t.ID
		}
	}
	if demo == "" {
		return fmt.Errorf("no Demo team among %v", teams)
	}
	for _, a := range accounts {
		err := admin.do("POST", "/api/teams/"+demo+"/members", map[string]string{"email": a.Email, "role": a.Role}, nil)
		if err != nil && !strings.Contains(err.Error(), "409") {
			return fmt.Errorf("add %s to Demo: %w", a.Email, err)
		}
		log.Printf("added %s to Demo as %s", a.Email, a.Role)
		// People seeded before an add set their landing team still sit on their own; this moves them, and is a no-op for the rest.
		member := newClient(c.base, "")
		if err := member.do("POST", "/api/auth/login", map[string]string{"email": a.Email, "password": a.Password}, nil); err != nil {
			return fmt.Errorf("log in as %s: %w", a.Email, err)
		}
		if err := member.do("POST", "/api/teams/switch", map[string]string{"teamId": demo}, nil); err != nil {
			return fmt.Errorf("land %s in Demo: %w", a.Email, err)
		}
	}
	return nil
}
