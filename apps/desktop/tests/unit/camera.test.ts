import { angularDistance, type LonLat } from "@cavevpn/atlas";
import { beforeEach, describe, expect, it } from "vitest";
import { CameraController, MAX_ZOOM, MIN_ZOOM } from "../../src/atlas/CameraController";

let camera: CameraController;
let changes = 0;
beforeEach(() => {
  changes = 0;
  camera = new CameraController(() => changes++);
  camera.frame = { width: 1000, height: 640, diameter: 560 };
});

const run = (from = 0): number => {
  let now = from;
  while (camera.tick(now)) now += 16;
  return now - from;
};

describe("the camera", () => {
  it("keeps the grabbed place under the pointer", () => {
    for (const centre of [[0, 0], [179, 40], [-179.5, -55], [30, 80]] as LonLat[]) {
      camera.set(centre);
      const held = camera.unproject(560, 300)!;
      camera.drag(held, 470, 350);
      const now = camera.project(held);
      expect(now.x).toBeCloseTo(470, 3);
      expect(now.y).toBeCloseTo(350, 3);
      expect(now.facing).toBeGreaterThan(0);
    }
  });

  it("never turns the Earth over, however far a drag goes", () => {
    camera.set([20, 70]);
    const held = camera.unproject(500, 200)!;
    let before = camera.centre[1];
    for (let y = 200; y < 2000; y += 20) {
      camera.drag(held, 500, y);
      expect(Math.abs(camera.centre[1])).toBeLessThanOrEqual(88);
      expect(Math.abs(camera.centre[1] - before)).toBeLessThan(25);
      before = camera.centre[1];
    }
    // North is up: a place a little further north is higher on the screen.
    const [lon, lat] = camera.centre;
    expect(camera.project([lon, Math.min(89, lat + 0.5)]).y).toBeLessThan(camera.project([lon, lat]).y);
  });

  it("takes the short way over the date line and arrives exactly", () => {
    camera.set([170, 10]);
    camera.moveTo([-170, 10], 1, 0);
    camera.tick(120);
    expect(Math.abs(camera.centre[0])).toBeGreaterThan(165);
    run(136);
    expect(camera.centre).toEqual([-170, 10]);
  });

  it("finds a way between opposite places without a jump", () => {
    camera.set([0, 0]);
    camera.moveTo([180, 0], 1, 0);
    let before = camera.centre;
    for (let now = 0; camera.tick(now); now += 16) {
      expect(angularDistance(before, camera.centre)).toBeLessThan(25);
      expect(camera.centre.every(Number.isFinite)).toBe(true);
      before = camera.centre;
    }
    expect(angularDistance(camera.centre, [180, 0])).toBeLessThan(0.01);
  });

  it("moves for 300 to 700 ms and then rests", () => {
    camera.set([0, 0]);
    camera.moveTo([5, 5], 1, 0);
    expect(run()).toBeGreaterThanOrEqual(300);
    camera.moveTo([140, -40], 6, 0);
    expect(run()).toBeLessThanOrEqual(730);
    expect(camera.moving).toBe(false);
  });

  it("turns the last bit of the way to its first picture, and not at all without motion", () => {
    camera.set([23, 38]);
    camera.arrive(0);
    expect(camera.moving).toBe(true);
    expect(run()).toBeLessThanOrEqual(730);
    expect(camera.centre).toEqual([23, 38]);
    camera.still = true;
    camera.arrive(0);
    expect([camera.moving, camera.centre]).toEqual([false, [23, 38]]);
  });

  it("sees a point above the ground beyond the edge, until the Earth is in the way", () => {
    camera.set([0, 0]);
    const ground = camera.projectAbove([95, 0], 0);
    const high = camera.projectAbove([95, 0], 0.3);
    expect([ground.seen, high.seen]).toEqual([false, true]);
    expect(high.x).toBeGreaterThan(ground.x);
    expect(camera.projectAbove([170, 0], 0.3).seen).toBe(false);
    camera.projection = "flat";
    expect(camera.projectAbove([95, 0], 0.3)).toMatchObject({ x: camera.project([95, 0]).x, seen: true });
    camera.projection = "globe";
  });

  it("jumps when motion is off", () => {
    camera.still = true;
    camera.moveTo([100, 20], 3, 0);
    expect(camera.moving).toBe(false);
    expect([camera.centre, camera.zoom]).toEqual([[100, 20], 3]);
    camera.fling(1, 1, 0);
    expect(camera.moving).toBe(false);
  });

  it("ends a flight where it was going when motion is turned off on the way, and stops a glide", () => {
    camera.set([0, 0]);
    camera.moveTo([100, 20], 3, 0);
    camera.tick(100);
    expect(camera.moving).toBe(true);
    camera.still = true;
    expect([camera.moving, camera.centre, camera.zoom]).toEqual([false, [100, 20], 3]);
    camera.still = false;
    camera.fling(0.2, 0.05, 0);
    camera.tick(16);
    const here = camera.centre;
    camera.still = true;
    expect([camera.moving, camera.centre]).toEqual([false, here]);
  });

  it("ends a glide by itself", () => {
    camera.fling(0.2, 0.05, 0);
    expect(camera.moving).toBe(true);
    expect(run(16)).toBeLessThan(2000);
  });

  it("zooms around the pointer and keeps its limits", () => {
    const under = camera.unproject(620, 260)!;
    camera.zoomAt(2.5, 620, 260);
    const now = camera.project(under);
    expect(now.x).toBeCloseTo(620, 1);
    expect(now.y).toBeCloseTo(260, 1);
    camera.zoomAt(1000, 500, 320);
    expect(camera.zoom).toBe(MAX_ZOOM);
    camera.zoomAt(0.0001, 500, 320);
    expect(camera.zoom).toBe(MIN_ZOOM);
  });

  it("keeps the whole flat map in the frame and lets a larger one move only to its edge", () => {
    camera.projection = "flat";
    camera.set([120, 70]);
    const [west, east, north, south] = [camera.project([-180, 0]), camera.project([180, 0]), camera.project([0, 90]), camera.project([0, -90])];
    expect(west.x).toBeGreaterThanOrEqual(0);
    expect(east.x).toBeLessThanOrEqual(1000);
    expect((west.x + east.x) / 2).toBeCloseTo(500, 3);
    expect((north.y + south.y) / 2).toBeCloseTo(320, 3);
    camera.set([179, 0], 3);
    expect(camera.project([180, 0]).x).toBeGreaterThan(900);
    expect(camera.project([180, 0]).x).toBeLessThanOrEqual(1000);
  });

  it("finds the same place again in both projections", () => {
    for (const projection of ["globe", "flat"] as const) {
      camera.projection = projection;
      camera.set([25, 35], 2);
      const { x, y } = camera.project([23.7, 38]);
      const back = camera.unproject(x, y)!;
      expect(angularDistance(back, [23.7, 38])).toBeLessThan(0.05);
    }
  });
});
