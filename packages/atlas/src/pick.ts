import { LAKE_SLOT, NEUTRAL_SLOT, GEO_SCALE, type GeoPack } from "./pack.ts";
import type { LonLat } from "./geo.ts";

/** Finds the country under a position from the rings of a geometry pack. */
export class CountryPicker {
  private readonly boxes: Int16Array;

  constructor(private readonly pack: GeoPack) {
    const { ringPoints, ringStart } = pack;
    const rings = pack.ringSlot.length;
    this.boxes = new Int16Array(rings * 4);
    for (let r = 0; r < rings; r++) {
      let [x0, y0, x1, y1] = [GEO_SCALE, GEO_SCALE, -GEO_SCALE, -GEO_SCALE];
      for (let i = ringStart[r]! * 2; i < ringStart[r + 1]! * 2; i += 2) {
        const x = ringPoints[i]!;
        const y = ringPoints[i + 1]!;
        if (x < x0) x0 = x;
        if (x > x1) x1 = x;
        if (y < y0) y0 = y;
        if (y > y1) y1 = y;
      }
      this.boxes.set([x0, y0, x1, y1], r * 4);
    }
  }

  at(point: LonLat): string | null {
    const x = (point[0] / 180) * GEO_SCALE;
    const y = (point[1] / 90) * GEO_SCALE;
    const { ringPoints, ringStart, ringSlot, codes } = this.pack;
    const inside = new Map<number, boolean>();
    for (let r = 0; r < ringSlot.length; r++) {
      const b = r * 4;
      if (x < this.boxes[b]! || x > this.boxes[b + 2]! || y < this.boxes[b + 1]! || y > this.boxes[b + 3]!) continue;
      let odd = false;
      const end = ringStart[r + 1]! * 2;
      for (let i = ringStart[r]! * 2, j = end - 2; i < end; j = i, i += 2) {
        const yi = ringPoints[i + 1]!;
        const yj = ringPoints[j + 1]!;
        if (yi > y !== yj > y && x < ((ringPoints[j]! - ringPoints[i]!) * (y - yi)) / (yj - yi) + ringPoints[i]!) odd = !odd;
      }
      const slot = ringSlot[r]!;
      if (odd) inside.set(slot, !(inside.get(slot) ?? false));
    }
    for (const [slot, hit] of inside) if (hit && slot !== LAKE_SLOT && slot !== NEUTRAL_SLOT) return codes[slot] ?? null;
    return null;
  }
}
