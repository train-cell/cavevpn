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
