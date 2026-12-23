"use client";

import type { ReactNode } from "react";
import type { ThemeMode } from "./useTheme";

type Props = {
  mode: ThemeMode;
  onChange: (mode: ThemeMode) => void;
};

const SUN = (
  <>
    <circle cx="8" cy="8" r="2.8" />
    <path d="M8 1.5v1.6M8 12.9v1.6M1.5 8h1.6M12.9 8h1.6M3.4 3.4l1.1 1.1M11.5 11.5l1.1 1.1M3.4 12.6l1.1-1.1M11.5 4.5l1.1-1.1" />
  </>
);
const MOON = <path d="M13.2 9.6A5.6 5.6 0 0 1 6.4 2.8a5.6 5.6 0 1 0 6.8 6.8z" />;
const SYSTEM = (
  <>
    <rect x="1.8" y="2.8" width="12.4" height="8.2" rx="1.2" />
    <path d="M5.5 13.6h5M8 11v2.6" />
  </>
);

const OPTIONS: { value: ThemeMode; label: string; icon: ReactNode }[] = [
  { value: "light", label: "Light theme", icon: SUN },
  { value: "dark", label: "Dark theme", icon: MOON },
  { value: "system", label: "System theme", icon: SYSTEM },
];

export function ThemeToggle({ mode, onChange }: Props) {
  return (
    <div className="theme-toggle" role="group" aria-label="Theme">
      {OPTIONS.map((o) => (
        <button
          key={o.value}
          type="button"
          className={mode === o.value ? "active" : ""}
          aria-pressed={mode === o.value}
          aria-label={o.label}
          title={o.label}
          onClick={() => onChange(o.value)}
        >
          <svg viewBox="0 0 16 16" aria-hidden="true" focusable="false">
            {o.icon}
          </svg>
        </button>
      ))}
    </div>
  );
}
