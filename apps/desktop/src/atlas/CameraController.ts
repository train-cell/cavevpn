import { DEG, FLAT_HEIGHT, FLAT_WIDTH, RAD, angularDistance, clamp, projectFlat, toLonLat, toVec, unprojectFlat, wrapLon, type LonLat, type Vec3 } from "@cavevpn/atlas";
import { MOTION } from "@cavevpn/ui";

export type Projection = "globe" | "flat";

/** Place of the map on the canvas, in logical pixels. */
export interface Frame {
  width: number;
  height: number;
  /** Diameter of the whole Earth at zoom 1. */
  diameter: number;
}

/** A click may shake a little. More than this and it is a drag. */
export const DRAG_THRESHOLD = 5;
export const MIN_ZOOM = 1;
export const MAX_ZOOM = 12;
/** North always stays up, and this limit keeps the view from turning over a pole. */
const MAX_LAT = 88;

/** A quiet first view when neither an exit nor a home region is known. */
export const NEUTRAL_VIEW: LonLat = [12, 18];

interface Move {
  from: LonLat;
  to: LonLat;
  axis: Vec3 | null;
  angle: number;
  zoomFrom: number;
  zoomTo: number;
  start: number;
  ms: number;
}

const ease = (t: number): number => 1 - (1 - t) ** 3;

/**
 * Holds what is in the middle of the view and how close it is. It knows nothing
 * about drawing: the globe and the flat map read the same numbers, so switching
 * between them keeps the place.
 */
export class CameraController {
  centre: LonLat = NEUTRAL_VIEW;
  zoom = 1;
  projection: Projection = "globe";
  frame: Frame = { width: 1, height: 1, diameter: 1 };

  private calm = false;
  private move: Move | null = null;
  private spin: { lon: number; lat: number; last: number } | null = null;
  private rotation: readonly number[] = [];
  private rotationFor: LonLat | null = null;

  constructor(private readonly changed: () => void) {}

  /** Movement is turned off by the person or by the system. The camera then jumps. */
  get still(): boolean {
    return this.calm;
  }
  /** Somebody who turns movement off means the flight that is under way too. It ends at once where it was going. */
  set still(calm: boolean) {
    this.calm = calm;
    if (!calm || !this.moving) return;
    const [to, zoom] = this.move ? [this.move.to, this.move.zoomTo] : [this.centre, this.zoom];
    this.stop();
    this.set(to, zoom);
  }

  get moving(): boolean {
    return this.move !== null || this.spin !== null;
  }

  /** Radius of the globe, or half of the width of the flat map. */
  get radius(): number {
    return (this.frame.diameter / 2) * this.zoom;
  }

  /** Pixels for one unit of the flat projection. */
  get flatScale(): number {
    const { width, height } = this.frame;
    return Math.min((width * 0.94) / FLAT_WIDTH, (height * 0.9) / FLAT_HEIGHT) * this.zoom;
  }

  /** Pixels for one degree near the middle. Used to group pins and to choose detail. */
  get pixelsPerDegree(): number {
    return this.projection === "globe" ? this.radius * RAD : this.flatScale * (FLAT_WIDTH / 360);
  }

  /**
   * What the flat map has in its middle. It follows the camera as far as the
   * edges allow, so a map that fits stays in the middle and a larger one never
   * shows empty space beside itself.
   */
  flatCentre(): readonly [number, number] {
    const [x, y] = projectFlat(this.centre);
    return this.fit(x, y);
  }

  private fit(x: number, y: number): readonly [number, number] {
    const { width, height } = this.frame;
    const scale = this.flatScale;
    const roomX = Math.max(0, FLAT_WIDTH / 2 - (width * 0.47) / scale);
    const roomY = Math.max(0, FLAT_HEIGHT / 2 - (height * 0.45) / scale);
    return [clamp(x, -roomX, roomX), clamp(y, -roomY, roomY)];
  }

  set(centre: LonLat, zoom = this.zoom): void {
    this.centre = [wrapLon(centre[0]), clamp(centre[1], -MAX_LAT, MAX_LAT)];
    this.zoom = clamp(zoom, MIN_ZOOM, MAX_ZOOM);
    this.changed();
  }

  stop(): void {
    this.move = null;
    this.spin = null;
  }

