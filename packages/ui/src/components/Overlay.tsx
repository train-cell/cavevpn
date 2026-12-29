import { createContext, useCallback, useContext, useEffect, useId, useMemo, useRef, useState, type KeyboardEvent, type ReactElement, type ReactNode } from "react";
import { X } from "lucide-react";
import { cx } from "../cx";
import { IconButton } from "./Button";

/**
 * WebKit does not focus a button that is pressed with the mouse, so the focused
 * element alone cannot tell which control opened a layer.
 */
let pressed: HTMLElement | null = null;
if (typeof document !== "undefined") {
  document.addEventListener("click", (event) => (pressed = event.target instanceof Element ? event.target.closest<HTMLElement>("button, a[href]") : null), true);
  document.addEventListener("keydown", () => (pressed = null), true);
}
const opener = (): HTMLElement | null => {
  const focused = document.activeElement;
  return focused instanceof HTMLElement && focused !== document.body ? focused : pressed;
};

interface ModalProps {
  open: boolean;
  title: string;
  closeLabel: string;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
  /** Keeps the dialog open on Escape while something must not be lost. */
  locked?: boolean;
  className?: string;
}

/**
 * The native dialog keeps the focus inside, closes with Escape and gives the
 * focus back to the control that opened it.
 */
export function Modal({ open, title, closeLabel, onClose, children, footer, locked, className }: ModalProps): ReactElement | null {
  const ref = useRef<HTMLDialogElement>(null);
  const heading = useId();
  useEffect(() => {
    const dialog = ref.current;
    if (!dialog || !open) return undefined;
    const before = opener();
    dialog.showModal();
    dialog.querySelector<HTMLElement>("[data-first-focus]")?.focus();
    return () => {
      if (dialog.open) dialog.close();
      if (before?.isConnected) before.focus();
    };
  }, [open]);
  if (!open) return null;
  return (
    <dialog
      ref={ref}
      className={cx("cv-modal", className)}
      aria-labelledby={heading}
      onCancel={(event) => {
        event.preventDefault();
        if (!locked) onClose();
      }}
    >
      <div className="cv-modal__frame">
        <div className="cv-modal__head">
          <h2 id={heading} tabIndex={-1} data-first-focus>
            {title}
          </h2>
          {locked ? null : <IconButton label={closeLabel} icon={<X size={20} aria-hidden="true" />} side="left" onClick={onClose} />}
        </div>
        <div className="cv-modal__body">{children}</div>
        {footer ? <div className="cv-modal__foot">{footer}</div> : null}
      </div>
    </dialog>
  );
}

interface DrawerProps {
  open: boolean;
  title: string;
  closeLabel: string;
  onClose: () => void;
  children: ReactNode;
  /** Buttons beside the title. */
  actions?: ReactNode;
  side?: "right" | "left";
  className?: string;
}

/** A side panel. The page behind it stays usable, and closing it returns the focus. */
export function Drawer({ open, title, closeLabel, onClose, children, actions, side = "right", className }: DrawerProps): ReactElement | null {
  const heading = useRef<HTMLHeadingElement>(null);
  const root = useRef<HTMLDivElement>(null);
  const id = useId();
  useEffect(() => {
    if (!open) return undefined;
    const before = opener();
    const panel = root.current;
    heading.current?.focus({ preventScroll: true });
    return () => {
      const inside = panel?.contains(document.activeElement) || document.activeElement === document.body;
      if (inside && before?.isConnected) before.focus();
    };
  }, [open]);
  const onKey = useCallback(
    (event: KeyboardEvent): void => {
      if (event.key === "Escape" && !event.defaultPrevented) {
        event.stopPropagation();
        onClose();
      }
    },
    [onClose],
  );
  if (!open) return null;
  return (
    <div ref={root} className={cx("cv-drawer", `cv-drawer--${side}`, className)} role="dialog" aria-modal="false" aria-labelledby={id} onKeyDown={onKey}>
      <div className="cv-drawer__head">
        <h2 id={id} ref={heading} tabIndex={-1}>
          {title}
        </h2>
        {actions ? <span className="cv-drawer__actions">{actions}</span> : null}
        <IconButton label={closeLabel} icon={<X size={20} aria-hidden="true" />} side="left" onClick={onClose} />
      </div>
      <div className="cv-drawer__body">{children}</div>
    </div>
  );
}

