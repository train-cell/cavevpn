import { cloneElement, useEffect, useId, useRef, useState, type FocusEvent, type PointerEvent, type ReactElement } from "react";
import { createPortal } from "react-dom";

export type Side = "right" | "left" | "top" | "bottom";

interface Place {
  left: number;
  top: number;
  side: Side;
}

function placeNear(target: Element, side: Side): Place {
  const box = target.getBoundingClientRect();
  if (side === "right") return { left: box.right + 8, top: box.top + box.height / 2, side };
  if (side === "left") return { left: box.left - 8, top: box.top + box.height / 2, side };
  if (side === "top" || box.bottom + 40 > window.innerHeight) return { left: box.left + box.width / 2, top: box.top - 8, side: "top" };
  return { left: box.left + box.width / 2, top: box.bottom + 8, side: "bottom" };
}

/**
 * Shows the name of a control on hover and on keyboard focus. It stays while
 * the pointer is over it and closes with Escape. The control keeps its own
 * accessible name, so the tooltip is hidden from screen readers.
 */
export function Tooltip({ text, side = "bottom", children }: { text: string; side?: Side; children: ReactElement<Record<string, unknown>> }): ReactElement {
  const [place, setPlace] = useState<Place | null>(null);
  const timer = useRef(0);
  const id = useId();

  const close = (): void => {
    window.clearTimeout(timer.current);
    setPlace(null);
  };
  const open = (target: Element, delay: number): void => {
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setPlace(placeNear(target, side)), delay);
  };
  useEffect(() => () => window.clearTimeout(timer.current), []);
  useEffect(() => {
    if (!place) return undefined;
    const onKey = (event: KeyboardEvent): void => {
      if (event.key === "Escape") close();
    };
    window.addEventListener("keydown", onKey, true);
    window.addEventListener("scroll", close, true);
    return () => {
      window.removeEventListener("keydown", onKey, true);
      window.removeEventListener("scroll", close, true);
    };
  }, [place]);

  const own = children.props as {
    onPointerEnter?: (e: PointerEvent) => void;
    onPointerLeave?: (e: PointerEvent) => void;
    onFocus?: (e: FocusEvent) => void;
    onBlur?: (e: FocusEvent) => void;
    onClick?: (e: unknown) => void;
  };
  return (
    <>
      {cloneElement(children, {
        onPointerEnter: (event: PointerEvent) => {
          own.onPointerEnter?.(event);
          if (event.pointerType !== "touch") open(event.currentTarget, 250);
        },
        onPointerLeave: (event: PointerEvent) => {
          own.onPointerLeave?.(event);
          window.clearTimeout(timer.current);
          timer.current = window.setTimeout(close, 80);
        },
        onFocus: (event: FocusEvent) => {
          own.onFocus?.(event);
          if (event.currentTarget.matches(":focus-visible")) open(event.currentTarget, 0);
        },
        onBlur: (event: FocusEvent) => {
          own.onBlur?.(event);
          close();
        },
        onClick: (event: unknown) => {
          close();
          own.onClick?.(event);
        },
      })}
      {place
        ? createPortal(
            <span
              id={id}
              aria-hidden="true"
              className={`cv-tooltip cv-tooltip--${place.side}`}
              style={{ left: place.left, top: place.top }}
              onPointerEnter={() => window.clearTimeout(timer.current)}
              onPointerLeave={close}
            >
              {text}
            </span>,
            document.body,
          )
        : null}
    </>
  );
}
