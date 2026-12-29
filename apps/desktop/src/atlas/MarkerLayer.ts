import { RAD, angularDistance, clusterPoints, greatCircle, splitAtAntimeridian, type Cluster, type ClusterPoint, type LonLat } from "@cavevpn/atlas";
import { MOTION, type MapPalette, type Palette } from "@cavevpn/ui";
import type { CameraController } from "./CameraController";

export type PinState = "active" | "selected" | "plain" | "unavailable";

export interface Pin {
  id: string;
  point: LonLat;
  label: string;
  state: PinState;
}

export interface Route {
  from: LonLat;
  to: LonLat;
  /** A preview is dashed. Only a confirmed connection is solid. */
  kind: "active" | "preview";
}

export interface MarkerScene {
  pins: readonly Pin[];
  routes: readonly Route[];
  /** The home region, only when the person declared one. */
  home: { point: LonLat; label: string } | null;
  /** A chosen place without an exit. */
  place: { point: LonLat; label: string } | null;
}

export type MarkerHit = { kind: "exit"; id: string } | { kind: "group"; ids: string[]; coincident: boolean; point: LonLat };

const PRIORITY: Record<PinState, number> = { active: 0, selected: 1, plain: 2, unavailable: 3 };
/** Pins closer than this many pixels share one sign. */
const GROUP_PIXELS = 30;
/** Half of a 44 pixel target. */
const REACH = 22;
/** How high a route rises over the globe, for each radian of its way and at most. */
const RISE = 0.16;
const HIGHEST = 0.32;
/** A new route draws itself once from its start. Nothing on the map moves for ever. */
const DRAW: Record<Route["kind"], number> = { preview: MOTION.drawer, active: MOTION.cameraMax };
/** The ring that opens once around an exit when its connection is confirmed. */
const RING = 600;

interface Path {
  key: string;
  kind: Route["kind"];
  /** Points with their height over the ground, in pieces for the flat map. */
  parts: { point: LonLat; lift: number }[][];
  length: number;
  to: LonLat;
  /** When it began to draw itself. */
  since: number;
  /** The preview that it takes the place of stays until it has arrived. */
  over: boolean;
}

interface Drawn {
  x: number;
  y: number;
  cluster: Cluster;
}

/** Pins, groups, labels and the route, over either map. */
export class MarkerLayer {
  private scene: MarkerScene = { pins: [], routes: [], home: null, place: null };
  private byId = new Map<string, Pin>();
  private points: ClusterPoint[] = [];
  private clusters: Cluster[] = [];
  private clusteredFor = 0;
  private paths: Path[] = [];
  /** What was there when the map opened did not just happen. */
  private opened = false;
  private drawn: Drawn[] = [];
  private hover: string | null = null;
  private readonly context: CanvasRenderingContext2D;

  constructor(
    private readonly canvas: HTMLCanvasElement,
    private palette: Palette,
    private map: MapPalette,
    private font: string,
  ) {
    const context = canvas.getContext("2d");
    if (!context) throw new Error("no canvas");
    this.context = context;
  }

  setPalette(palette: Palette, map: MapPalette): void {
    this.palette = palette;
    this.map = map;
  }

  setScene(scene: MarkerScene, now: number): void {
    if (scene.pins !== this.scene.pins) {
      this.byId = new Map(scene.pins.map((pin) => [pin.id, pin]));
      this.points = scene.pins.map((pin) => ({ id: pin.id, point: pin.point, priority: PRIORITY[pin.state] }));
      this.clusteredFor = 0;
    }
    if (scene.routes !== this.scene.routes) {
      const before = new Map(this.paths.map((path) => [path.key, path]));
      this.paths = scene.routes.flatMap(({ from, to, kind }): Path[] => {
        const key = `${kind} ${from.join()} ${to.join()}`;
        const known = before.get(key);
        if (known) return [known];
        const line = greatCircle(from, to);
        // One place has no way to itself, and no line is drawn for it.
        if (line.length < 2) return [];
        const way = angularDistance(from, to);
        const top = Math.min(HIGHEST, way * RAD * RISE);
        const parts = splitAtAntimeridian(line).map((part) => part.map((point) => ({ point, lift: top * Math.sin(Math.PI * Math.min(1, angularDistance(from, point) / way)) })));
        return [{ key, kind, parts, length: parts.reduce((sum, part) => sum + part.length, 0), to, since: this.opened ? now : -Infinity, over: kind === "active" && before.has(key.replace("active", "preview")) }];
      });
    }
    this.opened ||= scene.pins.length > 0;
    this.scene = scene;
  }

  setHover(id: string | null): boolean {
    if (id === this.hover) return false;
    this.hover = id;
    return true;
  }

