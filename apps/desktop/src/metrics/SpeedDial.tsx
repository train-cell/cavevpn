import { useEffect, useId, useRef, type ReactElement, type ReactNode } from "react";
import type { Lang } from "@cavevpn/ui";
import { useLang } from "../app";
import { formatNumber } from "../lib/format";
import { useStill } from "../shell/look";
import { Flight, RADIUS, RINGS, TICKS, VIEW, arc, pointAt, ringAt, type Parts } from "./dial";
import { shareOf } from "../state/speed";

export interface DialProps {
  /** Mbps, or null where nothing is known. */
  down: number | null;
  up: number | null;
  /** Data is on its way: towards this computer, away from it, or as small questions. */
  phase: "latency" | "download" | "upload" | null;
  /** The number that belongs to the phase: Mbps, or milliseconds while the answer time is measured. */
  value: number | null;
  /** What stands in the opening. While a test runs, `number` is its large number. */
  children: (number: ReactElement) => ReactNode;
}

/** While a number moves it has as many places as an eye can follow. */
const moving = (value: number | null, lang: Lang): string => (value === null ? "…" : formatNumber(value, lang, value < 10 ? 1 : 0));

/**
 * The opening of the mark as a dial. Data that comes in pulls the picture
 * through the rock towards the light, data that leaves pushes it back.
 * Everything drawn here is also written beside it in words.
 */
export function SpeedDial({ down, up, phase, value, children }: DialProps): ReactElement {
  const id = useId();
  const lang = useLang();
  const still = useStill();
  const parts = useRef<Parts>({ rings: [], down: null, up: null, head: null, glow: null, number: null });
  const flight = useRef<Flight>(null);
  const words = useRef(lang);
  words.current = lang;
  useEffect(() => {
    const own = new Flight(parts.current, (n) => moving(n, words.current));
    flight.current = own;
    const look = (): void => (document.hidden ? own.rest() : own.wake());
    document.addEventListener("visibilitychange", look);
    return () => {
      document.removeEventListener("visibilitychange", look);
      own.rest();
    };
  }, []);
  useEffect(() => {
    flight.current?.to({ down: shareOf(down), up: shareOf(up), value, flow: phase === null ? 0 : phase === "upload" ? -1 : 1 }, still);
  }, [down, up, value, phase, still, lang]);

  const first = (_: unknown, i: number): ReactElement => {
    const ring = ringAt(i, 0);
    return (
      <path
        key={i}
        ref={(path) => {
          (parts.current.rings as (SVGPathElement | null)[])[i] = path;
        }}
        className="dial__ring"
        d={ring.d}
        opacity={ring.opacity}
        strokeWidth={ring.width}
      />
    );
  };
  return (
    <div className="dial" data-phase={phase ?? undefined}>
      <svg className="dial__rock" viewBox={VIEW} aria-hidden="true">
        <defs>
          <radialGradient id={`${id}glow`}>
            <stop className="dial__light" offset="0" stopOpacity="0.42" />
            <stop className="dial__light" offset="0.55" stopOpacity="0.14" />
            <stop className="dial__light" offset="1" stopOpacity="0" />
          </radialGradient>
        </defs>
        <circle ref={(el) => void (parts.current.glow = el)} cx="160" cy="150" r="190" fill={`url(#${id}glow)`} />
        <g fill="none">{Array.from({ length: RINGS }, first)}</g>
      </svg>
      <svg className="dial__scale" viewBox={VIEW} fill="none" aria-hidden="true">
        <defs>
          <radialGradient id={`${id}head`}>
            <stop className="dial__light" offset="0" stopOpacity="0.9" />
            <stop className="dial__light" offset="1" stopOpacity="0" />
          </radialGradient>
        </defs>
        {TICKS.map(({ stop, inner, outer, x, y, side }) => (
          <g key={stop}>
            <path className="dial__tick" d={`M${inner.join(" ")}L${outer.join(" ")}`} />
            <text x={x} y={y} textAnchor={side}>
              {stop}
            </text>
          </g>
        ))}
        <path className="dial__track" d={arc(1, RADIUS.down)} />
        <path className="dial__track dial__track--up" d={arc(1, RADIUS.up)} />
        <path ref={(el) => void (parts.current.down = el)} className="dial__arc" data-series="rx" />
        <path ref={(el) => void (parts.current.up = el)} className="dial__arc" data-series="tx" />
        <g ref={(el) => void (parts.current.head = el)} opacity="0" transform={`translate(${pointAt(0, RADIUS.down).join(" ")})`}>
          <circle r="17" fill={`url(#${id}head)`} />
          <circle className="dial__head" r="3.4" />
        </g>
      </svg>
      <div className="dial__middle">{children(<span ref={(el) => void (parts.current.number = el)} className="dial__number cv-num" aria-hidden="true" />)}</div>
    </div>
  );
}
