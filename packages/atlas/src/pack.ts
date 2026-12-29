/**
 * Binary geometry. Every section is a typed array view over the downloaded
 * buffer: nothing is parsed or copied, and the positions go to the graphics
 * card as they are. Degrees are stored as 16-bit fractions of 180 and 90.
 */
export const GEO_MAGIC = 0x31415643; // "CVA1", little endian
export const GEO_SCALE = 32767;

/** Country slot that means "lake", painted like the sea. */
export const LAKE_SLOT = 255;
/** Land that no ISO entry covers. Drawn, never selectable. */
export const NEUTRAL_SLOT = 254;

export const LINE = { coast: 0, border: 1, disputed: 2, end: -1 } as const;

export interface GeoPack {
  /** Country codes, by slot. */
  readonly codes: readonly string[];
  /** lon, lat, slot, 0 */
  readonly meshPoints: Int16Array;
  readonly meshIndex: Uint32Array;
  /** lon, lat, line class, 0. Segment i joins point i and i+1 unless its class is -1. */
  readonly linePoints: Int16Array;
  /** lon, lat of every closed ring, used by the flat map and to find a country under a point. */
  readonly ringPoints: Int16Array;
  /** Start of each ring in points, with the total at the end. */
  readonly ringStart: Uint32Array;
  /** Country slot of each ring. A hole has the slot of its country as well. */
  readonly ringSlot: Uint16Array;
}

export const toDegLon = (v: number): number => (v / GEO_SCALE) * 180;
export const toDegLat = (v: number): number => (v / GEO_SCALE) * 90;

export class AtlasPackError extends Error {}

export function decodeGeo(buffer: ArrayBuffer): GeoPack {
  if (buffer.byteLength < 40) throw new AtlasPackError("too short");
  const head = new Uint32Array(buffer, 0, 10);
  if (head[0] !== GEO_MAGIC) throw new AtlasPackError("not an atlas pack");
  const [, codeBytes, meshPointCount, indexCount, linePointCount, ringPointCount, ringCount, total] = head as unknown as number[];
  if (total !== buffer.byteLength) throw new AtlasPackError("wrong length");
  let at = 40;
  const take = (bytes: number): number => {
    const start = at;
    at += Math.ceil(bytes / 4) * 4;
    if (at > buffer.byteLength) throw new AtlasPackError("truncated section");
    return start;
  };
  const codes = new TextDecoder().decode(new Uint8Array(buffer, take(codeBytes!), codeBytes)).split(",");
  const pack: GeoPack = {
    codes,
    meshPoints: new Int16Array(buffer, take(meshPointCount! * 8), meshPointCount! * 4),
    meshIndex: new Uint32Array(buffer, take(indexCount! * 4), indexCount),
    linePoints: new Int16Array(buffer, take(linePointCount! * 8), linePointCount! * 4),
    ringPoints: new Int16Array(buffer, take(ringPointCount! * 4), ringPointCount! * 2),
    ringStart: new Uint32Array(buffer, take((ringCount! + 1) * 4), ringCount! + 1),
    ringSlot: new Uint16Array(buffer, take(ringCount! * 2), ringCount),
  };
  if (codes.length === 0 || indexCount! % 3 !== 0) throw new AtlasPackError("inconsistent counts");
  return pack;
}
