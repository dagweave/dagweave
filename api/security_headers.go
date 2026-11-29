package api

import "net/http"

// The API answers with JSON, redirects and ConnectRPC frames, never with a
// document, so it needs nothing: a reply that somehow reached a browser as HTML
// could still not fetch a thing, and nobody can frame it. X-Frame-Options is
// not sent beside frame-ancestors, because browsers ignore it once this is present.
//
// nosniff matters most. Every reply declares its own Content-Type
// and none of them are executable, so refusing to let a browser guess otherwise
// keeps a JSON body from ever counting as script-src 'self'.
const apiCSP = "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// A browser ignores HSTS arriving over plain http, so sending it unconditionally
// costs the dev path nothing. includeSubDomains covers sibling subdomains, which
// could otherwise plant or read the session cookie, and a
// subdomain that cannot be reached over http is one fewer place to do it from.
const apiHSTS = "max-age=31536000; includeSubDomains"

// The API hands out no documents and follows no links, so there is no referrer
// worth sending anywhere. The reset and verification links carry their token in
// the query string, and this is the layer that redirects.
const apiReferrerPolicy = "no-referrer"

// Nothing here is a page, so every powerful feature is denied outright. The
// passkey features (publickey-credentials-get/create) are left unnamed on
// purpose: an unlisted feature keeps its default allowlist, and denying them
// would break WebAuthn.
const apiPermissionsPolicy = "accelerometer=(), camera=(), display-capture=(), geolocation=(), gyroscope=(), magnetometer=(), microphone=(), payment=(), usb=()"

// Mounted once in OuterHandler, so the webhook receivers and the connector RPC
// get these too, not just /api.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", apiCSP)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Strict-Transport-Security", apiHSTS)
		w.Header().Set("Referrer-Policy", apiReferrerPolicy)
		w.Header().Set("Permissions-Policy", apiPermissionsPolicy)
		next.ServeHTTP(w, r)
	})
}