  /** True while a new route is still on its way. */
  render(camera: CameraController, ratio: number, now: number): boolean {
    const { width, height } = camera.frame;
    const [w, h] = [Math.round(width * ratio), Math.round(height * ratio)];
    if (this.canvas.width !== w || this.canvas.height !== h) {
      this.canvas.width = w;
      this.canvas.height = h;
    }
    const c = this.context;
    c.setTransform(ratio, 0, 0, ratio, 0, 0);
    c.clearRect(0, 0, width, height);
    this.group(camera);
    let more = false;
    for (const path of this.paths) {
      const age = camera.still ? Infinity : now - path.since;
      if (path.over && age < DRAW.active) this.drawRoute(c, camera, { ...path, kind: "preview" }, 1);
      this.drawRoute(c, camera, path, Math.min(1, Math.max(0, age / DRAW[path.kind])));
      if (path.kind === "active") this.drawRing(c, camera, path.to, (age - DRAW.active) / RING);
      more ||= age < DRAW[path.kind] + (path.kind === "active" ? RING : 0);
    }
    this.drawPins(c, camera, width, height);
    return more;
  }

  /** Groups only change with the zoom, in steps, so they stay calm while the globe turns. */
  private group(camera: CameraController): void {
    const step = 2 ** (Math.round(Math.log2(camera.pixelsPerDegree) * 4) / 4);
    if (step === this.clusteredFor) return;
    this.clusteredFor = step;
    this.clusters = clusterPoints(this.points, GROUP_PIXELS / step);
  }

  private drawRoute(c: CanvasRenderingContext2D, camera: CameraController, route: Path, done: number): void {
    // Quick at first and calm at the end, like the camera.
    const reach = Math.ceil(route.length * (1 - (1 - done) ** 3));
    const trace = (raised: boolean): void => {
      let left = reach;
      c.beginPath();
      for (const part of route.parts) {
        let open = false;
        for (const { point, lift } of part) {
          if (left-- <= 0) return;
          const at = camera.projectAbove(point, raised ? lift : 0);
          if (at.seen) {
            if (open) c.lineTo(at.x, at.y);
            else c.moveTo(at.x, at.y);
          }
          open = at.seen;
        }
      }
    };
    c.lineCap = "round";
    c.lineJoin = "round";
    if (camera.projection === "globe") {
      // The shadow on the ground shows how high the line is.
      trace(false);
      c.strokeStyle = this.map.labelHalo;
      c.lineWidth = 3;
      c.globalAlpha = 0.35;
      c.stroke();
    }
    trace(true);
    c.setLineDash(route.kind === "preview" ? [2, 7] : []);
    c.strokeStyle = this.map.labelHalo;
    c.lineWidth = 5;
    c.globalAlpha = 0.7;
    c.stroke();
    c.globalAlpha = 1;
    c.strokeStyle = route.kind === "preview" ? this.palette.accent : this.palette.ok;
    c.lineWidth = 2.5;
    c.stroke();
    c.setLineDash([]);
  }

  private drawRing(c: CanvasRenderingContext2D, camera: CameraController, point: LonLat, done: number): void {
    if (done <= 0 || done >= 1) return;
    const at = camera.project(point);
    if (at.facing < 0.04) return;
    c.beginPath();
    c.arc(at.x, at.y, 8 + 26 * (1 - (1 - done) ** 3), 0, 7);
    c.strokeStyle = this.palette.ok;
    c.lineWidth = 2.5;
    c.globalAlpha = 1 - done;
    c.stroke();
    c.globalAlpha = 1;
  }

  private drawPins(c: CanvasRenderingContext2D, camera: CameraController, width: number, height: number): void {
    const { palette, map } = this;
    this.drawn = [];
    for (const cluster of this.clusters) {
      const at = camera.project(cluster.lead.point);
      if (at.facing < 0.04 || at.x < -20 || at.y < -20 || at.x > width + 20 || at.y > height + 20) continue;
      this.drawn.push({ x: at.x, y: at.y, cluster });
    }
    // The most important sign is painted last, on top of its neighbours.
    for (let i = this.drawn.length - 1; i >= 0; i--) {
      const { x, y, cluster } = this.drawn[i]!;
      const pin = this.byId.get(cluster.lead.id)!;
      const many = cluster.members.length;
      const hot = cluster.members.some((m) => m.id === this.hover);
      const strong = pin.state === "active" || pin.state === "selected";
      const radius = (many > 1 ? 11 : strong ? 8 : 6) + (hot ? 2 : 0);
      const colour = pin.state === "active" ? palette.ok : pin.state === "selected" ? palette.accent : palette.text;
      c.beginPath();
      c.arc(x, y, radius + 2, 0, 7);
      c.fillStyle = map.labelHalo;
      c.fill();
      c.beginPath();
      c.arc(x, y, radius, 0, 7);
      if (pin.state === "unavailable") {
        c.setLineDash([3, 2.5]);
        c.strokeStyle = palette.text2;
        c.lineWidth = 1.75;
        c.stroke();
        c.setLineDash([]);
      } else {
        c.fillStyle = colour;
        c.fill();
      }
      if (many > 1) {
        c.fillStyle = pin.state === "unavailable" ? palette.text : map.labelHalo;
        c.font = `600 11px ${this.font}`;
        c.textAlign = "center";
        c.textBaseline = "middle";
        c.fillText(many > 99 ? "99+" : String(many), x, y + 0.5);
      } else if (pin.state === "active") {
        c.beginPath();
        c.arc(x, y, 3, 0, 7);
        c.fillStyle = map.labelHalo;
        c.fill();
      }
      // The ring says it without a colour, also around a group that holds the chosen one.
      if (pin.state === "selected") {
        c.beginPath();
        c.arc(x, y, radius + 4, 0, 7);
        c.strokeStyle = palette.accent;
        c.lineWidth = 2;
        c.stroke();
      }
    }
    this.drawLabels(c, camera, width, height);
  }

