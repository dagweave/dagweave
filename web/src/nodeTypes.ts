import type { NodeType } from "./types";

// Fallback node-type metadata used when GET /api/node-types is unreachable.
// Every label here must match the registry's own Label(), because a reader who
// hits the fallback should not see a different name for the same node. run-script
// read "Run Script" while registry/runscript.go has always said "Script".
export const FALLBACK_NODE_TYPES: NodeType[] = [
  {
    typeId: "git-checkout",
    label: "Git checkout",
    podBased: true,
    ports: {
      inputs: [],
      outputs: [{ name: "repo", type: "artifact" }],
    },
    configSchema: {
      type: "object",
      properties: {
        url: { type: "string", title: "Repository URL" },
        ref: { type: "string", title: "Ref", default: "main" },
      },
      required: ["url"],
    },
  },
  {
    typeId: "run-script",
    label: "Script",
    podBased: true,
    ports: {
      inputs: [{ name: "repo", type: "artifact" }],
      outputs: [{ name: "repo", type: "artifact" }],
    },
    configSchema: {
      type: "object",
      properties: {
        script: { type: "string", title: "Script" },
      },
      required: ["script"],
    },
  },
  {
    typeId: "git-commit-push",
    label: "Git commit & push",
    podBased: true,
    ports: {
      inputs: [{ name: "repo", type: "artifact" }],
      outputs: [],
    },
    configSchema: {
      type: "object",
      properties: {
        message: { type: "string", title: "Commit message" },
      },
      required: ["message"],
    },
  },
];
