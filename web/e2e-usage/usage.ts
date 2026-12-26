import { derivePortBase } from "../playwright.config";

// A pair of its own: LOKI_URL adds the Log storage pane, which the authed specs must not have.
const PORT_BASE = derivePortBase(`${process.cwd()}:usage`);
export const USAGE_API_PORT = PORT_BASE;
export const USAGE_WEB_PORT = PORT_BASE + 1;
