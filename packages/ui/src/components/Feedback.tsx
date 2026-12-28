import type { ReactElement, ReactNode } from "react";
import { CircleAlert, CircleCheck, Info, TriangleAlert } from "lucide-react";
import { CaveScene, type Scene } from "../brand/Brand";
import { cx } from "../cx";

/** How a message looks. The words and the symbol always say the same thing as the colour. */
export type Tone = "neutral" | "info" | "ok" | "wait" | "bad";

const ICONS = { neutral: Info, info: Info, ok: CircleCheck, wait: TriangleAlert, bad: CircleAlert } as const;

interface AlertProps {
  tone?: Tone;
  title: ReactNode;
  children?: ReactNode;
  actions?: ReactNode;
  icon?: ReactNode;
  /** `alert` interrupts a screen reader, `status` waits. Leave it out for text that was always there. */
  live?: "alert" | "status";
  className?: string;
}

export function Alert({ tone = "info", title, children, actions, icon, live, className }: AlertProps): ReactElement {
  const Icon = ICONS[tone];
  return (
    <div className={cx("cv-alert", `cv-alert--${tone}`, className)} role={live}>
      <span className="cv-alert__icon">{icon ?? <Icon size={18} aria-hidden="true" />}</span>
      <div className="cv-alert__body">
        <p className="cv-alert__title">{title}</p>
        {children ? <div className="cv-alert__text">{children}</div> : null}
        {actions ? <div className="cv-alert__actions">{actions}</div> : null}
      </div>
    </div>
  );
}

export function Badge({ tone = "neutral", icon, children }: { tone?: Tone; icon?: ReactNode; children: ReactNode }): ReactElement {
  return (
    <span className={`cv-badge cv-badge--${tone}`}>
      {icon}
      {children}
    </span>
  );
}

export function EmptyState({ scene = "empty", title, children, actions, compact }: { scene?: Scene | null; title: string; children?: ReactNode; actions?: ReactNode; compact?: boolean }): ReactElement {
  return (
    <div className={cx("cv-empty", compact && "cv-empty--compact")}>
      {scene ? <CaveScene scene={scene} width={compact ? 132 : 210} /> : null}
      <p className="cv-empty__title">{title}</p>
      {children ? <div className="cv-empty__text">{children}</div> : null}
      {actions ? <div className="cv-empty__actions">{actions}</div> : null}
    </div>
  );
}

/** Grey shapes while real content loads. Never used for progress. */
export function Skeleton({ rows = 4, label }: { rows?: number; label: string }): ReactElement {
  return (
    <div className="cv-skeleton" role="status">
      <span className="cv-hidden">{label}</span>
      {Array.from({ length: rows }, (_, i) => (
        <span key={i} className="cv-skeleton__row" aria-hidden="true" />
      ))}
    </div>
  );
}

/** Key fingerprints are compared by eye and by voice, so the groups stay apart. */
export function Fingerprint({ value, label }: { value: string; label: string }): ReactElement {
  const groups = value.split("-");
  return (
    <span className="cv-fingerprint" role="group" aria-label={label}>
      {groups.map((group, i) => (
        <span key={i} aria-label={group.split("").join(" ")} role="text">
          {group}
        </span>
      ))}
    </span>
  );
}
