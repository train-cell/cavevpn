import { useId, type ReactElement } from "react";
import { contour } from "./geometry";

export function Mark({ size = 32, label }: { size?: number; label?: string }): ReactElement {
  const clip = useId();
  return (
    <svg className="cv-mark" width={size} height={size} viewBox="0 0 32 32" fill="none" {...(label ? { role: "img", "aria-label": label } : { "aria-hidden": true })}>
      <clipPath id={clip}>
        <circle cx="16" cy="16" r="15" />
      </clipPath>
      <g clipPath={`url(#${clip})`} stroke="currentColor" strokeWidth="2.3">
        <circle cx="16" cy="16" r="13.85" />
        <path d={contour(1)} />
        <path fill="currentColor" stroke="none" d={`${contour(0)}V32H11.8Z`} />
      </g>
    </svg>
  );
}

export type Scene = "open" | "empty" | "closed";

const LINES = [0.55, 1.05, 1.62, 2.28, 3.05, 3.95];

/**
 * A quiet drawing for the first run and for empty pages: the same rock, larger.
 * `open` has its light on, `empty` has an opening that leads nowhere yet, and
 * `closed` is dark. It never uses the colours of the connection state.
 */
export function CaveScene({ scene = "open", width = 240 }: { scene?: Scene; width?: number }): ReactElement {
  const clip = useId();
  return (
    <svg className={`cv-scene cv-scene--${scene}`} width={width} height={(width * 2) / 3} viewBox="0 0 240 160" fill="none" aria-hidden="true">
      <clipPath id={clip}>
        <rect width="240" height="160" rx="16" />
      </clipPath>
      <g clipPath={`url(#${clip})`}>
        {LINES.map((distance, i) => (
          <path key={distance} className="cv-scene__line" style={{ opacity: 1 - i * 0.14 }} d={contour(distance, 4.6, 39, 9)} />
        ))}
        <path className="cv-scene__opening" d={`${contour(0, 4.6, 39, 9)}V170H92Z`} />
        {scene === "empty" ? <path className="cv-scene__path" d="M121 160V118" /> : null}
      </g>
    </svg>
  );
}
