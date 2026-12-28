/**
 * Geography is WGS84 degrees everywhere. Radians and vectors exist only inside
 * these functions. A point is `[lon, lat]`, east and north positive.
 *
 * World axes: +Z leaves the sphere at 0°N 0°E, +X at 0°N 90°E, +Y at the north
 * pole. Looking down -Z therefore shows east on the right and north at the top.
 */
export type LonLat = readonly [lon: number, lat: number];
export type Vec3 = readonly [x: number, y: number, z: number];

export const RAD = Math.PI / 180;
export const DEG = 180 / Math.PI;

export const clamp = (value: number, min: number, max: number): number => Math.min(max, Math.max(min, value));

/** Longitude in [-180, 180). */
export function wrapLon(lon: number): number {
  const wrapped = ((((lon + 180) % 360) + 360) % 360) - 180;
  return Object.is(wrapped, -0) ? 0 : wrapped;
}

/** Null for anything that is not a real position. Zero is a real position. */
export function validPoint(lon: unknown, lat: unknown): LonLat | null {
  if (typeof lon !== "number" || typeof lat !== "number") return null;
  if (!Number.isFinite(lon) || !Number.isFinite(lat)) return null;
  if (lat < -90 || lat > 90 || lon < -180 || lon > 180) return null;
  return [lon, lat];
}

export function toVec(point: LonLat): Vec3 {
  const lon = point[0] * RAD;
  const lat = point[1] * RAD;
  const c = Math.cos(lat);
  return [c * Math.sin(lon), Math.sin(lat), c * Math.cos(lon)];
}

export function toLonLat(v: Vec3): LonLat {
  const r = Math.hypot(v[0], v[1], v[2]) || 1;
  const lat = Math.asin(clamp(v[1] / r, -1, 1)) * DEG;
  const lon = v[0] === 0 && v[2] === 0 ? 0 : Math.atan2(v[0], v[2]) * DEG;
  return [lon, lat];
}

const dot = (a: Vec3, b: Vec3): number => a[0] * b[0] + a[1] * b[1] + a[2] * b[2];
const cross = (a: Vec3, b: Vec3): Vec3 => [
  a[1] * b[2] - a[2] * b[1],
  a[2] * b[0] - a[0] * b[2],
  a[0] * b[1] - a[1] * b[0],
];

/** Angle between two places in degrees. Stable for equal and opposite points. */
export function angularDistance(a: LonLat, b: LonLat): number {
  const va = toVec(a);
  const vb = toVec(b);
  const c = cross(va, vb);
  return Math.atan2(Math.hypot(c[0], c[1], c[2]), dot(va, vb)) * DEG;
}

/**
 * Points along the shorter great circle. Opposite points have no unique
 * shortest path, so the path over the nearer pole is used: it is always
 * defined and never produces NaN. Equal points give a single point.
 */
export function greatCircle(a: LonLat, b: LonLat, steps = 96): LonLat[] {
  const angle = angularDistance(a, b) * RAD;
  if (angle < 1e-6) return [a];
  const va = toVec(a);
  let vb = toVec(b);
  let axis = cross(va, vb);
  let len = Math.hypot(axis[0], axis[1], axis[2]);
  if (len < 1e-6) {
    const pole: Vec3 = Math.abs(a[1]) > 89 ? [1, 0, 0] : [0, a[1] < 0 ? -1 : 1, 0];
    axis = cross(va, pole);
    len = Math.hypot(axis[0], axis[1], axis[2]);
    vb = [-va[0], -va[1], -va[2]];
  }
  const n: Vec3 = [axis[0] / len, axis[1] / len, axis[2] / len];
  const side = cross(n, va);
  const out: LonLat[] = [];
  for (let i = 0; i <= steps; i++) {
    const t = (angle * i) / steps;
    const c = Math.cos(t);
    const s = Math.sin(t);
    out.push(toLonLat([va[0] * c + side[0] * s, va[1] * c + side[1] * s, va[2] * c + side[2] * s]));
  }
  out[0] = a;
  out[steps] = b;
  return out;
}

/** Splits a path where it crosses the ±180° meridian, closing both pieces on it. */
export function splitAtAntimeridian(path: readonly LonLat[]): LonLat[][] {
  const parts: LonLat[][] = [];
  let current: LonLat[] = [];
  path.forEach((point, i) => {
    const previous = path[i - 1];
    if (previous && Math.abs(point[0] - previous[0]) > 180) {
      const east = previous[0] > 0;
      const unwrapped = point[0] + (east ? 360 : -360);
      const edge = east ? 180 : -180;
      const span = unwrapped - previous[0];
      const lat = span === 0 ? point[1] : previous[1] + ((point[1] - previous[1]) * (edge - previous[0])) / span;
      current.push([edge, lat]);
      parts.push(current);
      current = [[-edge, lat]];
    }
    current.push(point);
  });
  if (current.length) parts.push(current);
  return parts;
}

const degrees = {
  el: new Intl.NumberFormat("el", { minimumFractionDigits: 1, maximumFractionDigits: 1 }),
  en: new Intl.NumberFormat("en", { minimumFractionDigits: 1, maximumFractionDigits: 1 }),
};

/** "38,0° Β 23,7° Α" in Greek, "38.0° N 23.7° E" in English. */
export function formatCoordinates(point: LonLat, lang: "el" | "en"): string {
  const number = degrees[lang];
  const [n, s, e, w] = lang === "el" ? ["Β", "Ν", "Α", "Δ"] : ["N", "S", "E", "W"];
  const lat = `${number.format(Math.abs(point[1]))}° ${point[1] < 0 ? s : n}`;
  const lon = `${number.format(Math.abs(point[0]))}° ${point[0] < 0 ? w : e}`;
  return `${lat}  ${lon}`;
}
