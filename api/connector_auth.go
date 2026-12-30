package api

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/golang-jwt/jwt/v5"

	"github.com/dagweave/dagweave/store"
)

// connectorAudience is the JWT `aud` claim required on every connector bearer
// assertion. It must match what the connector's TokenSource stamps.
const connectorAudience = "dagweave-connector"

// connectorLeeway is the clock-skew tolerance on iat/exp validation. 30s covers
// ordinary NTP drift between the connector and dagweave.
const connectorLeeway = 30 * time.Second

// connectorIDCtxKey is the context key under which the bearer interceptor stashes
// the authenticated connector id. It is a distinct unexported type so it cannot
// collide with any other context value.
type connectorIDCtxKey struct{}

// ConnectorIDFromContext returns the connector id the bearer interceptor
// authenticated for this request, if any. D1b handlers use it as the trusted
// identity and reject any request-body connector_id that disagrees.
func ConnectorIDFromContext(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(connectorIDCtxKey{}).(string)
	return id, ok
}

func contextWithConnectorID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, connectorIDCtxKey{}, id)
}

// bearerInterceptor authenticates ConnectorService RPCs (Commands, ReportStatus,
// Heartbeat) by an `Authorization: Bearer &lt;jwt&gt;` header. The JWT is an EdDSA
// assertion carrying sub=connector_id, aud, and exp; the interceptor pins the
// algorithm to EdDSA, requires the audience and expiry, loads the connector's
// bound public key, and verifies the signature against it. On success the
// connector id is placed in the request context; on any failure the RPC is
// rejected with CodeUnauthenticated. A verified assertion is then spent by its
// jti, so presenting the same one twice fails however short the TTL is.
//
// It is applied to the ConnectorService handler only, never EnrollmentService,
// which bootstraps a connector that has no assertion yet.
type bearerInterceptor struct {
	connectors store.ConnectorStore
	now        func() time.Time // injectable for tests; nil means time.Now
	// localGate turns away a machine whose owner has left the team, has a role that can't run workflows or has gone past its single sign-on limit; nil lets everyone in.
	localGate func(context.Context, store.Connector) error
}

func newBearerInterceptor(connectors store.ConnectorStore) *bearerInterceptor {
	return &bearerInterceptor{connectors: connectors}
}

func (i *bearerInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		id, err := i.admit(ctx, req.Header().Get("Authorization"))
		if err != nil {
			return nil, err
		}
		return next(contextWithConnectorID(ctx, id), req)
	}
}

// WrapStreamingClient is a no-op: this interceptor is server-side only.
func (i *bearerInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (i *bearerInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		id, err := i.admit(ctx, conn.RequestHeader().Get("Authorization"))
		if err != nil {
			return err
		}
		return next(contextWithConnectorID(ctx, id), conn)
	}
}

// authenticate parses and verifies the bearer assertion in an Authorization
// header value, returning the verified connector id or a CodeUnauthenticated
// error. Verification is two-phase: the subject is read from the token, the
// connector's stored public key is looked up, and the signature/aud/exp are
// verified against it.
func (i *bearerInterceptor) authenticate(authHeader string) (string, error) {
	c, err := i.verify(authHeader)
	return c.ID, err
}

// admit authenticates, then turns away a machine localGate refuses.
func (i *bearerInterceptor) admit(ctx context.Context, authHeader string) (string, error) {
	c, err := i.verify(authHeader)
	if err != nil {
		return "", err
	}
	if i.localGate != nil {
		if err := i.localGate(ctx, c); err != nil {
			return "", connect.NewError(connect.CodePermissionDenied, err)
		}
	}
	return c.ID, nil
}

func (i *bearerInterceptor) verify(authHeader string) (store.Connector, error) {
	c, claims, err := verifyConnectorAssertion(i.connectors, authHeader, connectorAudience, i.now)
	if err != nil {
		return store.Connector{}, connect.NewError(connect.CodeUnauthenticated, err)
	}
	if err := i.spendJTI(claims); err != nil {
		return store.Connector{}, err
	}
	return c, nil
}

// verifyConnectorAssertion checks a Bearer assertion against the bound public key
// of the connector its subject names, for one audience, and returns the connector
// row with the claims. Two surfaces authenticate a cluster, the ConnectRPC
// channel and log ingest. They ask for different audiences and do different things
// afterwards, but everything that decides whether the signature is real lives here
// so the two cannot drift apart, the algorithm pinning most of all, since leaving
// that to the token is how a verifier is talked into `alg: none`.
//
// It hands back the connector and not just its id so the caller can resolve the
// owning team without a second lookup that a revocation could land between.
func verifyConnectorAssertion(connectors store.ConnectorStore, authHeader, audience string, now func() time.Time) (store.Connector, *jwt.RegisteredClaims, error) {
	raw, ok := strings.CutPrefix(authHeader, "Bearer ")
	if !ok || strings.TrimSpace(raw) == "" {
		return store.Connector{}, nil, errors.New("missing bearer token")
	}

	var c store.Connector
	claims := &jwt.RegisteredClaims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		sub, err := claims.GetSubject()
		if err != nil {
			return nil, fmt.Errorf("read subject: %w", err)
		}
		c, err = connectors.GetConnectorByID(sub)
		if err != nil {
			return nil, fmt.Errorf("unknown connector %q: %w", sub, err)
		}
		if len(c.PublicKey) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("connector %q has no bound key", sub)
		}
		return ed25519.PublicKey(c.PublicKey), nil
	},
		jwt.WithValidMethods([]string{"EdDSA"}),
		jwt.WithAudience(audience),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(connectorLeeway),
		jwt.WithTimeFunc(now),
	)
	if err != nil {
		return store.Connector{}, nil, err
	}
	return c, claims, nil
}

// spendJTI makes a verified assertion single-use. It runs after the signature
// check, so only a connector that holds the private key can put anything in the
// replay record. No jti means nothing to spend, so those are refused outright
// and not let through on expiry alone.
func (i *bearerInterceptor) spendJTI(claims *jwt.RegisteredClaims) error {
	if claims.ID == "" {
		return connect.NewError(connect.CodeUnauthenticated, errors.New("assertion has no jti"))
	}
	exp, err := claims.GetExpirationTime()
	if err != nil || exp == nil {
		return connect.NewError(connect.CodeUnauthenticated, errors.New("assertion has no expiry"))
	}
	// Verification accepts up to a leeway past exp, so the jti has to outlive it by the same margin.
	err = i.connectors.ConsumeAssertionJTI(claims.ID, claims.Subject, exp.Add(connectorLeeway))
	if errors.Is(err, store.ErrReplayedAssertion) {
		return connect.NewError(connect.CodeUnauthenticated, errors.New("assertion already used"))
	}
	if err != nil {
		return connect.NewError(connect.CodeUnavailable, fmt.Errorf("record assertion: %w", err))
	}
	return nil
}
