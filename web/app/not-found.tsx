import type { Metadata } from "next";
import { Logo } from "../src/Logo";

export const metadata: Metadata = { title: "Page not found · Dagweave" };

// Next answers a path with no page behind it with a real 404 and renders this.
// An unknown workflow or run id is not that: those routes load the app, which asks
// the API and shows its own card.
export default function NotFound() {
  return (
    <div className="state-page">
      <header className="topbar state-topbar">
        <a href="/" className="state-brand">
          <Logo className="brand-logo" />
          <span>dagweave</span>
        </a>
      </header>
      <main className="state-card">
        <h1>We couldn&apos;t find that page</h1>
        <p>The link may be out of date, or the page was moved.</p>
        <a className="primary state-action" href="/">
          Back to editor
        </a>
      </main>
    </div>
  );
}
