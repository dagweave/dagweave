import { headers } from "next/headers";
import type { ReactNode } from "react";
import "../src/index.css";
import "../src/App.css";
import "@xyflow/react/dist/style.css";

// No-FOUC theme bootstrap: apply the persisted (or system) theme to <html>
// before first paint. Mirrors the logic in src/useTheme.ts. Copied verbatim from
// the old index.html so a page load never flashes the wrong theme.
const themeScript = `(function () {
  try {
    var m = localStorage.getItem("wf-theme");
    if (m !== "light" && m !== "dark") {
      m = window.matchMedia("(prefers-color-scheme: dark)").matches
        ? "dark"
        : "light";
    }
    document.documentElement.dataset.theme = m;
    document.documentElement.style.colorScheme = m;
  } catch (e) {}
})();`;

export default async function RootLayout({ children }: { children: ReactNode }) {
  // Reading the nonce is also what stops these routes prerendering at build time.
  const nonce = (await headers()).get("x-nonce") ?? undefined;
  return (
    // data-theme is a server-side default the inline script overrides before
    // paint; suppressHydrationWarning silences the expected mismatch.
    <html lang="en" data-theme="light" style={{ colorScheme: "light" }} suppressHydrationWarning>
      <head>
        <meta charSet="UTF-8" />
        {/* Inter's @font-face rules live in src/index.css and its files in public/fonts.
            The app's default stack keeps system-ui first, so Inter only takes effect
            where a rule opts in (the pre-auth screens); the editor is unaffected. */}
        <link rel="icon" type="image/svg+xml" href="/favicon.svg" />
        <link rel="icon" type="image/png" sizes="32x32" href="/favicon-32.png" />
        <link rel="icon" type="image/png" sizes="16x16" href="/favicon-16.png" />
        <link rel="shortcut icon" href="/favicon.ico" />
        <link rel="apple-touch-icon" href="/apple-touch-icon.png" />
        <meta name="viewport" content="width=device-width, initial-scale=1.0" />
        <title>Dagweave</title>
        {/* Browsers blank the nonce attribute after parsing, so hydration reads "" and cries wolf. */}
        <script
          nonce={nonce}
          suppressHydrationWarning
          dangerouslySetInnerHTML={{ __html: themeScript }}
        />
      </head>
      <body>{children}</body>
    </html>
  );
}
