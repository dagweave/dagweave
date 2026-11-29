"use client";

import type { ThemeMode } from "./useTheme";

type Props = {
  mode: ThemeMode;
  onChange: (mode: ThemeMode) => void;
};

const OPTIONS: { value: ThemeMode; label: string; glyph: string }[] = [
  { value: "system", label: "System theme", glyph: "◐" },
  { value: "light", label: "Light theme", glyph: "☀" },
  { value: "dark", label: "Dark theme", glyph: "☾" },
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
          title={o.label}
          onClick={() => onChange(o.value)}
        >
          <span aria-hidden="true">{o.glyph}</span>
        </button>
      ))}
    </div>
  );
}
