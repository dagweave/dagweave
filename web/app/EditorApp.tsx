"use client";

import { useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { ReactFlowProvider } from "@xyflow/react";
import { FlowEditor } from "../src/App";
import { useAuth, type AuthMode } from "../src/useAuth";

type AuthUser = { id: string; email: string; emailVerified?: boolean; mfaEnabled?: boolean };
type Config = {
  authEnabled: boolean;
  githubOAuth: boolean;
  emailVerification: boolean;
  mfaEnabled: boolean;
};

type Props = {
  initialMode: AuthMode;
  initialUser: AuthUser | null;
  initialConfig: Config;
};

// The editor client island. React Flow + CodeMirror measure the DOM during
// render, so it must not run during SSR: the real tree sits behind a mount
// flag (equivalent to next/dynamic's ssr:false, which Next forbids inside the
// Server Component that renders this).
export default function EditorApp({ initialMode, initialUser, initialConfig }: Props) {
  const router = useRouter();
  // Seeded from the server render so there is no client boot flash. Session
  // transitions (login/logout/expiry) refresh the route so the server recomputes
  // the mode and swaps the login screen <-> editor.
  const auth = useAuth(
    { mode: initialMode, user: initialUser, githubOAuth: initialConfig.githubOAuth },
    () => router.refresh(),
  );

  const [mounted, setMounted] = useState(false);
  useEffect(() => setMounted(true), []);
  if (!mounted) return null;

  return (
    <ReactFlowProvider>
      <FlowEditor
        auth={auth}
        emailVerificationEnabled={initialConfig.emailVerification}
        mfaEnabled={initialConfig.mfaEnabled}
      />
    </ReactFlowProvider>
  );
}
