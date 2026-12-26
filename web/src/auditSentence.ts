import { RELATION_LABEL } from "./ShareModal";
import type { AuditEvent } from "./types";

const ROLE_WORD: Record<string, string> = { owner: "Owner", admin: "Admin", editor: "Editor", viewer: "Viewer" };

function str(d: unknown, k: string): string {
  const v = d && typeof d === "object" ? (d as Record<string, unknown>)[k] : undefined;
  return typeof v === "string" ? v : "";
}

function role(v: string): string {
  return ROLE_WORD[v] ?? v;
}

function level(v: string): string {
  return (RELATION_LABEL as Record<string, string>)[v] ?? v;
}

// A row as a sentence, built from the names the event recorded. "" when the row
// carries none (an older row), and the viewer then shows what it always did.
export function auditSentence(e: AuditEvent): string {
  const d = e.details;
  const grantee = str(d, "granteeEmail") || str(d, "granteeGroupName");
  const object = str(d, "objectName") || str(d, "name");
  const denied = e.outcome === "denied" ? " (refused)" : "";
  switch (e.action) {
    case "team.member.role": {
      const email = str(d, "email");
      const to = str(d, "to") || str(d, "role");
      if (!email || !to) return "";
      const from = str(d, "from");
      return from
        ? `Changed ${email} from ${role(from)} to ${role(to)}${denied}`
        : `Changed ${email} to ${role(to)}${denied}`;
    }
    case "grant.create":
    case "grant.revoke": {
      const rel = str(d, "relation");
      if (!grantee || !object || !rel) return "";
      return e.action === "grant.create"
        ? `Shared ${object} with ${grantee} as ${level(rel)}${denied}`
        : `Stopped sharing ${object} with ${grantee}${denied}`;
    }
    case "scope.grant":
    case "scope.revoke": {
      const cluster = str(d, "clusterName");
      if (!grantee || !cluster) return "";
      const ns = str(d, "namespace") || "the whole cluster";
      return e.action === "scope.grant"
        ? `Let ${grantee} dispatch to ${cluster} / ${ns}${denied}`
        : `Stopped ${grantee} dispatching to ${cluster} / ${ns}${denied}`;
    }
    case "connector.delete":
      return str(d, "name") ? `Removed cluster ${str(d, "name")}${denied}` : "";
    default:
      return "";
  }
}
