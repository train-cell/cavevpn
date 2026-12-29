import type { MetricSummary } from "@cavevpn/contracts";
import { describe, expect, it } from "vitest";
import { niceMax, ratesOf, segments, trafficOf } from "../../src/metrics/series";

const at = (s: number): string => new Date(Date.UTC(2026, 11, 29, 10, 0, s)).toISOString();
const ms = (s: number): number => Date.UTC(2026, 11, 29, 10, 0, s);

describe("traffic", () => {
  it("divides the bytes of a point by the length of the point", () => {
    expect(ratesOf([{ at: at(0), value: 5000 }, { at: at(5), value: 0 }], 5)).toEqual([{ at: ms(0), value: 1000 }, { at: ms(5), value: 0 }]);
  });
  it("keeps a missing value as a gap and never as zero", () => {
    expect(ratesOf([{ at: at(0), value: 5000 }, { at: at(5), value: null }, { at: at(10), value: 5000 }], 5).map((p) => p.value)).toEqual([1000, null, 1000]);
  });
  it("breaks the line where points are missing altogether", () => {
    const rates = ratesOf([{ at: at(0), value: 5000 }, { at: at(40), value: 5000 }], 5);
    expect(rates.map((p) => p.value)).toEqual([1000, null, 1000]);
    expect(segments(rates)).toHaveLength(2);
  });
  it("shows no spike for a value that cannot be", () => {
    expect(ratesOf([{ at: at(0), value: -5 }], 5)[0]!.value).toBeNull();
    expect(ratesOf([{ at: at(0), value: 5 }], 0)[0]!.value).toBeNull();
  });

  it("divides a part-measured last point by the time that was measured", () => {
    const steady = [{ at: at(0), value: 5000 }, { at: at(5), value: 5000 }, { at: at(10), value: 2000, measuredSeconds: 2 }];
    expect(ratesOf(steady, 5).map((p) => p.value)).toEqual([1000, 1000, 1000]);
    // The length of the point still says when the next one is due.
    expect(ratesOf([{ at: at(0), value: 2000, measuredSeconds: 2 }, { at: at(5), value: 5000 }], 5).map((p) => p.value)).toEqual([1000, 1000]);
    expect(ratesOf([{ at: at(0), value: 5, measuredSeconds: 0 }], 5)[0]!.value).toBeNull();
  });
  it("keeps the measured time when IPv4 and IPv6 are added up", () => {
    const part = (family: "v4" | "v6", value: number | null, measuredSeconds?: number): MetricSummary["series"][number] => ({ ...series("exit", "rx", 0), labels: { leg: "exit", direction: "rx", family }, points: [{ at: at(0), value, ...(measuredSeconds ? { measuredSeconds } : {}) }] });
    expect(trafficOf(summary([part("v4", 2000, 2), part("v6", 400, 2)])).rx[0]!.value).toBe(1200);
    // One of them started later: 1000 and 200 bytes in a second make 1200.
    expect(trafficOf(summary([part("v4", 4000, 4), part("v6", 400, 2)])).rx[0]!.value).toBe(1200);
    expect(trafficOf(summary([part("v4", 5000), part("v6", 400, 2)])).rx[0]!.value).toBe(1200);
    expect(trafficOf(summary([part("v4", null), part("v6", 400, 2)])).rx[0]!.value).toBeNull();
    expect(trafficOf(summary([part("v6", 400, 2), part("v4", null)])).rx[0]!.value).toBeNull();
  });

  const series = (leg: "local" | "exit", direction: "rx" | "tx", value: number | null, available = true): MetricSummary["series"][number] => ({ name: "vpn_transfer_bytes_total", unit: "bytes", labels: { leg, direction }, points: available ? [{ at: at(0), value }] : [], sampleCount: 1, available, reasonCode: available ? null : "NO_SESSION" });
  const summary = (list: MetricSummary["series"]): MetricSummary => ({ window: "session", resolutionSeconds: 5, historyEnabled: false, sessionStartedAt: null, lastSampleAt: null, series: list, latency: { p50Ms: null, p95Ms: null, sampleCount: 0, enough: false }, dns: { queries: null, blocked: null, blockedRatio: null, available: false }, events: [] });

  it("never adds the way to the gateway to the way to the exit", () => {
    const traffic = trafficOf(summary([series("local", "rx", 5000), series("exit", "rx", 10_000), series("exit", "tx", 500)]));
    expect(traffic.rx[0]!.value).toBe(2000);
    expect(traffic.tx[0]!.value).toBe(100);
  });
  it("uses the way to the gateway when the exit has no values", () => {
    expect(trafficOf(summary([series("exit", "rx", null, false), series("local", "rx", 5000)])).rx[0]!.value).toBe(1000);
  });
  it("passes on why nothing was measured", () => {
    const traffic = trafficOf(summary([series("exit", "rx", null, false)]));
    expect([traffic.available, traffic.reasonCode, traffic.rx]).toEqual([false, "NO_SESSION", []]);
  });
  it("keeps the axis at a round number above the data", () => {
    expect([0, 0.3, 1, 7, 12, 48, 230].map(niceMax)).toEqual([1, 0.5, 1, 10, 20, 50, 500]);
  });
});