  /**
   * Labels try right, left, above and below, always in this order, and are left
   * out when none is free. The active and the chosen one are never left out.
   */
  private drawLabels(c: CanvasRenderingContext2D, camera: CameraController, width: number, height: number): void {
    const taken: [number, number, number, number][] = this.drawn.map(({ x, y }) => [x - 12, y - 12, x + 12, y + 12]);
    c.font = `500 13px ${this.font}`;
    c.textBaseline = "middle";
    c.lineJoin = "round";
    const write = (text: string, x: number, y: number, gap: number, must: boolean): void => {
      const w = c.measureText(text).width;
      const places: [number, number][] = [[x + gap, y], [x - gap - w, y], [x - w / 2, y - gap - 7], [x - w / 2, y + gap + 7]];
      const free = places.find(([px, py]) => {
        if (px < 4 || px + w > width - 4 || py < 10 || py > height - 10) return false;
        return !taken.some((t) => px < t[2] && px + w > t[0] && py - 9 < t[3] && py + 9 > t[1] && !(x >= t[0] && x <= t[2] && y >= t[1] && y <= t[3]));
      });
      const spot = free ?? (must ? places[0]! : null);
      if (!spot) return;
      taken.push([spot[0] - 4, spot[1] - 9, spot[0] + w + 4, spot[1] + 9]);
      c.textAlign = "left";
      c.strokeStyle = this.map.labelHalo;
      c.lineWidth = 4;
      c.strokeText(text, spot[0], spot[1]);
      c.fillStyle = this.map.label;
      c.fillText(text, spot[0], spot[1]);
    };
    const { home, place } = this.scene;
    if (home) {
      const at = camera.project(home.point);
      if (at.facing > 0.04) {
        this.sign(c, at.x, at.y, "home");
        write(home.label, at.x, at.y, 12, true);
      }
    }
    if (place) {
      const at = camera.project(place.point);
      if (at.facing > 0.04) {
        this.sign(c, at.x, at.y, "place");
        write(place.label, at.x, at.y, 12, true);
      }
    }
    let written = 0;
    for (const { x, y, cluster } of this.drawn) {
      const pin = this.byId.get(cluster.lead.id)!;
      const must = pin.state === "active" || pin.state === "selected" || cluster.members.some((m) => m.id === this.hover);
      if (!must && (written >= 14 || cluster.members.length > 1)) continue;
      write(pin.label, x, y, cluster.members.length > 1 ? 16 : 13, must);
      written++;
    }
  }

  private sign(c: CanvasRenderingContext2D, x: number, y: number, kind: "home" | "place"): void {
    c.beginPath();
    if (kind === "home") {
      c.moveTo(x, y - 7);
      c.lineTo(x + 7, y);
      c.lineTo(x, y + 7);
      c.lineTo(x - 7, y);
      c.closePath();
    } else c.arc(x, y, 6, 0, 7);
    c.lineWidth = 5;
    c.strokeStyle = this.map.labelHalo;
    c.stroke();
    c.lineWidth = 2;
    c.strokeStyle = kind === "home" ? this.palette.text : this.palette.accent;
    c.stroke();
  }

  /** Positions are logical pixels of the canvas. The nearest sign wins. */
  hit(x: number, y: number): MarkerHit | null {
    let best: Drawn | null = null;
    let near = REACH;
    for (const drawn of this.drawn) {
      const distance = Math.hypot(drawn.x - x, drawn.y - y);
      if (distance < near) {
        near = distance;
        best = drawn;
      }
    }
    if (!best) return null;
    const { cluster } = best;
    if (cluster.members.length === 1) return { kind: "exit", id: cluster.lead.id };
    return { kind: "group", ids: cluster.members.map((m) => m.id), coincident: cluster.coincident, point: cluster.lead.point };
  }

  dispose(): void {
    this.canvas.width = 0;
    this.canvas.height = 0;
    this.drawn = [];
    this.clusters = [];
  }
}
