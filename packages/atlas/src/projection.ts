import { DEG, RAD, type LonLat } from "./geo.ts";

/**
 * Equal Earth (Šavrič, Patterson, Jenny 2018): an equal-area world map, so a
 * country never looks bigger than it is. Used for the flat map.
 */
const A1 = 1.340264;
const A2 = -0.081106;
const A3 = 0.000893;
const A4 = 0.003796;
const M = Math.sqrt(3) / 2;

export const FLAT_WIDTH = 2 * flatX(180, 0);
export const FLAT_HEIGHT = 2 * flatY(90);

function flatX(lon: number, lat: number): number {
  const theta = Math.asin(M * Math.sin(lat * RAD));
  const t2 = theta * theta;
  const t6 = t2 * t2 * t2;
  return (lon * RAD * Math.cos(theta)) / (M * (A1 + 3 * A2 * t2 + t6 * (7 * A3 + 9 * A4 * t2)));
}

function flatY(lat: number): number {
  const theta = Math.asin(M * Math.sin(lat * RAD));
  const t2 = theta * theta;
  const t6 = t2 * t2 * t2;
  return theta * (A1 + A2 * t2 + t6 * (A3 + A4 * t2));
}

/** Map units, origin at 0°N 0°E, y up. */
export function projectFlat(point: LonLat): [x: number, y: number] {
  return [flatX(point[0], point[1]), flatY(point[1])];
}

/** Null when the position is outside the outline of the world. */
export function unprojectFlat(x: number, y: number): LonLat | null {
  let theta = y / A1;
  for (let i = 0; i < 12; i++) {
    const t2 = theta * theta;
    const t6 = t2 * t2 * t2;
    const f = theta * (A1 + A2 * t2 + t6 * (A3 + A4 * t2)) - y;
    const df = A1 + 3 * A2 * t2 + t6 * (7 * A3 + 9 * A4 * t2);
    const step = f / df;
    theta -= step;
    if (Math.abs(step) < 1e-10) break;
  }
  const s = Math.sin(theta) / M;
  if (!(Math.abs(s) <= 1.0000001)) return null;
  const lat = Math.asin(Math.max(-1, Math.min(1, s))) * DEG;
  const t2 = theta * theta;
  const t6 = t2 * t2 * t2;
  const lon = ((M * x * (A1 + 3 * A2 * t2 + t6 * (7 * A3 + 9 * A4 * t2))) / Math.cos(theta)) * DEG;
  if (!Number.isFinite(lon) || Math.abs(lon) > 180.0001) return null;
  return [Math.max(-180, Math.min(180, lon)), lat];
}
