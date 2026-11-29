package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"
)

// errUnreachable marks an identity provider that did not answer, as against one that answered with something wrong.
var errUnreachable = errors.New("the identity provider could not be reached")

// unreachable wraps a transport error or a 5xx answer, so boot can tell an outage from a wrong setting.
func unreachable(err error) error { return fmt.Errorf("%w (%w)", err, errUnreachable) }

// bootProvider is a provider named in the environment. It goes live once its identity provider answers.
type bootProvider struct {
	wanted bool
	p      OAuthProvider
	err    error
}

// providerRetryWait is the first wait before trying an unreachable identity provider again. It doubles to a minute.
var providerRetryWait = 5 * time.Second

// StartOIDC builds the provider OIDC_ISSUER names. A wrong setting is returned, so the server stops at boot.
// An issuer that does not answer leaves the button off and is tried again in the background.
func (a *Auth) StartOIDC(ctx context.Context, c OIDCConfig) error {
	return a.startBoot(ctx, &a.envOIDC, "oidc", func(ctx context.Context) (OAuthProvider, error) { return NewOIDC(ctx, c) })
}

// StartSAML is StartOIDC for SAML_IDP_METADATA_URL.
func (a *Auth) StartSAML(ctx context.Context, c SAMLConfig) error {
	return a.startBoot(ctx, &a.samlBoot, "saml", func(ctx context.Context) (OAuthProvider, error) { return NewSAML(ctx, c) })
}

func (a *Auth) startBoot(ctx context.Context, b *bootProvider, name string, build func(context.Context) (OAuthProvider, error)) error {
	try := func(ctx context.Context) error {
		p, err := build(ctx)
		a.bootMu.Lock()
		b.wanted, b.p, b.err = true, p, err
		a.bootMu.Unlock()
		return err
	}
	if err := try(ctx); err != nil {
		if !errors.Is(err, errUnreachable) {
			return err
		}
		log.Printf("WARNING: %s sign-in is off until its identity provider answers: %v", name, err)
		go retryProvider(ctx, name, try)
	}
	return nil
}

// bootErr is why a provider named in the environment is not live, nil when it is.
func (a *Auth) bootErr(b *bootProvider) error {
	a.bootMu.RLock()
	defer a.bootMu.RUnlock()
	return b.err
}

// StartInstanceOIDC puts the setup page's enforced client live, trying again in the background while its issuer does not answer.
func (s *Server) StartInstanceOIDC(ctx context.Context) error {
	try := func(ctx context.Context) error {
		err := s.LoadInstanceOIDC(ctx)
		s.Auth.oidcMu.Lock()
		s.Auth.oidcLiveErr = err
		s.Auth.oidcMu.Unlock()
		return err
	}
	err := try(ctx)
	if errors.Is(err, errUnreachable) {
		log.Printf("WARNING: setup-page oidc sign-in is off until its identity provider answers: %v", err)
		go retryProvider(ctx, "setup-page oidc", try)
		return nil
	}
	return err
}

// retryProvider calls try with a growing wait until it succeeds or ctx ends.
func retryProvider(ctx context.Context, name string, try func(context.Context) error) {
	wait := providerRetryWait
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		err := try(ctx)
		if err == nil {
			log.Printf("%s sign-in is on: its identity provider answered", name)
			return
		}
		log.Printf("WARNING: %s sign-in is still off: %v", name, err)
		wait = min(wait*2, time.Minute)
	}
}
