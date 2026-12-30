import { describe, expect, it } from "vitest";
import { coreShare } from "../../src/views/Activity";

const at = (seconds: number): string => new Date(Date.UTC(2026, 11, 29, 10) + seconds * 1000).toISOString();
const share = (window: "session" | "24h", resolutionSeconds: number, points: readonly (readonly [number, number | null])[]): number | null =>
  coreShare({ window, resolutionSeconds, series: [{ name: "vpn_process_cpu_seconds_total", unit: "seconds", labels: {}, points: points.map(([t, value]) => ({ at: at(t), value })), sampleCount: points.length, available: true, reasonCode: null }] });

describe("the share of a processor core", () => {
  it("is the same whether the gateway looked every minute or every ten seconds", () => {
    // One hundredth of a core all the time, first seen once a minute.
    const points = [[0, 0.6], [60, 0.6], [120, 0.6], [130, 0.1], [140, 0.1], [150, 0.1]] as const;
    expect(share("session", 10, points)).toBeCloseTo(0.01, 10);
  });
  it("leaves out what was not measured, and is nothing without a measurement", () => {
    expect(share("session", 60, [[0, null], [60, 0.6], [120, null], [180, 0.6]])).toBeCloseTo(0.01, 10);
    expect(share("session", 60, [[0, 0.6]])).toBeNull();
    expect(share("24h", 60, [[0, 0.6], [60, null], [120, 0.6]])).toBeCloseTo(0.01, 10);
  });
});
