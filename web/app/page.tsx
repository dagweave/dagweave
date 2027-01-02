import { cookies } from "next/headers";
import { AuthScreen } from "../src/AuthScreen";
import { resolveBoot } from "./boot";
import EditorApp from "./EditorApp";

// Server-to-server base for the boot fetches. The browser never sees this; it
// talks to /api same-origin (proxied by the rewrite in next.config.ts).
const API_INTERNAL_BASE = process.env.API_INTERNAL_BASE ?? "http://localhost:8080";

// SSR-first core: resolve auth + config on the server (forwarding the caller's
// cookies) so the first paint is correct with no client boot flash.
export default async function Home({ searchParams }: { searchParams: Promise<{ forgot?: string }> }) {
  const cookieHeader = (await cookies()).toString();
  const boot = await resolveBoot(API_INTERNAL_BASE, {
    Cookie: cookieHeader,
    "X-Requested-With": "dagweave",
  });

  // The login/signup page ships as server-rendered HTML (the real SSR win) and
  // hydrates in place.
  if (boot.mode === "anon") {
    // /reset sends an expired link here with ?forgot=1, straight to asking for a new one.
    const forgot = (await searchParams).forgot !== undefined;
    return <AuthScreen initialConfig={boot.config} configFailed={boot.configFailed} startInReset={forgot} signedOut={boot.signedOut} />;
  }

  // The editor is a client-only island (React Flow + CodeMirror measure the DOM
  // and cannot server-render). EditorApp gates its own mount to skip SSR.
  return (
    <EditorApp
      initialMode={boot.mode}
      initialUser={boot.user}
      initialConfig={boot.config}
    />
  );
}
