package auth

import (
	"context"
	"errors"
	"testing"
)

// An account deletion that drops a user row but leaves an index behind must not
// turn that index into a sign-in as the zero User. Its empty id is an owner too.
func TestMemoryLookupsRefuseAnIndexWithNoUserRow(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	u := User{ID: "u-gone", Email: "gone@example.com"}
	if err := m.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := m.LinkIdentity(ctx, u.ID, ProviderGitHub, "gh-gone"); err != nil {
		t.Fatalf("LinkIdentity: %v", err)
	}
	delete(m.users, u.ID)

	if got, err := m.UserByEmail(ctx, u.Email); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("UserByEmail on an index with no row = %+v, %v; want ErrUserNotFound", got, err)
	}
	if got, err := m.UserByIdentity(ctx, ProviderGitHub, "gh-gone"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("UserByIdentity on an index with no row = %+v, %v; want ErrUserNotFound", got, err)
	}
}
