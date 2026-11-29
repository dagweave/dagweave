// The only place an e2e stub gets artifact headers from. The set is generated
// from a real response by api/artifact_headers_fixture_test.go, which goes red
// if the handler grows a header this has not got, so a spec cannot frame
// an artifact under a weaker policy than production serves.
import { ARTIFACT_APP_ORIGIN, ARTIFACT_HEADERS } from "./artifact-headers.generated";

// contentType is for the types the handler downloads and does not render, which
// is how the PDF spec asks a viewer what it does. Leaving sandbox out keeps the
// handler's own directive; null takes it out of the policy altogether.
export function artifactHeaders(
  appOrigin: string,
  opts: { contentType?: string; sandbox?: string | null } = {},
): Record<string, string> {
  const headers = { ...ARTIFACT_HEADERS };
  headers["content-security-policy"] = policy(
    headers["content-security-policy"],
    appOrigin,
    opts.sandbox,
  );
  if (opts.contentType) headers["content-type"] = opts.contentType;
  return headers;
}

// frame-ancestors names the app, which in a browser test is whatever port this
// run got.
function policy(csp: string, appOrigin: string, sandbox: string | null | undefined): string {
  return csp
    .split("; ")
    .flatMap((directive) => {
      if (!directive.startsWith("sandbox") || sandbox === undefined) return [directive];
      return sandbox === null ? [] : [`sandbox ${sandbox}`];
    })
    .join("; ")
    .replaceAll(ARTIFACT_APP_ORIGIN, appOrigin);
}
