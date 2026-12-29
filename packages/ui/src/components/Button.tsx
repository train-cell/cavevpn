import type { ButtonHTMLAttributes, ReactElement, ReactNode, Ref } from "react";
import { cx } from "../cx";
import { Tooltip, type Side } from "./Tooltip";

export type ButtonVariant = "primary" | "secondary" | "quiet" | "danger";

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: "m" | "l";
  icon?: ReactNode;
  /** Text shown while the action runs. The button keeps its width and its focus. */
  pending?: string | false | null;
  /** Looks and reads as disabled for the moment and does nothing, but keeps the focus. A disabled button would drop it. */
  waiting?: boolean;
  ref?: Ref<HTMLButtonElement>;
}

export function Button({ variant = "secondary", size = "m", icon, pending, waiting, className, children, onClick, disabled, type = "button", ...rest }: ButtonProps): ReactElement {
  const busy = Boolean(pending);
  const idle = busy || waiting;
  return (
    <button
      {...rest}
      type={type}
      disabled={disabled}
      aria-disabled={idle || undefined}
      aria-busy={busy || undefined}
      data-waiting={(waiting && !busy) || undefined}
      className={cx("cv-button", `cv-button--${variant}`, size === "l" && "cv-button--l", className)}
      onClick={idle ? (event) => event.preventDefault() : onClick}
    >
      <span className="cv-button__face" data-hidden={busy || undefined} aria-hidden={busy || undefined}>
        {icon}
        {children}
      </span>
      {busy ? (
        <span className="cv-button__face">
          <Spinner />
          {pending}
        </span>
      ) : null}
    </button>
  );
}

export function Spinner(): ReactElement {
  return (
    <svg className="cv-spinner" width="16" height="16" viewBox="0 0 16 16" aria-hidden="true">
      <circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" strokeWidth="2" opacity="0.3" />
      <path d="M8 2a6 6 0 0 1 6 6" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
    </svg>
  );
}

interface IconButtonProps extends Omit<ButtonHTMLAttributes<HTMLButtonElement>, "aria-label"> {
  label: string;
  icon: ReactNode;
  side?: Side;
  ref?: Ref<HTMLButtonElement>;
}

/** A button with a symbol only. Its name is always visible on hover and on focus. */
export function IconButton({ label, icon, side = "bottom", className, type = "button", ...rest }: IconButtonProps): ReactElement {
  return (
    <Tooltip text={label} side={side}>
      <button {...rest} type={type} aria-label={label} className={cx("cv-icon-button", className)}>
        {icon}
      </button>
    </Tooltip>
  );
}
