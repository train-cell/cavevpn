import { describe, expect, it } from "vitest";
import {
  angularDistance, clusterPoints, formatCoordinates, greatCircle, projectFlat, splitAtAntimeridian, toLonLat, toVec, unprojectFlat, validPoint, wrapLon, type LonLat,
} from "../src/index.ts";

const POINTS: LonLat[] = [[0, 0], [23.7, 38], [-74, 40.7], [179.9, -18], [-179.9, 66], [139.7, 35.7], [18, -34], [-58, -34.6], [0, 89.9], [90, -89.9], [-180, 10]];

describe("coordinates", () => {
  it("survive a round trip to vectors", () => {
    for (const p of POINTS) {
      const back = toLonLat(toVec(p));
      expect(back[1]).toBeCloseTo(p[1], 6);
      expect(angularDistance(back, p)).toBeLessThan(1e-6);
    }
  });

  it("agree on east and north", () => {
    expect(toVec([90, 0])[0]).toBeCloseTo(1);
    expect(toVec([-90, 0])[0]).toBeCloseTo(-1);
    expect(toVec([0, 90])[1]).toBeCloseTo(1);
    expect(toVec([0, 0])[2]).toBeCloseTo(1);
    expect(projectFlat([90, 0])[0]).toBeGreaterThan(0);
    expect(projectFlat([0, 45])[1]).toBeGreaterThan(0);
  });

  it("treat zero as a position and refuse everything unknown", () => {
    expect(validPoint(0, 0)).toEqual([0, 0]);
    for (const [lon, lat] of [[null, null], [undefined, 3], ["", ""], [NaN, 0], [181, 0], [0, 91], [Infinity, 0]]) expect(validPoint(lon, lat)).toBeNull();
  });

  it("wrap to one turn", () => {
    expect(wrapLon(190)).toBe(-170);
    expect(wrapLon(-190)).toBe(170);
    expect(wrapLon(360)).toBe(0);
    expect(wrapLon(-720.5)).toBeCloseTo(-0.5);
  });

  it("are written in the language of the reader", () => {
    expect(formatCoordinates([23.73, 37.98], "el")).toBe("38,0° Β  23,7° Α");
    expect(formatCoordinates([-74, -40.71], "en")).toBe("40.7° S  74.0° W");
  });
});

describe("flat map", () => {
  it("survives a round trip", () => {
    for (const p of POINTS) {
      const back = unprojectFlat(...projectFlat(p))!;
      expect(back[1]).toBeCloseTo(p[1], 5);
      expect(back[0]).toBeCloseTo(p[0], 4);
    }
  });
  it("has nothing outside the outline", () => {
    expect(unprojectFlat(10, 0)).toBeNull();
    expect(unprojectFlat(2.6, 1.25)).toBeNull();
  });
});

describe("route", () => {
  it("takes the short way over the date line", () => {
    const path = greatCircle([179, 10], [-179, 10]);
    expect(angularDistance([179, 10], [-179, 10])).toBeLessThan(2);
    expect(path.every((p) => Math.abs(p[0]) >= 178.9)).toBe(true);
    const parts = splitAtAntimeridian(path);
    expect(parts).toHaveLength(2);
    expect(parts[0]!.at(-1)![0]).toBe(180);
    expect(parts[1]![0]![0]).toBe(-180);
    expect(parts[0]!.at(-1)![1]).toBeCloseTo(parts[1]![0]![1], 6);
    for (const part of parts) for (let i = 1; i < part.length; i++) expect(Math.abs(part[i]![0] - part[i - 1]![0])).toBeLessThan(10);
  });

  it("goes the other way across the date line too", () => {
    const parts = splitAtAntimeridian(greatCircle([-178, -5], [175, 8]));
    expect(parts).toHaveLength(2);
    expect(parts[0]!.at(-1)![0]).toBe(-180);
  });

  it("handles equal, opposite and polar pairs without NaN", () => {
    expect(greatCircle([23, 38], [23, 38])).toHaveLength(1);
    const pairs: [LonLat, LonLat][] = [[[0, 0], [180, 0]], [[23.7, 38], [-156.3, -38]], [[0, 90], [0, -90]], [[10, 89.99], [-170, 89.99]], [[-180, 0], [180, 0]]];
    for (const [a, b] of pairs) {
      const path = greatCircle(a, b);
      expect(path.flat().every(Number.isFinite)).toBe(true);
      const length = path.slice(1).reduce((sum, p, i) => sum + angularDistance(path[i]!, p), 0);
      expect(length).toBeCloseTo(angularDistance(a, b), 1);
    }
  });
});

describe("groups", () => {
  const at = (id: string, point: LonLat, priority = 5) => ({ id, point, priority });
  it("keep the active exit in front and lose nobody", () => {
    const points = [at("b", [8.6, 50.1]), at("a", [8.7, 50.1]), at("active", [8.68, 50.11], 0), at("far", [139, 35])];
    const groups = clusterPoints(points, 2);
    expect(groups).toHaveLength(2);
    expect(groups[0]!.lead.id).toBe("active");
    expect(groups.flatMap((g) => g.members.map((m) => m.id)).sort()).toEqual(["a", "active", "b", "far"]);
    expect(groups[0]!.coincident).toBe(false);
  });
  it("mark servers of the same town as inseparable at any zoom", () => {
    const same = Array.from({ length: 50 }, (_, i) => at(`s${i}`, [14.51, 35.9]));
    const rest = Array.from({ length: 950 }, (_, i) => at(`r${i}`, [((i * 37) % 360) - 180, ((i * 17) % 160) - 80]));
    const groups = clusterPoints([...same, ...rest], 0.01);
    const town = groups.find((g) => g.lead.id === "s0")!;
    expect(town.coincident).toBe(true);
    expect(town.members.length).toBeGreaterThanOrEqual(50);
    expect(new Set(groups.flatMap((g) => g.members.map((m) => m.id))).size).toBe(1000);
  });
  it("join over the date line", () => {
    expect(clusterPoints([at("a", [179.8, 0]), at("b", [-179.8, 0])], 1)).toHaveLength(1);
  });
});
