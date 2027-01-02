// The next three times a cron spec fires, so a typo shows before a run fails to happen.
import { useEffect, useState } from "react";
import { api } from "./api";

export function SchedulePreview({
  spec,
  timezone,
  className,
  off,
}: {
  spec: string;
  timezone: string;
  className: string;
  // Why nothing will fire; said in place of the next runs. A bad spec is still named.
  off?: string;
}) {
  const [text, setText] = useState("");

  useEffect(() => {
    const s = spec.trim();
    const tz = timezone.trim();
    if (!s) {
      setText("");
      return;
    }
    let live = true;
    const timer = setTimeout(() => {
      api.schedulePreview(s, tz).then(
        ({ next }) => {
          if (!live) return;
          const fmt = new Intl.DateTimeFormat("en-GB", {
            timeZone: tz || "UTC",
            weekday: "short",
            day: "numeric",
            month: "short",
            hour: "2-digit",
            minute: "2-digit",
          });
          setText(
            off ??
              (next.length === 0
                ? "This schedule never runs."
                : `Next runs (${tz || "UTC"}): ${next.map((t) => fmt.format(new Date(t))).join("; ")}`),
          );
        },
        (e: unknown) => {
          if (!live) return;
          const msg = e instanceof Error ? e.message : "";
          setText(msg.includes("timezone") ? "Not a valid timezone" : "Not a valid schedule");
        },
      );
    }, 300);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [spec, timezone, off]);

  if (!text) return null;
  return (
    <span className={className} aria-live="polite" data-testid="schedule-preview">
      {text}
    </span>
  );
}
