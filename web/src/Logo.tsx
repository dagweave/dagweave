// The dagweave mark, inlined so `currentColor` inherits the CSS `color` of its
// container. (An <img src="logo.svg"> renders in isolation and ignores the
// parent's color, so the mark would be invisible on a matching background.)
export function Logo({ className }: { className?: string }) {
  return (
    <svg
      className={className}
      viewBox="0 0 32 32"
      fill="none"
      aria-hidden="true"
      width="20"
      height="20"
    >
      <g
        stroke="currentColor"
        strokeWidth="2.8"
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        <path d="M6 16 L16 6" />
        <path d="M6 16 L16 26" />
        <path d="M16 6 L26 16" />
        <path d="M16 26 L26 16" />
      </g>
      <g fill="currentColor">
        <circle cx="6" cy="16" r="3.4" />
        <circle cx="16" cy="6" r="3.4" />
        <circle cx="16" cy="26" r="3.4" />
        <circle cx="26" cy="16" r="3.4" />
      </g>
    </svg>
  );
}