  /** Turns along the great circle, which has no jump at 180° or near a pole. */
  moveTo(point: LonLat, zoom: number, now: number): void {
    this.stop();
    const to: LonLat = [wrapLon(point[0]), clamp(point[1], -MAX_LAT, MAX_LAT)];
    const target = clamp(zoom, MIN_ZOOM, MAX_ZOOM);
    const angle = angularDistance(this.centre, to);
    if (this.still || (angle < 0.01 && Math.abs(target - this.zoom) < 0.01)) {
      this.set(to, target);
      return;
    }
    const share = clamp(Math.max(angle / 120, Math.abs(Math.log2(target / this.zoom)) / 3), 0, 1);
    this.move = {
      from: this.centre,
      to,
      axis: sideways(this.centre, to),
      angle: angle * RAD,
      zoomFrom: this.zoom,
      zoomTo: target,
      start: now,
      ms: MOTION.cameraMin + (MOTION.cameraMax - MOTION.cameraMin) * share,
    };
    this.changed();
  }

  /** The first picture turns the last bit of the way to its place, once. */
  arrive(now: number): void {
    if (this.still || this.moving) return;
    const [to, zoom] = [this.centre, this.zoom];
    this.set([to[0] - 40, to[1] * 0.6], zoom);
    this.moveTo(to, zoom, now);
    if (this.move) this.move.ms = MOTION.cameraMax;
  }

  /** Moves the animation on. False when nothing is left to do. */
  tick(now: number): boolean {
    if (this.move) {
      const { from, to, axis, angle, zoomFrom, zoomTo, start, ms } = this.move;
      const t = clamp((now - start) / ms, 0, 1);
      const e = ease(t);
      if (t >= 1 || !axis) this.centre = t >= 1 ? to : from;
      else {
        const v = toVec(from);
        const [c, s] = [Math.cos(angle * e), Math.sin(angle * e)];
        this.centre = toLonLat([v[0] * c + axis[0] * s, v[1] * c + axis[1] * s, v[2] * c + axis[2] * s]);
      }
      this.zoom = zoomFrom * (zoomTo / zoomFrom) ** e;
      if (t >= 1) this.move = null;
      return true;
    }
    if (this.spin) {
      const dt = Math.min(48, now - this.spin.last);
      this.spin.last = now;
      const { lon, lat } = this.spin;
      this.centre = [wrapLon(this.centre[0] + lon * dt), clamp(this.centre[1] + lat * dt, -MAX_LAT, MAX_LAT)];
      const slow = Math.exp(-dt / 130);
      this.spin.lon *= slow;
      this.spin.lat *= slow;
      if (Math.hypot(this.spin.lon, this.spin.lat) * this.pixelsPerDegree < 0.012) this.spin = null;
      return true;
    }
    return false;
  }

  /** A short glide after a quick drag. It always ends by itself. */
  fling(lonPerMs: number, latPerMs: number, now: number): void {
    if (this.still || this.projection === "flat") return;
    const speed = Math.hypot(lonPerMs, latPerMs) * this.pixelsPerDegree;
    if (speed < 0.12) return;
    const limit = Math.min(1, 1.6 / speed);
    this.spin = { lon: lonPerMs * limit, lat: latPerMs * limit, last: now };
    this.changed();
  }

  /** Turns so that `held`, the place under the pointer when it went down, stays under it. */
  drag(held: LonLat, x: number, y: number): void {
    const { width, height } = this.frame;
    if (this.projection === "flat") {
      const [px, py] = projectFlat(held);
      const scale = this.flatScale;
      const next = unprojectFlat(...this.fit(px - (x - width / 2) / scale, py + (y - height / 2) / scale));
      if (next) this.set(next);
      else this.changed();
      return;
    }
    const r = this.radius;
    let vx = (x - width / 2) / r;
    let vy = -(y - height / 2) / r;
    const length = Math.hypot(vx, vy);
    if (length > 0.985) {
      vx *= 0.985 / length;
      vy *= 0.985 / length;
    }
    const vz = Math.sqrt(Math.max(0, 1 - vx * vx - vy * vy));
    // Solve for the latitude first: vy·cos(φ) + vz·sin(φ) = sin(held latitude).
    const norm = Math.hypot(vy, vz);
    const middle = Math.atan2(vz, vy);
    const open = Math.acos(clamp(Math.sin(held[1] * RAD) / norm, -1, 1));
    const now = this.centre[1] * RAD;
    const [a, b] = [middle - open, middle + open];
    const lat = clamp(Math.abs(a - now) < Math.abs(b - now) ? a : b, -MAX_LAT * RAD, MAX_LAT * RAD);
    const lon = held[0] - Math.atan2(vx, vz * Math.cos(lat) - vy * Math.sin(lat)) * DEG;
    this.set([lon, lat * DEG]);
  }

