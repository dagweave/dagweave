import { RELATION_LABEL } from "./ShareModal";
import type { AuditEvent, DispatchRole } from "./types";

export const DISPATCH_ROLE_LABEL: Record<DispatchRole, string> = {
  owner: "Owners only",
  admin: "Admins and above",
  editor: "Editors and above",
};

const ROLE_WORD: Record<string, string> = { owner: "Owner", admin: "Admin", editor: "Editor", viewer: "Viewer" };

function str(d: unknown, k: string): string {
  const v = d && typeof d === "object" ? (d as Record<string, unknown>)[k] : undefined;
  return typeof v === "string" ? v : "";
}

// A bare instance id reads as part of the path, so it always says what it is.
export function argoInstance(id: string | undefined): string {
  return id ? ` (Argo instance ${id})` : "";
}

// The cluster and namespace, with the Argo instance when the row has one.
function dispatchPlace(d: unknown): string {
  const cluster = str(d, "clusterName");
  return cluster && `${cluster} / ${str(d, "namespace") || "the whole cluster"}${argoInstance(str(d, "argoInstanceId"))}`;
}

function list(d: unknown, k: string): string {
  const v = d && typeof d === "object" ? (d as Record<string, unknown>)[k] : undefined;
  return Array.isArray(v) ? v.join(", ") : "";
}

function role(v: string): string {
  return ROLE_WORD[v] ?? v;
}

function level(v: string): string {
  return (RELATION_LABEL as Record<string, string>)[v] ?? v;
}

// An event's own details. The server puts them one level down when a proxy it does not trust
// forwarded the request, and again when an admin was impersonating somebody.
export function detailsOf(e: AuditEvent): Record<string, unknown> {
  let d: Record<string, unknown> = isRecord(e.details) ? e.details : {};
  while (("unverifiedForwardedFor" in d || "impersonatedUserId" in d) && isRecord(d.details)) d = d.details;
  return d;
}

// Why a share changed hands or was deleted without anybody editing it.
const SHARE_REASON: Record<string, string> = {
  member_removed: ", because they were removed from the team",
  not_a_member: ", because they had already left the team",
  waiting_permission_handed_over: ", because it was handed over to someone else",
};

function handedOver(d: unknown): string {
  const from = str(d, "fromEmail") || (str(d, "fromUserId") && "someone who left");
  return from ? `, handed over from ${from}` : "";
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return !!v && typeof v === "object" && !Array.isArray(v);
}

// A row as a sentence, built from the names the event recorded. "" when the row
// carries none (an older row), and the viewer then shows what it always did.
export function auditSentence(e: AuditEvent): string {
  const d = detailsOf(e);
  const grantee = str(d, "granteeEmail") || str(d, "granteeGroupName");
  const object = str(d, "objectName") || str(d, "name");
  const denied = e.outcome === "denied" ? " (refused)" : "";
  switch (e.action) {
    case "workflow.update": {
      const parts: string[] = [];
      for (const [word, key] of [["added", "stepsAdded"], ["removed", "stepsRemoved"], ["changed", "stepsChanged"]] as const) {
        const names = list(d, key);
        if (!names) continue;
        // Only the first of them needs to say that these are steps.
        const label = parts.length ? word[0].toUpperCase() + word.slice(1) : `Steps ${word}`;
        parts.push(`${label}: ${names}.`);
      }
      const other = list(d, "changed");
      if (other) parts.push(`${parts.length ? "Also changed" : "Changed"}: ${other}.`);
      if (parts.length && object) parts.unshift(`Updated ${object}.`);
      return parts.length ? `${parts.join(" ")}${denied}` : "";
    }
    case "run.resume":
    case "run.terminate": {
      const steps = str(d, "steps");
      if (!steps) return "";
      const where = e.objectName ? ` in ${e.objectName}` : "";
      return `${e.action === "run.resume" ? "Approved" : "Rejected"} ${steps}${where}${denied}`;
    }
    case "group.member.add":
    case "group.member.remove": {
      const email = str(d, "email");
      const group = str(d, "name");
      if (!email || !group) return "";
      const who = str(d, "inviteId") ? `${email} (invited)` : email;
      return e.action === "group.member.add"
        ? `Added ${who} to the group ${group}${denied}`
        : `Removed ${who} from the group ${group}${denied}`;
    }
    case "team.member.role": {
      const email = str(d, "email") || (e.objectName ?? "");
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
        ? `Shared ${object} with ${grantee} as ${level(rel)}${handedOver(d)}${denied}`
        : `Stopped sharing ${object} with ${grantee}${SHARE_REASON[str(d, "reason")] ?? ""}${denied}`;
    }
    case "scope.grant":
    case "scope.revoke": {
      const place = dispatchPlace(d);
      const toRole = str(d, "granteeRole");
      if (!(grantee || toRole) || !place) return "";
      // "Let Owners only dispatch" reads as shutting everyone else out, so a role goes last.
      if (toRole) {
        const label = (DISPATCH_ROLE_LABEL as Record<string, string>)[toRole] ?? toRole;
        return e.action === "scope.grant"
          ? `Granted dispatch to ${place} to ${label}${denied}`
          : `Revoked dispatch to ${place} from ${label}${denied}`;
      }
      return e.action === "scope.grant"
        ? `Let ${grantee} dispatch to ${place}${handedOver(d)}${denied}`
        : `Stopped ${grantee} dispatching to ${place}${SHARE_REASON[str(d, "reason")] ?? ""}${denied}`;
    }
    case "scope.keep": {
      const place = dispatchPlace(d);
      if (!grantee || !place) return "";
      return `Kept dispatch to ${place} for ${grantee} after they left, because a trigger needs it${denied}`;
    }
    case "connector.delete":
      return str(d, "name") ? `Removed cluster ${str(d, "name")}${denied}` : "";
    default:
      return "";
  }
}