export interface MenuItem {
  id: string;
  label: string;
  hint?: string;
  icon?: ReactNode;
  disabled?: boolean;
  danger?: boolean;
  current?: boolean;
  onSelect: () => void;
}

/** A button that opens a short list of actions. Arrow keys, Home, End and Escape work. */
export function Menu({ items, trigger, align = "end", side = "bottom" }: { items: readonly MenuItem[]; trigger: (props: { onClick: () => void; "aria-expanded": boolean; "aria-haspopup": "menu" }) => ReactNode; align?: "start" | "end"; side?: "bottom" | "top" | "right" }): ReactElement {
  const [open, setOpen] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const close = useCallback((refocus: boolean) => {
    setOpen(false);
    if (refocus) root.current?.querySelector<HTMLElement>("[aria-haspopup]")?.focus();
  }, []);
  useEffect(() => {
    if (!open) return undefined;
    (list.current?.querySelector<HTMLElement>("[role^=menuitem]:not([aria-disabled=true])") ?? list.current)?.focus();
    const outside = (event: PointerEvent): void => {
      if (!root.current?.contains(event.target as Node)) setOpen(false);
    };
    document.addEventListener("pointerdown", outside);
    return () => document.removeEventListener("pointerdown", outside);
  }, [open]);
  const onKey = (event: KeyboardEvent): void => {
    const options = [...(list.current?.querySelectorAll<HTMLElement>("[role^=menuitem]") ?? [])];
    const at = options.indexOf(document.activeElement as HTMLElement);
    const go = (i: number): void => {
      event.preventDefault();
      options[(i + options.length) % options.length]?.focus();
    };
    if (event.key === "ArrowDown") go(at + 1);
    else if (event.key === "ArrowUp") go(at - 1);
    else if (event.key === "Home") go(0);
    else if (event.key === "End") go(options.length - 1);
    else if (event.key === "Tab") close(false);
    else if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      close(true);
    }
  };
  return (
    <div className="cv-menu" ref={root}>
      {trigger({ onClick: () => setOpen((v) => !v), "aria-expanded": open, "aria-haspopup": "menu" })}
      {open ? (
        <div ref={list} className={`cv-menu__list cv-menu__list--${align} cv-menu__list--${side}`} role="menu" tabIndex={-1} onKeyDown={onKey}>
          {items.map((item) => (
            <button
              key={item.id}
              type="button"
              role={item.current === undefined ? "menuitem" : "menuitemradio"}
              aria-checked={item.current}
              tabIndex={-1}
              aria-disabled={item.disabled || undefined}
              className={cx("cv-menu__item", item.danger && "cv-menu__item--danger")}
              onClick={() => {
                if (item.disabled) return;
                close(true);
                item.onSelect();
              }}
            >
              {item.icon}
              <span>
                {item.label}
                {item.hint ? <small>{item.hint}</small> : null}
              </span>
            </button>
          ))}
        </div>
      ) : null}
    </div>
  );
}

interface Toast {
  id: number;
  text: string;
}
const ToastContext = createContext<(text: string) => void>(() => undefined);

/** Short confirmations of something the person just did. Never used for a problem. */
export function ToastProvider({ children }: { children: ReactNode }): ReactElement {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const next = useRef(0);
  const show = useCallback((text: string) => {
    const id = next.current++;
    setToasts((all) => [...all.slice(-2), { id, text }]);
    window.setTimeout(() => setToasts((all) => all.filter((t) => t.id !== id)), 5000);
  }, []);
  const area = useMemo(
    () => (
      <div className="cv-toasts" role="status" aria-live="polite">
        {toasts.map((toast) => (
          <p key={toast.id} className="cv-toast">
            {toast.text}
          </p>
        ))}
      </div>
    ),
    [toasts],
  );
  return (
    <ToastContext value={show}>
      {children}
      {area}
    </ToastContext>
  );
}
export const useToast = (): ((text: string) => void) => useContext(ToastContext);