  /** Zooms and keeps the place under the pointer where it is, or brings the one that is held there. */
  zoomAt(factor: number, x: number, y: number, held: LonLat | null = null): void {
    const next = clamp(this.zoom * factor, MIN_ZOOM, MAX_ZOOM);
    if (next === this.zoom && !held) return;
    const under = held ?? this.unproject(x, y);
    this.stop();
    this.zoom = next;
    if (under) this.drag(under, x, y);
    else this.changed();
  }

  /** World to view, row by row. +x right, +y up, +z towards the person. */
  matrix(): readonly number[] {
    if (this.rotationFor !== this.centre) {
      const [lon, lat] = [this.centre[0] * RAD, this.centre[1] * RAD];
      const [cl, sl, cp, sp] = [Math.cos(lon), Math.sin(lon), Math.cos(lat), Math.sin(lat)];
      this.rotation = [cl, 0, -sl, -sp * sl, cp, -sp * cl, cp * sl, sp, cp * cl];
      this.rotationFor = this.centre;
    }
    return this.rotation;
  }

  /** Logical pixels, and how far the place faces the person (0 is the edge, below it the far side). */
  project(point: LonLat): { x: number; y: number; facing: number } {
    const { width, height } = this.frame;
    if (this.projection === "flat") {
      const [px, py] = projectFlat(point);
      const [cx, cy] = this.flatCentre();
      const scale = this.flatScale;
      return { x: width / 2 + (px - cx) * scale, y: height / 2 - (py - cy) * scale, facing: 1 };
    }
    const v = toVec(point);
    const m = this.matrix();
    const r = this.radius;
    return {
      x: width / 2 + r * (m[0]! * v[0] + m[1]! * v[1] + m[2]! * v[2]),
      y: height / 2 - r * (m[3]! * v[0] + m[4]! * v[1] + m[5]! * v[2]),
      facing: m[6]! * v[0] + m[7]! * v[1] + m[8]! * v[2],
    };
  }

  /**
   * The same for a point above the ground, `lift` in radii of the Earth. It can
   * be seen beyond the edge, until the Earth itself is in the way.
   */
  projectAbove(point: LonLat, lift: number): { x: number; y: number; seen: boolean } {
    const at = this.project(point);
    if (this.projection === "flat") return { x: at.x, y: at.y, seen: true };
    const { width, height } = this.frame;
    const x = (at.x - width / 2) * (1 + lift);
    const y = (at.y - height / 2) * (1 + lift);
    return { x: width / 2 + x, y: height / 2 + y, seen: at.facing >= 0 || Math.hypot(x, y) >= this.radius };
  }

  /** The place under a pixel, or null beside the Earth. */
  unproject(x: number, y: number): LonLat | null {
    const { width, height } = this.frame;
    if (this.projection === "flat") {
      const [cx, cy] = this.flatCentre();
      const scale = this.flatScale;
      return unprojectFlat(cx + (x - width / 2) / scale, cy - (y - height / 2) / scale);
    }
    const r = this.radius;
    const vx = (x - width / 2) / r;
    const vy = -(y - height / 2) / r;
    const rest = 1 - vx * vx - vy * vy;
    if (rest < 0) return null;
    const vz = Math.sqrt(rest);
    const m = this.matrix();
    return toLonLat([m[0]! * vx + m[3]! * vy + m[6]! * vz, m[1]! * vx + m[4]! * vy + m[7]! * vz, m[2]! * vx + m[5]! * vy + m[8]! * vz]);
  }
}

/** Direction from `a` towards `b` on the surface. Null for equal places. */
function sideways(a: LonLat, b: LonLat): Vec3 | null {
  const va = toVec(a);
  let vb = toVec(b);
  let d = va[0] * vb[0] + va[1] * vb[1] + va[2] * vb[2];
  if (d < -0.99999) {
    // Opposite places have no shortest way. Go over the nearer pole.
    vb = [0, a[1] < 0 ? -1 : 1, 0];
    d = va[1] * vb[1];
  }
  const s: Vec3 = [vb[0] - va[0] * d, vb[1] - va[1] * d, vb[2] - va[2] * d];
  const length = Math.hypot(s[0], s[1], s[2]);
  return length < 1e-9 ? null : [s[0] / length, s[1] / length, s[2] / length];
}
