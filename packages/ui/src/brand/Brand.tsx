import { useId, type ReactElement } from "react";
import { cx } from "../cx";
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

const LINES = [0.55, 1.05, 1.62, 2.28];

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
        <rect width="240" height="160" />
      </clipPath>
      <g clipPath={`url(#${clip})`}>
        {LINES.map((distance, i) => (
          <path key={distance} className="cv-scene__line" opacity={1 - i * 0.2} d={contour(distance, 5, 31, 6, 4)} />
        ))}
        <path className="cv-scene__opening" d={`${contour(0, 5, 31, 6)}V170H90Z`} />
        {scene === "empty" ? <path className="cv-scene__path" d="M120 160V118" /> : null}
      </g>
    </svg>
  );
}

const FAR_LINES = [0.6, 1.2, 1.85, 2.55, 3.3, 4.1, 4.95, 5.85, 6.8, 7.8];

/** The rock as the ground of a whole panel. It fills its box and runs off every edge. */
export function CaveBackdrop({ className }: { className?: string }): ReactElement {
  return (
    <svg className={cx("cv-scene cv-scene--open", className)} viewBox="0 0 360 420" preserveAspectRatio="xMidYMax slice" fill="none" aria-hidden="true">
      {FAR_LINES.map((distance, i) => (
        <path key={distance} className="cv-scene__line" opacity={1 - i * 0.085} d={contour(distance, 11, -16, 84, 8)} />
      ))}
      <path className="cv-scene__opening" d={`${contour(0, 11, -16, 84, 1)}V440H80Z`} />
    </svg>
  );
}
