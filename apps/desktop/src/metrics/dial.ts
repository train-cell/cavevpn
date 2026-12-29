import { contour } from "@cavevpn/ui";
import { STOPS } from "../state/speed";

/** The dial in its own units. The middle of the arc is (160, 160). */
export const VIEW = "-20 0 360 262";
const CENTRE = 160;
const FROM = 150;
const SWEEP = 240;
/** The outer arc is what comes to this computer, the inner one what leaves it. */
export const RADIUS = { down: 126, up: 111 } as const;

const round = (value: number): number => Math.round(value * 100) / 100;

export function pointAt(share: number, radius: number): [x: number, y: number] {
  const angle = ((FROM + SWEEP * share) * Math.PI) / 180;
  return [round(CENTRE + radius * Math.cos(angle)), round(CENTRE + radius * Math.sin(angle))];
}

/** From the left foot of the arch to a share of its length. Empty at zero, so that nothing looks like a little. */
export function arc(share: number, radius: number): string {
  if (!(share > 0.001)) return "";
  const [x, y] = pointAt(0, radius);
  const [toX, toY] = pointAt(Math.min(share, 1), radius);
  return `M${x} ${y}A${radius} ${radius} 0 ${share * SWEEP > 180 ? 1 : 0} 1 ${toX} ${toY}`;
}

export const TICKS = STOPS.map((stop, i) => {
  const share = i / (STOPS.length - 1);
  const [x, y] = pointAt(share, 141);
  return { stop, inner: pointAt(share, 133.5), outer: pointAt(share, 136.5), x, y: round(y + 4), side: share < 0.45 ? "end" : share > 0.55 ? "start" : "middle" } as const;
});

export const RINGS = 10;
const NEAR = 5.2;
const FAR = 1.12;
const wrap = (value: number): number => ((value % 1) + 1) % 1;

/**
 * The rock around the opening of the mark, drawn as somebody sees it who moves
 * through it. `travel` is how far they have come. A line starts small and faint
 * in the depth and leaves the picture at its edge.
 */
export function ringAt(index: number, travel: number): { d: string; opacity: number; width: number } {
  const u = wrap(index / RINGS + travel);
  const fade = Math.min(1, u / 0.3) * Math.min(1, (1 - u) / 0.12);
  return { d: contour(FAR * (NEAR / FAR) ** u, 9, 15, 0, 6), opacity: round(fade), width: round(0.7 + 1.5 * u) };
}

export interface Aim {
  /** Shares of the dial. */
  down: number;
  up: number;
  /** The large number, or null while there is none. */
  value: number | null;
  /** The direction of the data, or 0 when nothing is on its way. */
  flow: -1 | 0 | 1;
}

export interface Parts {
  rings: readonly (SVGPathElement | null)[];
  down: SVGPathElement | null;
  up: SVGPathElement | null;
  head: SVGGElement | null;
  glow: SVGElement | null;
  number: HTMLElement | null;
}

/** Time in which a value covers two thirds of its way. */
const SETTLE_MS = 170;
const COAST_MS = 420;
/** Rings that pass in a second, at the start of the dial and at its end. */
const SLOWEST = 0.06;
const FASTEST = 0.34;

/**
 * Moves the dial between two reports of the service. It draws only while a test
 * runs or something still moves, and never while nobody sees the window.
 */
export class Flight {
  private frame = 0;
  private last = 0;
  private aim: Aim = { down: 0, up: 0, value: null, flow: 0 };
  private now = { down: 0, up: 0, value: null as number | null, speed: 0, travel: 0 };
  private still = false;

  constructor(
    private readonly parts: Parts,
    private readonly write: (value: number | null) => string,
  ) {}

  to(aim: Aim, still: boolean): void {
    this.aim = aim;
    this.still = still;
    // The first number of a phase stands there at once. To count up to it would show speeds that nobody measured.
    if (aim.value === null || this.now.value === null) this.now.value = aim.value;
    if (still) {
      this.now = { ...this.now, down: aim.down, up: aim.up, value: aim.value, speed: 0, travel: 0 };
      this.rest();
      this.draw();
    } else this.wake();
  }

  readonly wake = (): void => {
    if (this.frame || document.hidden) return;
    if (this.still) return this.draw();
    this.last = performance.now();
    this.frame = requestAnimationFrame(this.step);
  };

  readonly rest = (): void => {
    cancelAnimationFrame(this.frame);
    this.frame = 0;
  };

  private readonly step = (time: number): void => {
    const { aim, now } = this;
    // A long gap, for example after another window was in front, is not made up for.
    const ms = Math.min(64, Math.max(0, time - this.last));
    this.last = time;
    const share = (tau: number): number => 1 - Math.exp(-ms / tau);
    const near = share(SETTLE_MS);
    now.down += (aim.down - now.down) * near;
    now.up += (aim.up - now.up) * near;
    if (aim.value !== null && now.value !== null) now.value += (aim.value - now.value) * near;
    const wanted = aim.flow * (SLOWEST + (FASTEST - SLOWEST) * (aim.flow < 0 ? aim.up : aim.down));
    now.speed += (wanted - now.speed) * share(COAST_MS);
    now.travel = wrap(now.travel + (now.speed * ms) / 1000);
    const settled = Math.abs(aim.down - now.down) < 0.0005 && Math.abs(aim.up - now.up) < 0.0005 && Math.abs(now.speed) < 0.004;
    if (aim.flow === 0 && settled) {
      this.now = { ...now, down: aim.down, up: aim.up, value: aim.value, speed: 0 };
      this.frame = 0;
    } else this.frame = requestAnimationFrame(this.step);
    this.draw();
  };

  private draw(): void {
    const { parts, now, aim } = this;
    parts.rings.forEach((ring, i) => {
      if (!ring) return;
      const { d, opacity, width } = ringAt(i, now.travel);
      ring.setAttribute("d", d);
      ring.setAttribute("opacity", String(opacity));
      ring.setAttribute("stroke-width", String(width));
    });
    parts.down?.setAttribute("d", arc(now.down, RADIUS.down));
    parts.up?.setAttribute("d", arc(now.up, RADIUS.up));
    const out = aim.flow < 0;
    const at = out ? now.up : now.down;
    if (parts.head) {
      const [x, y] = pointAt(at, RADIUS[out ? "up" : "down"]);
      parts.head.setAttribute("transform", `translate(${x} ${y})`);
      parts.head.setAttribute("opacity", aim.flow !== 0 && at > 0.001 ? "1" : "0");
    }
    parts.glow?.setAttribute("opacity", String(round(aim.flow === 0 ? 0.35 : 0.45 + 0.55 * at)));
    if (parts.number) parts.number.textContent = this.write(now.value);
  }
}
