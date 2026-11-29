// Account resolution for social logins, shared by GitHub and Google. The link half
// writes the provider identity onto the existing account, so the next sign-in
// resolves by identity instead of hitting ErrEmailTaken again.
package auth

import (
	"context"
	"errors"
)

// ErrOAuthEmailUnverified is the one refusal in here a caller can act on, and a sentinel so the status can say so.
var ErrOAuthEmailUnverified = errors.New("Confirm your email address with GitHub or Google first, then sign in again.")

// ProviderGitHub names GitHub accounts, backfilled from users.github_id.
const ProviderGitHub = "github"

// ProviderGoogle names a Google account, whether it signed in socially or through a team's SSO connection.
const ProviderGoogle = "google"

// ProviderOIDC names an account at the deployment's own OpenID Connect provider.
const ProviderOIDC = "oidc"

// ProviderSAML names an account at the deployment's own SAML 2.0 identity provider.
const ProviderSAML = "saml"

// LinkOrCreateOAuthUser returns the account this identity signs into, creating a
// passwordless one if the identity is new. An existing account with the same
// address is returned with the identity linked onto it, so somebody's password
// login and their social login stay one identity. The caller issues the session.
//
// created reports whether this call minted the account, which only the create
// branch can answer: from the outside a first sign-in and a thousandth return the
// same user. Without it a social signup is unrecordable, because the caller has
// nothing to tell the two apart by.
func LinkOrCreateOAuthUser(ctx context.Context, store Store, provider, providerUserID, email string) (u User, created bool, err error) {
	if provider == "" || providerUserID == "" {
		return User{}, false, errors.New("auth: empty oauth provider or identity")
	}
	email = NormalizeEmail(email)
	if u, err := store.UserByIdentity(ctx, provider, providerUserID); err == nil {
		return u, false, nil
	} else if !errors.Is(err, ErrUserNotFound) {
		return User{}, false, err
	}
	// An empty address means the provider would not confirm it, and both a new account and a link need one.
	if email == "" {
		return User{}, false, ErrOAuthEmailUnverified
	}
	id, err := NewUserID()
	if err != nil {
		return User{}, false, err
	}
	// The provider attests the address, so the account is minted verified and the onboarding gate never applies.
	u = User{ID: id, Email: email, EmailVerified: true} // no password: this account has only the social login
	err = store.CreateUser(ctx, u)
	if errors.Is(err, ErrEmailTaken) {
		// A link onto an account somebody already had, so nothing was created here.
		linked, err := linkToExisting(ctx, store, provider, providerUserID, email)
		return linked, false, err
	}
	if err != nil {
		return User{}, false, err
	}
	// A failure here leaves an account with no identity, which the next sign-in
	// repairs down the ErrEmailTaken branch. The row is still a row, so created
	// stays true and the caller records it before it reports the failure.
	if err := store.LinkIdentity(ctx, u.ID, provider, providerUserID); err != nil {
		return u, true, err
	}
	return u, true, nil
}

// ErrNoAccount is LinkOAuthUser's refusal: nobody has an account at this address, and this deployment does not make one on sign-in.
var ErrNoAccount = errors.New("auth: no account for this address")

// LinkOAuthUser is LinkOrCreateOAuthUser for a deployment with signup closed. A
// known identity, or an address somebody already has, signs in exactly as it
// would there; anything else is ErrNoAccount and nothing is written.
func LinkOAuthUser(ctx context.Context, store Store, provider, providerUserID, email string) (User, error) {
	if provider == "" || providerUserID == "" {
		return User{}, errors.New("auth: empty oauth provider or identity")
	}
	if u, err := store.UserByIdentity(ctx, provider, providerUserID); err == nil {
		return u, nil
	} else if !errors.Is(err, ErrUserNotFound) {
		return User{}, err
	}
	email = NormalizeEmail(email)
	if email == "" {
		return User{}, ErrOAuthEmailUnverified
	}
	u, err := linkToExisting(ctx, store, provider, providerUserID, email)
	if errors.Is(err, ErrUserNotFound) {
		return User{}, ErrNoAccount
	}
	return u, err
}

// linkToExisting signs an identity into the account that already owns its
// address. An account already linked to a different identity at the same
// provider keeps that link: two provider accounts claiming one address is a
// separate question, and overwriting is not an answer to it.
func linkToExisting(ctx context.Context, store Store, provider, providerUserID, email string) (User, error) {
	existing, err := store.UserByEmail(ctx, email)
	if err != nil {
		return User{}, err
	}
	if err := store.LinkIdentity(ctx, existing.ID, provider, providerUserID); err != nil {
		return User{}, err
	}
	// The same attestation that mints a new account verified.
	if !existing.EmailVerified {
		if v, ok := store.(interface {
			SetEmailVerified(context.Context, string) error
		}); ok {
			if err := v.SetEmailVerified(ctx, existing.ID); err != nil {
				return User{}, err
			}
		}
	}
	return store.UserByID(ctx, existing.ID)
}
