import type { Clock } from "../lib/clock";

/** The moment at which the demo starts. The address can name another one, for example the night when the clock goes back. */
export const DEMO_START = Date.parse(new URLSearchParams(globalThis.location?.search).get("start") ?? "2026-12-29T10:00:00Z");

/**
 * Time for the demo. Frozen, it moves only through `advance`, so a picture and
 * a countdown are the same in every run. Otherwise it follows the real one.
 */
export class DemoClock implements Clock {
  private offset = 0;
  private set = 0;
  private readonly origin = performance.now();
  private readonly timers = new Set<{ at: number; every: number | null; run: () => void }>();

  constructor(readonly frozen: boolean) {}

  mono(): number {
    return this.offset + (this.frozen ? 0 : performance.now() - this.origin);
  }

  now(): number {
    return DEMO_START + this.set + this.mono();
  }

  /** Somebody sets the clock of the computer, forward or back. The running time knows nothing of it. */
  turn(ms: number): void {
    this.set += ms;
  }

  every(ms: number, run: () => void): () => void {
    if (this.frozen) return this.add(ms, ms, run);
    const id = window.setInterval(run, ms);
    return () => window.clearInterval(id);
  }

  after(ms: number, run: () => void): () => void {
    if (this.frozen) return this.add(ms, null, run);
    const id = window.setTimeout(run, ms);
    return () => window.clearTimeout(id);
  }

  private add(ms: number, every: number | null, run: () => void): () => void {
    const timer = { at: this.offset + ms, every, run };
    this.timers.add(timer);
    return () => this.timers.delete(timer);
  }

  /** Runs everything that is due, in order of time. */
  advance(ms: number): void {
    if (!this.frozen) return;
    const end = this.offset + ms;
    for (;;) {
      const next = [...this.timers].filter((t) => t.at <= end).sort((a, b) => a.at - b.at)[0];
      if (!next) break;
      this.offset = Math.max(this.offset, next.at);
      if (next.every === null) this.timers.delete(next);
      else next.at += next.every;
      next.run();
    }
    this.offset = end;
  }
}
