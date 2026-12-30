import type { MapName } from "@cavevpn/atlas";
import { blend, type MapPalette } from "@cavevpn/ui";
import type { CameraController } from "./CameraController";

/** Left, top, right and bottom in logical pixels. */
export type Box = readonly [number, number, number, number];
export const meet = (a: Box, b: Box): boolean => a[0] < b[2] && a[2] > b[0] && a[1] < b[3] && a[3] > b[1];

/** Free room around a name. A map that is full of names is read by nobody, so a small town needs more of it. */
const AIR = 5;
const TOWN_AIR = 18;
/** The scale from which a town counts as small. */
const TOWN = 30;
/** Half of the height of a line. */
const HALF = 8;
/** A country beside something important may stand this much higher or lower. */
const ASIDE = 17;
/** Nearer to the edge of the globe the ground is seen from the side, and a name there says little about its place. */
const TURNED = 0.36;
/** The lower edge of the map fades into the page. */
const FOOT = 0.05;

/** A little of the land in the letters keeps them behind the names of the exits. */
export const nameColour = (map: MapPalette): string => blend(map.label, map.land, 0.8);

/**
 * The names of countries and cities. They belong to the ground: they lie under
 * the exits and the route, and a name that would touch one of these, another
 * name or the edge of the Earth is left out.
 */
export class NameLayer {
  private names: readonly MapName[] = [];
  private widths = new Float32Array(0);
  /** What the last picture shows, and where. */
  shown: { text: string; box: Box }[] = [];

  constructor(private readonly font: string) {}

  set(names: readonly MapName[]): void {
    if (names === this.names) return;
    this.names = names;
    this.forget();
  }

  /** Another font has other widths. */
  forget(): void {
    this.widths = new Float32Array(this.names.length);
  }

  /** `taken` has the room of everything more important. */
  render(c: CanvasRenderingContext2D, camera: CameraController, taken: readonly Box[], map: MapPalette): void {
    const { width, height } = camera.frame;
    const globe = camera.projection === "globe";
    const [m, scale, rim] = [camera.matrix(), camera.pixelsPerDegree, camera.radius * 0.97];
    const full = [...taken];
    this.shown = [];
    c.textBaseline = "middle";
    c.textAlign = "left";
    c.lineJoin = "round";
    c.lineWidth = 3;
    c.strokeStyle = map.labelHalo;
    c.fillStyle = nameColour(map);
    for (let i = 0; i < this.names.length; i++) {
      const name = this.names[i]!;
      if (name.from > scale) continue;
      const v = name.vector;
      const facing = globe ? m[6]! * v[0] + m[7]! * v[1] + m[8]! * v[2] : 1;
      if (facing < TURNED) continue;
      // A city and its country can share a name, such as Luxembourg. Once is enough.
      if (this.shown.some((one) => one.text === name.text)) continue;
      const { x, y } = camera.project(name.point);
      if (x < 0 || y < 0 || x > width || y > height) continue;
      const country = name.kind === "country";
      const air = name.from > TOWN ? TOWN_AIR : AIR;
      c.font = country ? `500 11.5px ${this.font}` : `400 11px ${this.font}`;
      const w = (this.widths[i] ||= c.measureText(name.text).width);
      const places: readonly (readonly [number, number])[] = country
        ? [[x - w / 2, y], [x - w / 2, y - ASIDE], [x - w / 2, y + ASIDE]]
        : [[x + 6, y], [x - 6 - w, y], [x - w / 2, y - 11], [x - w / 2, y + 11]];
      const dot: Box = [x - 3, y - 3, x + 3, y + 3];
      const place = places.find(([px, py]) => {
        if (px < AIR || px + w > width - AIR || py < HALF + AIR || py > height * (1 - FOOT) - HALF) return false;
        if (globe && Math.hypot(Math.abs(px + w / 2 - width / 2) + w / 2, py - height / 2) > rim) return false;
        const box: Box = [px - air, py - HALF - air / 4, px + w + air, py + HALF + air / 4];
        return !full.some((one) => meet(box, one)) && (country || !full.some((one) => meet(dot, one)));
      });
      if (!place) continue;
      const [px, py] = place;
      const box: Box = [px, py - HALF, px + w, py + HALF];
      full.push(box);
      if (!country) full.push(dot);
      this.shown.push({ text: name.text, box });
      if (!country) {
        c.beginPath();
        c.arc(x, y, 2, 0, 7);
        c.stroke();
        c.fill();
      }
      c.strokeText(name.text, px, py);
      c.fillText(name.text, px, py);
    }
  }
}
