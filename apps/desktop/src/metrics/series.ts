import type { MetricSummary } from "@cavevpn/contracts";

export interface RatePoint {
  /** Milliseconds, start of the interval. */
  at: number;
  /** Bytes for each second, or null where nothing is known. */
  value: number | null;
}

type Series = MetricSummary["series"][number];

/**
 * Speed of each point. The agent sends the bytes that were added during a
 * point, so the speed is that amount over the length of the point. A missing
 * value and a point that is not there both give a gap. Nothing is filled in and
 * nothing becomes zero.
 */
export function ratesOf(points: Series["points"], step: number): RatePoint[] {
  const out: RatePoint[] = [];
  let expected: number | null = null;
  for (const point of points) {
    const at = Date.parse(point.at);
    if (expected !== null && at > expected + step * 500) out.push({ at: expected, value: null });
    out.push({ at, value: point.value === null || point.value < 0 || !(step > 0) ? null : point.value / step });
    expected = at + step * 1000;
  }
  return out;
}

/** Adds the parts that have a value at the same moment, for example IPv4 and IPv6. */
function together(all: Series[]): Series["points"] {
  if (all.length === 1) return all[0]!.points;
  const sums = new Map<string, number | null>();
  for (const series of all) {
    for (const point of series.points) {
      const old = sums.get(point.at);
      sums.set(point.at, old === undefined ? point.value : old === null || point.value === null ? null : old + point.value);
    }
  }
  return [...sums].sort(([a], [b]) => (a < b ? -1 : 1)).map(([at, value]) => ({ at, value }));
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
  const rates = (series: Series[]): RatePoint[] => (series.length ? ratesOf(together(series), summary.resolutionSeconds) : []);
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
