import type { ReactNode } from "react";

// Minimal line-icons for dagweave node types.
// Consistent visual language: 16x16 viewBox, currentColor stroke, no fill,
// 1.5 stroke width, round caps/joins, ~2px padding. Colorless: they inherit
// text color and work on light or dark backgrounds.

type IconProps = { className?: string };

const svgProps = {
  viewBox: "0 0 16 16",
  fill: "none",
  stroke: "currentColor",
  strokeWidth: 1.5,
  strokeLinecap: "round" as const,
  strokeLinejoin: "round" as const,
  width: 16,
  height: 16,
};

// git-checkout: branch + branch node with a downward "pull" arrow
function GitCheckout({ className }: IconProps): ReactNode {
  return (
    <svg className={className} aria-hidden="true" {...svgProps}>
      <circle cx="5" cy="3" r="1.5" />
      <circle cx="11" cy="3.5" r="1.5" />
      <path d="M11 5 C 11 7.4, 8 6, 5 7.6" />
      <path d="M5 4.5 V12.5" />
      <path d="M2.6 10.1 L5 12.5 L7.4 10.1" />
    </svg>
  );
}

// run-script: terminal window with a >_ prompt
function RunScript({ className }: IconProps): ReactNode {
  return (
    <svg className={className} aria-hidden="true" {...svgProps}>
      <rect x="2" y="3" width="12" height="10" rx="1.6" />
      <path d="M5 7 L7 8.6 L5 10.2" />
      <path d="M8.4 10.4 H11" />
    </svg>
  );
}

// git-commit-push: commit dot on a line, pushed upward
function GitCommitPush({ className }: IconProps): ReactNode {
  return (
    <svg className={className} aria-hidden="true" {...svgProps}>
      <circle cx="8" cy="9" r="2.4" />
      <path d="M8 6.6 V2.6" />
      <path d="M5.6 5 L8 2.6 L10.4 5" />
      <path d="M8 11.4 V13.6" />
    </svg>
  );
}

// http-request: globe with equator and meridians
function HttpRequest({ className }: IconProps): ReactNode {
  return (
    <svg className={className} aria-hidden="true" {...svgProps}>
      <circle cx="8" cy="8" r="6" />
      <path d="M2 8 H14" />
      <path d="M8 2 C 4.4 4.1, 4.4 11.9, 8 14" />
      <path d="M8 2 C 11.6 4.1, 11.6 11.9, 8 14" />
    </svg>
  );
}

// run-container: 3D cube
function RunContainer({ className }: IconProps): ReactNode {
  return (
    <svg className={className} aria-hidden="true" {...svgProps}>
      <path d="M8 2 L13.5 5 V11 L8 14 L2.5 11 V5 Z" />
      <path d="M2.5 5 L8 8 L13.5 5" />
      <path d="M8 8 V14" />
    </svg>
  );
}

// k8s-resource: helm/wheel: hexagon with hub and radiating spokes
function K8sResource({ className }: IconProps): ReactNode {
  return (
    <svg className={className} aria-hidden="true" {...svgProps}>
      <path d="M8 2 L13 5 V11 L8 14 L3 11 V5 Z" />
      <circle cx="8" cy="8" r="1.8" />
      <path d="M8 6.2 V2.6" />
      <path d="M9.54 7.07 L12.4 5.35" />
      <path d="M9.54 8.93 L12.4 10.65" />
      <path d="M8 9.8 V13.4" />
      <path d="M6.46 8.93 L3.6 10.65" />
      <path d="M6.46 7.07 L3.6 5.35" />
    </svg>
  );
}

// approval: check inside a circle
function Approval({ className }: IconProps): ReactNode {
  return (
    <svg className={className} aria-hidden="true" {...svgProps}>
      <circle cx="8" cy="8" r="6" />
      <path d="M5.2 8.2 L7 10 L10.8 6.1" />
    </svg>
  );
}

// container-set: two overlapping cubes (containers sharing a pod)
function ContainerSet({ className }: IconProps): ReactNode {
  return (
    <svg className={className} aria-hidden="true" {...svgProps}>
      <path d="M6 2 L10.5 4.4 V9.2 L6 11.6 L1.5 9.2 V4.4 Z" />
      <path d="M1.5 4.4 L6 6.8 L10.5 4.4" />
      <path d="M11 6.2 L14.5 8 V12 L11 13.8" />
      <path d="M9.6 12.3 L11 13 L11 9.2" />
    </svg>
  );
}

// plugin: puzzle piece
function Plugin({ className }: IconProps): ReactNode {
  return (
    <svg className={className} aria-hidden="true" {...svgProps}>
      <path d="M6 2.5 A1.3 1.3 0 0 1 8.6 2.5 V4 H11 V6.4 A1.3 1.3 0 0 0 11 9 H11 V11.5 H8.6 A1.3 1.3 0 0 1 6 11.5 V10 H3.6 V6.4 H5.1 A1.3 1.3 0 0 0 5.1 4 H3.6 V2.5 Z" />
    </svg>
  );
}

// default: generic graph node: circle with two connector stubs
function DefaultNode({ className }: IconProps): ReactNode {
  return (
    <svg className={className} aria-hidden="true" {...svgProps}>
      <circle cx="8" cy="8" r="3.4" />
      <path d="M2.2 8 H4.6" />
      <path d="M11.4 8 H13.8" />
    </svg>
  );
}

// Group node types into a small set of visual categories so the icon tile can
// carry an accent hue, each category reusing an existing semantic token:
//   compute -> accent (blue) · io -> parameter (teal)
//   resource -> artifact (violet) · control -> control (amber)
// `kind` is the raw-template kind (steps/container/http/...) for imported nodes.
export type NodeCategory = "compute" | "io" | "resource" | "control";

export function nodeCategory(typeId: string, kind?: string): NodeCategory {
  const k = kind ?? typeId;
  switch (typeId) {
    case "git-checkout":
    case "git-commit-push":
    case "http-request":
      return "io";
    case "k8s-resource":
      return "resource";
    case "approval":
      return "control";
  }
  switch (k) {
    case "http":
    case "data":
      return "io";
    case "resource":
      return "resource";
    case "suspend":
      return "control";
    default:
      return "compute";
  }
}

export function NodeIcon({
  typeId,
  className,
}: {
  typeId: string;
  className?: string;
}): ReactNode {
  switch (typeId) {
    case "git-checkout":
      return <GitCheckout className={className} />;
    case "run-script":
      return <RunScript className={className} />;
    case "git-commit-push":
      return <GitCommitPush className={className} />;
    case "http-request":
      return <HttpRequest className={className} />;
    case "run-container":
      return <RunContainer className={className} />;
    case "k8s-resource":
      return <K8sResource className={className} />;
    case "approval":
      return <Approval className={className} />;
    case "container-set":
      return <ContainerSet className={className} />;
    case "plugin":
      return <Plugin className={className} />;
    default:
      return <DefaultNode className={className} />;
  }
}
