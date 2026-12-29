import { useEffect, useReducer } from "react";

/** Time comes from here, so a test can stop it. */
export interface Clock {
  /** Wall time in milliseconds. */
  now(): number;
  /** Time that never goes back. Used for durations. */
  mono(): number;
  every(ms: number, run: () => void): () => void;
  after(ms: number, run: () => void): () => void;
}

export const systemClock: Clock = {
  now: () => Date.now(),
  mono: () => performance.now(),
  every(ms, run) {
    const id = window.setInterval(run, ms);
    return () => window.clearInterval(id);
  },
  after(ms, run) {
    const id = window.setTimeout(run, ms);
    return () => window.clearTimeout(id);
  },
};

let current: Clock = systemClock;
export const clock = (): Clock => current;
export function setClock(next: Clock): void {
  current = next;
}

/** Smaller differences are the clock being corrected, and no reason to show another end. */
const JUMP = 60_000;
const KEPT = 500;
/** The running time at which each end was first seen, and what was left then. */
const seen = new Map<string, { mono: number; left: number }>();

/**
 * The moment at which this ends, on the clock as it is now. The service counts
 * the running time too and stops at whichever comes first, so a clock that was
 * set back makes no exception longer. The window must not say that it does.
 * With `since`, the start, not even an end that it sees late can.
 */
export function endOf(end: string, since?: string): number {
  const at = Date.parse(end);
  const [now, mono] = [current.now(), current.mono()];
  let first = seen.get(end);
  if (!first) {
    if (seen.size >= KEPT) seen.delete(seen.keys().next().value!);
    seen.set(end, (first = { mono, left: at - now }));
  }
  const given = since ? at - Date.parse(since) : Infinity;
  const running = now + Math.min(first.left, given) - (mono - first.mono);
  return at - running > JUMP ? running : at;
}

/** The longest wait that a browser timer can hold. */
const LONGEST = 2 ** 31 - 1;

/** Renders again when the next of these times has come, so that nothing reads as open after its end. */
export function useEnds(ends: readonly (string | null)[]): void {
  const [turn, again] = useReducer((n: number) => n + 1, 0);
  const now = clock().now();
  const next = Math.min(...ends.map((end) => (end === null ? NaN : endOf(end))).filter((end) => end > now));
  useEffect(() => (Number.isFinite(next) ? clock().after(Math.min(next - clock().now(), LONGEST), again) : undefined), [next, turn]);
}

/** Renders again at an interval, only while `active` is true and the window is visible. */
export function useTicker(active: boolean, ms = 1000): void {
  const [, tick] = useReducer((n: number) => n + 1, 0);
  useEffect(() => {
    if (!active) return undefined;
    const stop = clock().every(ms, () => {
      if (!document.hidden) tick();
    });
    document.addEventListener("visibilitychange", tick);
    return () => {
      stop();
      document.removeEventListener("visibilitychange", tick);
    };
  }, [active, ms]);
}
