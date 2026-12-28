import type { MetricSummary } from "@cavevpn/contracts";

export interface RatePoint {
  /** Milliseconds, start of the interval. */
  at: number;
  /** Bytes for each second, or null where nothing is known. */
  value: number | null;
}

type Series = MetricSummary["series"][number];

type Point = Series["points"][number];

/**
 * Speed of each point. The agent sends the bytes that were added during a
 * point, so the speed is that amount over the time that was measured. The point
 * that is still running covers only a part of its length: divided by all of it,
 * the speed would seem to drop. A missing value and a point that is not there both give a gap. Nothing is filled in and
 * nothing becomes zero.
 */
export function ratesOf(points: Point[], step: number): RatePoint[] {
  const out: RatePoint[] = [];
  let expected: number | null = null;
  for (const point of points) {
    const at = Date.parse(point.at);
    if (expected !== null && at > expected + step * 500) out.push({ at: expected, value: null });
    const seconds = point.measuredSeconds ?? step;
    out.push({ at, value: point.value === null || point.value < 0 || !(seconds > 0) ? null : point.value / seconds });
    expected = at + step * 1000;
  }
  return out;
}

/**
 * Adds the parts that have a value at the same moment, for example IPv4 and
 * IPv6. Parts that were measured for a different time are brought to the longer
 * one first, so that the sum of the amounts gives the sum of the speeds.
 */
function together(all: Series[], step: number): Point[] {
  if (all.length === 1) return all[0]!.points;
  const sums = new Map<string, Point>();
  for (const series of all) {
    for (const point of series.points) {
      const old = sums.get(point.at);
      if (!old || old.value === null || point.value === null) {
        sums.set(point.at, old?.value === null ? old : point);
        continue;
      }
      const [a, b] = [old.measuredSeconds ?? step, point.measuredSeconds ?? step];
      const measuredSeconds = Math.max(a, b);
      sums.set(point.at, { at: point.at, value: (old.value * measuredSeconds) / a + (point.value * measuredSeconds) / b, measuredSeconds });
    }
  }
  return [...sums.values()].sort((a, b) => (a.at < b.at ? -1 : 1));
}

export interface Traffic {
  rx: RatePoint[];
  tx: RatePoint[];
  available: boolean;
  /** Why there is nothing to show, when the agent said so. */
  reasonCode: string | null;
  samples: number;
}

/** The outer leg when there is one, because it is what leaves the computer. Legs are never added up. */
export function trafficOf(summary: MetricSummary): Traffic {
  const bytes = summary.series.filter((s) => s.name === "vpn_transfer_bytes_total");
  // A leg that this connection does not use is listed too, without values.
  const legs = new Set(bytes.filter((s) => s.available).map((s) => s.labels["leg"]));
  const leg = legs.has("exit") ? "exit" : legs.has("local") ? "local" : undefined;
  const pick = (direction: "rx" | "tx"): Series[] => bytes.filter((s) => s.labels["direction"] === direction && s.labels["leg"] === leg && s.available);
  const [rx, tx] = [pick("rx"), pick("tx")];
  const rates = (series: Series[]): RatePoint[] => (series.length ? ratesOf(together(series, summary.resolutionSeconds), summary.resolutionSeconds) : []);
  return {
    rx: rates(rx),
    tx: rates(tx),
    available: rx.length > 0 || tx.length > 0,
    reasonCode: bytes.find((s) => s.reasonCode)?.reasonCode ?? null,
    samples: Math.max(0, ...[...rx, ...tx].map((s) => s.sampleCount)),
  };
}

/** A round number at or above the largest value: 1, 2 or 5 times a power of ten. */
export function niceMax(value: number): number {
  if (!(value > 0)) return 1;
  const power = 10 ** Math.floor(Math.log10(value));
  return ([1, 2, 5, 10].find((n) => n * power >= value) ?? 10) * power;
}

/** Splits a line at its gaps. A single point between two gaps stays, as a dot. */
export function segments(points: readonly RatePoint[]): { at: number; value: number }[][] {
  const parts: { at: number; value: number }[][] = [];
  let open: { at: number; value: number }[] | null = null;
  for (const { at, value } of points) {
    if (value === null) open = null;
    else if (open) open.push({ at, value });
    else parts.push((open = [{ at, value }]));
  }
  return parts;
}
