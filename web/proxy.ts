import { NextResponse, type NextRequest } from "next/server";

// The app shell's response headers, all of them, in one place.
//
// script-src gets a per-request nonce and no 'unsafe-inline'. Next's hydration
// payload and the theme bootstrap in app/layout.tsx are both inline scripts,
// and a nonce lets in those two and nothing else. Next digs the nonce back out
// of the request's own CSP header, so the policy is set on the request too, and
// app/layout.tsx reads it off x-nonce for the bootstrap tag. 'strict-dynamic'
// then lets the bundle runtime fetch its own chunks.
// Next 16 runs the proxy on Node.js, so ARTIFACT_ORIGIN is read from the running
// container, which a self-hosted install needs to name its own origin. The api reads
// the same variable and the two have to agree, or the frame is refused with no clue why.
const ARTIFACT_ORIGIN = (process.env.ARTIFACT_ORIGIN || "https://dagweaveusercontent.com").replace(/\/+$/, "");

function policy(nonce: string): string {
  return [
    "default-src 'self'",
    `script-src 'self' 'nonce-${nonce}' 'strict-dynamic'`,
    // React Flow writes pan transforms into style attributes; CodeMirror builds its theme <style> at runtime.
    "style-src 'self' 'unsafe-inline'",
    "font-src 'self'", // Inter ships from public/fonts, so no other origin needs naming
    "img-src 'self' data:", // the TOTP enrolment QR arrives as a base64 PNG
    // Where artifact bytes are framed. Without it this falls back to default-src 'self' and the viewer never loads; img-src stays as it is because images render inside that frame too.
    `frame-src ${ARTIFACT_ORIGIN}`,
    "connect-src 'self'",
    "object-src 'none'",
    "base-uri 'none'",
    "form-action 'self'",
    // Nothing embeds this app, and no X-Frame-Options beside it: browsers ignore that once this is here.
    "frame-ancestors 'none'",
  ].join("; ");
}

// Headers naming a client IP. Next never sees the transport peer, so relaying
// the caller's own claim to the Go API would let a curl -H 'X-Forwarded-For:'
// pick its own rate-limit bucket.
const CLIENT_IP_CLAIMS = ["x-forwarded-for", "x-real-ip", "forwarded"];

export function proxy(request: NextRequest) {
  const requestHeaders = new Headers(request.headers);
  for (const claim of CLIENT_IP_CLAIMS) requestHeaders.delete(claim);

  // /api/* answers with the Go middleware's own headers, so stripping is the whole job here.
  if (request.nextUrl.pathname.startsWith("/api/")) {
    return NextResponse.next({ request: { headers: requestHeaders } });
  }

  const nonce = btoa(crypto.randomUUID());
  const csp = policy(nonce);

  requestHeaders.set("x-nonce", nonce);
  requestHeaders.set("content-security-policy", csp);

  const response = NextResponse.next({ request: { headers: requestHeaders } });
  response.headers.set("content-security-policy", csp);
  response.headers.set("x-content-type-options", "nosniff");
  // Ignored by a browser over plain http, so the dev path pays nothing for it.
  response.headers.set("strict-transport-security", "max-age=31536000; includeSubDomains");
  // /reset and /verify carry their token in the query, so a full referrer must not leave the origin.
  response.headers.set("referrer-policy", "strict-origin-when-cross-origin");
  // publickey-credentials-* stay unnamed: unlisted keeps the default, denied breaks passkeys.
  response.headers.set(
    "permissions-policy",
    "accelerometer=(), camera=(), display-capture=(), geolocation=(), gyroscope=(), magnetometer=(), microphone=(), payment=(), usb=()",
  );
  return response;
}

// Everything, /api/* included: the rewrite to the Go API is the one path where
// a stale forwarding header does real damage, so it cannot be the one skipped.
export const config = {
  matcher: ["/:path*"],
};
