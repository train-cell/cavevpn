import { LINE, NEUTRAL_SLOT, projectFlat, toDegLat, toDegLon, LAKE_SLOT, type GeoPack } from "@cavevpn/atlas";
import type { MapPalette } from "@cavevpn/ui";
import type { CameraController } from "./CameraController";
import { LAND } from "./land";

interface Shapes {
  land: Map<number, Path2D>;
  coast: Path2D;
  border: Path2D;
  disputed: Path2D;
}

/** Points of the pack in map units. y grows downwards, as on a canvas. */
function shapesOf(pack: GeoPack): Shapes {
  const land = new Map<number, Path2D>();
  const { ringPoints, ringStart, ringSlot, linePoints } = pack;
  for (let r = 0; r < ringSlot.length; r++) {
    const slot = ringSlot[r]!;
    let path = land.get(slot);
    if (!path) land.set(slot, (path = new Path2D()));
    for (let i = ringStart[r]!; i < ringStart[r + 1]!; i++) {
      const [x, y] = projectFlat([toDegLon(ringPoints[i * 2]!), toDegLat(ringPoints[i * 2 + 1]!)]);
      if (i === ringStart[r]) path.moveTo(x, -y);
      else path.lineTo(x, -y);
    }
    path.closePath();
  }
  const lines = [new Path2D(), new Path2D(), new Path2D()] as const;
  let pen: { path: Path2D; kind: number } | null = null;
  for (let i = 0; i < linePoints.length; i += 4) {
    const lon = toDegLon(linePoints[i]!);
    const [x, y] = projectFlat([lon, toDegLat(linePoints[i + 1]!)]);
    const kind = linePoints[i + 2]!;
    if (pen) pen.path.lineTo(x, -y);
    if (kind === LINE.end) pen = null;
    else if (!pen || pen.kind !== kind) {
      const path: Path2D = lines[kind as 0 | 1 | 2];
      path.moveTo(x, -y);
      pen = { path, kind };
    }
  }
  return { land, coast: lines[0], border: lines[1], disputed: lines[2] };
}

/** The outline of the world and a line every 30 degrees. */
function frameOf(): { outline: Path2D; grid: Path2D } {
  const outline = new Path2D();
  const grid = new Path2D();
  for (let lat = -90; lat <= 90; lat += 2) {
    const [x, y] = projectFlat([180, lat]);
    outline.lineTo(x, -y);
  }
  for (let lat = 90; lat >= -90; lat -= 2) {
    const [x, y] = projectFlat([-180, lat]);
    outline.lineTo(x, -y);
  }
  outline.closePath();
  for (let lon = -150; lon <= 150; lon += 30) {
    for (let lat = -90; lat <= 90; lat += 3) {
      const [x, y] = projectFlat([lon, lat]);
      if (lat === -90) grid.moveTo(x, -y);
      else grid.lineTo(x, -y);
    }
  }
  for (let lat = -60; lat <= 60; lat += 30) {
    const [x, y] = projectFlat([180, lat]);
    grid.moveTo(-x, -y);
    grid.lineTo(x, -y);
  }
  return { outline, grid };
}

/** The flat map: the same places, colours and camera, without a graphics card. */
export class FlatRenderer {
  private coarse: Shapes | null = null;
  private fine: Shapes | null = null;
  private codes: readonly string[] = [];
  private fineCodes: readonly string[] = [];
  private readonly frame = frameOf();
  private paintings: ReadonlyMap<string, number> = new Map();
  private readonly context: CanvasRenderingContext2D;

  constructor(
    private readonly canvas: HTMLCanvasElement,
    private palette: MapPalette,
  ) {
    const context = canvas.getContext("2d");
    if (!context) throw new Error("no canvas");
    this.context = context;
  }

  get hasGeometry(): boolean {
    return this.coarse !== null;
  }

  setPalette(palette: MapPalette): void {
    this.palette = palette;
  }

  setGeometry(pack: GeoPack, detail: "coarse" | "fine"): void {
    if (detail === "coarse") {
      this.coarse = shapesOf(pack);
      this.codes = pack.codes;
    } else {
      this.fine = shapesOf(pack);
      this.fineCodes = pack.codes;
    }
  }

  setLand(paintings: ReadonlyMap<string, number>): void {
    this.paintings = paintings;
  }

  /** The detailed outline is drawn only when the map stands still. */
  render(camera: CameraController, ratio: number, moving: boolean): void {
    const { width, height } = camera.frame;
    const [w, h] = [Math.round(width * ratio), Math.round(height * ratio)];
    if (this.canvas.width !== w || this.canvas.height !== h) {
      this.canvas.width = w;
      this.canvas.height = h;
    }
    const c = this.context;
    const p = this.palette;
    c.setTransform(1, 0, 0, 1, 0, 0);
    c.clearRect(0, 0, w, h);
    const scale = camera.flatScale * ratio;
    const [cx, cy] = camera.flatCentre();
    c.setTransform(scale, 0, 0, scale, w / 2 - cx * scale, h / 2 + cy * scale);
    c.lineJoin = "round";
    c.fillStyle = p.sea;
    c.fill(this.frame.outline);
    c.save();
    c.clip(this.frame.outline);
    c.lineWidth = ratio / scale;
    c.strokeStyle = p.graticule;
    c.globalAlpha = 0.5;
    c.stroke(this.frame.grid);
    c.globalAlpha = 1;
    const fine = !moving && this.fine !== null && camera.zoom > 1.4;
    const shapes = fine ? this.fine : this.coarse;
    const codes = fine ? this.fineCodes : this.codes;
    if (shapes) {
      const colours = [p.land, p.landWithExit, p.landHover, p.landSelected];
      for (const [slot, path] of shapes.land) {
        if (slot === LAKE_SLOT) continue;
        const state = slot < NEUTRAL_SLOT ? (this.paintings.get(codes[slot]!) ?? LAND.plain) : LAND.plain;
        c.fillStyle = colours[state]!;
        c.fill(path, "evenodd");
      }
      const lakes = shapes.land.get(LAKE_SLOT);
      if (lakes) {
        c.fillStyle = p.sea;
        c.fill(lakes, "evenodd");
      }
      c.strokeStyle = p.border;
      c.lineWidth = (0.8 * ratio) / scale;
      c.stroke(shapes.border);
      c.setLineDash([(4 * ratio) / scale, (3 * ratio) / scale]);
      c.stroke(shapes.disputed);
      c.setLineDash([]);
      c.strokeStyle = p.coast;
      c.globalAlpha = 0.72;
      c.lineWidth = ratio / scale;
      c.stroke(shapes.coast);
      c.globalAlpha = 1;
    }
    c.restore();
    c.strokeStyle = p.coast;
    c.globalAlpha = 0.5;
    c.lineWidth = ratio / scale;
    c.stroke(this.frame.outline);
    c.globalAlpha = 1;
  }

  dispose(): void {
    this.coarse = null;
    this.fine = null;
    this.canvas.width = 0;
    this.canvas.height = 0;
  }
}

