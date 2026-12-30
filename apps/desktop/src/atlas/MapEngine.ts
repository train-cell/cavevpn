import { RAD, angularDistance, greatCircle, type LonLat, type MapName } from "@cavevpn/atlas";
import { MAP_PALETTE, PALETTE, globeDiameter, type ThemeName } from "@cavevpn/ui";
import { loadCoarse, loadFine, loadPicker, loadRelief } from "./assets";
import { CameraController, DRAG_THRESHOLD, MAX_ZOOM, type Projection } from "./CameraController";
import { FlatRenderer } from "./FlatRenderer";
import type { GlobeRenderer } from "./GlobeRenderer";
import { keepGlobe, takeGlobe } from "./globeShelf";
import { MarkerLayer, type MarkerHit, type MarkerScene } from "./MarkerLayer";
import type { Box } from "./NameLayer";

/** `lost` means that the graphics card gave up. The list works on, and the flat map follows. */
export type MapStatus = "loading" | "globe" | "flat" | "lost" | "none";

export interface MapEvents {
  onStatus(status: MapStatus): void;
  onExit(id: string): void;
  onGroup(group: Extract<MarkerHit, { kind: "group" }>, x: number, y: number): void;
  onCountry(code: string): void;
  onEmpty(): void;
  onCentre(point: LonLat): void;
}

/** A person can turn this off, and it keeps large screens from drawing too much. */
const MAX_RATIO = 2;
const FONT = '"Inter", system-ui, sans-serif';

/** Running maps, so a benchmark can count their frames. */
export const running = new Set<MapEngine>();

/**
 * Owns the canvases, the input and the one place that asks for a frame. A frame
 * is drawn only after something called `invalidate`, so an idle map costs
 * nothing. React never renders while the Earth turns.
 */
export class MapEngine {
  readonly camera = new CameraController(() => this.invalidate());
  /** Frames drawn since the start. */
  frames = 0;
  /** The person has moved the map, so nothing moves it for them. */
  touched = false;

  private readonly globeCanvas: HTMLCanvasElement;
  private readonly flatCanvas = document.createElement("canvas");
  private readonly signCanvas = document.createElement("canvas");
  private readonly signs: MarkerLayer;
  private globe: GlobeRenderer | null;
  private refined: boolean;
  /** Parts of the map that are still on their way. */
  private coming = 0;
  private flat: FlatRenderer | null = null;
  private status: MapStatus = "loading";
  private wanted: Projection | null = null;
  private theme: ThemeName;
  private land: ReadonlyMap<string, number> = new Map();
  private request = 0;
  private settle = 0;
  private readonly off = new AbortController();
  private readonly sizes: ResizeObserver;
  private box: DOMRect | null = null;
  /** What stands above the map, in its own pixels. */
  private above: Box[] = [];

  private readonly pointers = new Map<number, { x: number; y: number }>();
  private held: LonLat | null = null;
  private pressed: { x: number; y: number; dragged: boolean } | null = null;
  /** Something draws itself, such as a new route. */
  private drawing = false;
  private pinch: { distance: number; zoom: number; held: LonLat | null } | null = null;
  private trail: { t: number; lon: number; lat: number }[] = [];
  private gestureZoom = 1;

  constructor(
    private readonly root: HTMLElement,
    private readonly events: MapEvents,
    theme: ThemeName,
  ) {
    this.theme = theme;
    const kept = takeGlobe();
    this.globeCanvas = kept?.canvas ?? document.createElement("canvas");
    this.globe = kept?.globe ?? null;
    this.refined = kept?.refined ?? false;
    this.globe?.setPalette(MAP_PALETTE[theme]);
    this.globeCanvas.addEventListener("webglcontextlost", (event) => this.lose(event), { signal: this.off.signal });
    this.signs = new MarkerLayer(this.signCanvas, PALETTE[theme], MAP_PALETTE[theme], FONT);
    for (const canvas of [this.globeCanvas, this.flatCanvas, this.signCanvas]) {
      canvas.className = "map__canvas";
      canvas.setAttribute("aria-hidden", "true");
    }
    root.append(this.globeCanvas, this.flatCanvas, this.signCanvas);
    this.sizes = new ResizeObserver(() => this.measure());
    this.sizes.observe(root);
    this.measure();
    this.listen();
    running.add(this);
    // A weight that only the map uses arrives after its first picture.
    document.fonts?.addEventListener(
      "loadingdone",
      () => {
        this.signs.fontsChanged();
        this.invalidate();
      },
      { signal: this.off.signal },
    );
  }

  // Drawing ---------------------------------------------------------------

  invalidate(): void {
    if (this.request || this.off.signal.aborted) return;
    this.request = requestAnimationFrame((now) => {
      this.request = 0;
      this.draw(now);
    });
  }

  private draw(now: number): void {
    this.frames++;
    const moving = this.camera.tick(now);
    const ratio = Math.min(window.devicePixelRatio || 1, MAX_RATIO);
    let more = false;
    if (this.camera.projection === "globe") more = this.globe?.render(this.camera, ratio, now, this.camera.still) ?? false;
    else this.flat?.render(this.camera, ratio, moving || this.pressed !== null);
    more = this.signs.render(this.camera, ratio, now) || more;
    this.drawing = more;
    this.events.onCentre(this.camera.centre);
    if (more || this.camera.moving) this.invalidate();
    else if (moving && this.camera.projection === "flat") this.invalidate();
  }

  private measure(): void {
    const box = this.root.getBoundingClientRect();
    this.box = box;
    const [width, height] = [Math.max(1, Math.round(box.width)), Math.max(1, Math.round(box.height))];
    this.camera.frame = { width, height, diameter: globeDiameter(width, height) };
    this.lookAbove();
    this.invalidate();
  }

  // What to show ----------------------------------------------------------

  setTheme(theme: ThemeName): void {
    if (theme === this.theme) return;
    this.theme = theme;
    this.globe?.setPalette(MAP_PALETTE[theme]);
    this.flat?.setPalette(MAP_PALETTE[theme]);
    this.signs.setPalette(PALETTE[theme], MAP_PALETTE[theme]);
    this.invalidate();
  }

  setScene(scene: MarkerScene): void {
    this.signs.setScene(scene, performance.now());
    this.lookAbove();
    this.invalidate();
  }

  setNames(names: readonly MapName[]): void {
    this.signs.setNames(names);
    this.lookAbove();
    this.invalidate();
  }

  /** Finds what the page has put above the map. It changes with the scene and with the size, and not while the map moves. */
  private lookAbove(): void {
    const { left, top } = this.box ?? this.root.getBoundingClientRect();
    this.above = [...(this.root.parentElement?.querySelectorAll("[data-above-map]") ?? [])].map((element) => {
      const box = element.getBoundingClientRect();
      return [box.left - left, box.top - top, box.right - left, box.bottom - top];
    });
    this.signs.setCovered(this.above);
  }

  setLand(land: ReadonlyMap<string, number>): void {
    this.land = land;
    this.globe?.setLand(land);
    this.flat?.setLand(land);
    this.invalidate();
  }

  private report(status: MapStatus): void {
    if (status === this.status || this.off.signal.aborted) return;
    this.status = status;
    this.events.onStatus(status);
  }

  /** Changes between the globe and the flat map and keeps the place. */
  async show(projection: Projection): Promise<void> {
    if (this.wanted === projection) return;
    this.wanted = projection;
    if (projection === "globe") {
      if (!(await this.startGlobe()) && !this.off.signal.aborted) {
        this.wanted = "flat";
        await this.startFlat();
      }
    } else await this.startFlat();
  }

  private use(projection: Projection): void {
    this.camera.stop();
    this.camera.projection = projection;
    this.globeCanvas.hidden = projection !== "globe";
    this.flatCanvas.hidden = projection !== "flat";
    this.report(projection);
    this.invalidate();
  }

  private async startGlobe(): Promise<boolean> {
    if (this.globe) {
      this.use("globe");
      if (!this.refined) void this.refine();
      return true;
    }
    try {
      const [{ GlobeRenderer }, pack] = await Promise.all([import("./GlobeRenderer"), loadCoarse()]);
      if (this.off.signal.aborted || this.wanted !== "globe") return true;
      this.globe = new GlobeRenderer(this.globeCanvas, MAP_PALETTE[this.theme]);
      this.globe.setGeometry(pack);
      this.globe.setLand(this.land);
      this.use("globe");
      this.camera.arrive(performance.now());
      performance.mark("cave:globe");
      void this.refine();
      return true;
    } catch {
      this.globe?.dispose();
      this.globe = null;
      return false;
    }
  }

  /** Hills and finer coasts come after the first picture, one at a time. */
  private async refine(): Promise<void> {
    this.coming++;
    try {
      await idle();
      if (this.off.signal.aborted) return;
      const relief = await loadRelief();
      if (this.globe) this.globe.setRelief(relief, performance.now());
      else relief.close();
      this.invalidate();
      const fine = await loadFine();
      await idle();
      if (this.off.signal.aborted) return;
      this.globe?.setGeometry(fine);
      this.globe?.setLand(this.land);
      this.refined = true;
      this.invalidate();
    } catch {
      // The coarse map is complete. Detail is a bonus.
    } finally {
      this.coming--;
    }
  }

  private async startFlat(): Promise<void> {
    try {
      const pack = await loadCoarse();
      if (this.off.signal.aborted || this.wanted !== "flat") return;
      if (!this.flat) {
        this.flat = new FlatRenderer(this.flatCanvas, MAP_PALETTE[this.theme]);
        this.flat.setGeometry(pack, "coarse");
        this.flat.setLand(this.land);
        this.coming++;
        void loadFine()
          .then(async (fine) => {
            await idle();
            this.flat?.setGeometry(fine, "fine");
            this.invalidate();
          })
          .catch(() => undefined)
          .finally(() => this.coming--);
      }
      this.use("flat");
    } catch {
      this.report("none");
    }
  }

  private lose(event: Event): void {
    event.preventDefault();
    if (this.off.signal.aborted || !this.globe) return;
    this.globe.dispose();
    this.globe = null;
    this.globeCanvas.hidden = true;
    this.report("lost");
    this.wanted = null;
    window.setTimeout(() => {
      if (!this.off.signal.aborted) void this.show("flat");
    }, 60);
  }

  // Camera ----------------------------------------------------------------

  /** Turns to a place. `size` is half of its width in degrees. */
  focus(point: LonLat, size: number): void {
    this.touched = true;
    const wide = Math.max(size, 2.5);
    const zoom = Math.min(6, Math.max(1, 0.36 / Math.sin(Math.min(1.4, (wide * Math.PI) / 180))));
    this.camera.moveTo(point, zoom, performance.now());
  }

  /** Steps back so that a new connection can be seen from end to end. Stays when it can be already. */
  reveal(from: LonLat, to: LonLat): void {
    if (this.pointers.size > 0) return;
    const { width, height } = this.camera.frame;
    const inside = [from, to].every((point) => {
      const { x, y, facing } = this.camera.project(point);
      return facing > 0.12 && x > 24 && y > 24 && x < width - 24 && y < height - 24;
    });
    if (inside) return;
    const line = greatCircle(from, to);
    const half = angularDistance(from, to) / 2;
    const zoom = Math.max(1, Math.min(this.camera.zoom, 0.7 / Math.sin(Math.min(90, Math.max(half, 5)) * RAD)));
    const [lon, lat] = line[Math.floor(line.length / 2)]!;
    // Seen from right above, an arc is a straight line. From nearer the equator it rises.
    const aside = Math.min(26, half * 0.62, Math.max(0, 78 - half));
    this.camera.moveTo([lon, lat - (lat < 0 ? -aside : aside)], zoom, performance.now());
  }

  /** Turns to a place when something of the page stands above it. */
  uncover(point: LonLat): void {
    const { x, y } = this.camera.project(point);
    if (this.above.some((box) => x > box[0] - 12 && x < box[2] + 12 && y > box[1] - 12 && y < box[3] + 12)) this.camera.moveTo(point, this.camera.zoom, performance.now());
  }

  centre(point: LonLat): void {
    this.camera.moveTo(point, 1, performance.now());
  }

  zoomBy(factor: number): void {
    this.camera.moveTo(this.camera.centre, this.camera.zoom * factor, performance.now());
  }

  turnBy(dx: number, dy: number): void {
    this.touched = true;
    const degrees = 60 / this.camera.pixelsPerDegree;
    this.camera.stop();
    this.camera.set([this.camera.centre[0] + dx * degrees, this.camera.centre[1] + dy * degrees]);
  }

  // Input -----------------------------------------------------------------

  private at(event: { clientX: number; clientY: number }): { x: number; y: number } {
    const box = this.box ?? this.root.getBoundingClientRect();
    return { x: event.clientX - box.left, y: event.clientY - box.top };
  }

  private listen(): void {
    const { signal } = this.off;
    const on = <K extends keyof HTMLElementEventMap>(name: K, run: (event: HTMLElementEventMap[K]) => void, options: AddEventListenerOptions = {}): void => this.signCanvas.addEventListener(name, run, { ...options, signal });

    on("pointerdown", (event) => {
      if (event.button !== 0) return;
      this.touched = true;
      this.box = this.root.getBoundingClientRect();
      const at = this.at(event);
      this.signCanvas.setPointerCapture(event.pointerId);
      this.pointers.set(event.pointerId, at);
      this.camera.stop();
      if (this.pointers.size === 2) {
        const middle = this.middle();
        this.pinch = { distance: this.spread(), zoom: this.camera.zoom, held: this.camera.unproject(middle.x, middle.y) };
        this.held = null;
        if (this.pressed) this.pressed.dragged = true;
        return;
      }
      this.pressed = { ...at, dragged: false };
      this.held = this.camera.unproject(at.x, at.y);
      this.trail = [];
    });

    on("pointermove", (event) => {
      const at = this.at(event);
      if (!this.pointers.has(event.pointerId)) {
        this.hover(at);
        return;
      }
      this.pointers.set(event.pointerId, at);
      if (this.pinch && this.pointers.size === 2) {
        // Each finger has an event of its own, so the middle jumps between them. What was held at the start does not.
        const middle = this.middle();
        this.camera.zoomAt((this.pinch.zoom * (this.spread() / this.pinch.distance)) / this.camera.zoom, middle.x, middle.y, this.pinch.held);
        return;
      }
      const { pressed } = this;
      if (!pressed) return;
      if (!pressed.dragged && Math.hypot(at.x - pressed.x, at.y - pressed.y) <= DRAG_THRESHOLD) return;
      if (!pressed.dragged) {
        pressed.dragged = true;
        this.signCanvas.dataset["dragging"] = "true";
      }
      if (this.held) this.camera.drag(this.held, at.x, at.y);
      this.trail.push({ t: event.timeStamp, lon: this.camera.centre[0], lat: this.camera.centre[1] });
      if (this.trail.length > 6) this.trail.shift();
    });

    const release = (event: PointerEvent, cancelled: boolean): void => {
      if (!this.pointers.delete(event.pointerId)) return;
      delete this.signCanvas.dataset["dragging"];
      this.pinch = null;
      const { pressed } = this;
      if (this.pointers.size > 0) return;
      this.pressed = null;
      this.held = null;
      this.invalidate();
      if (!pressed || cancelled) return;
      if (!pressed.dragged) this.click(this.at(event));
      else {
        const first = this.trail[0];
        const last = this.trail.at(-1);
        const age = last ? event.timeStamp - last.t : Infinity;
        if (first && last && last.t > first.t && age < 50) {
          const turn = ((last.lon - first.lon + 540) % 360) - 180;
          this.camera.fling(turn / (last.t - first.t), (last.lat - first.lat) / (last.t - first.t), performance.now());
        }
      }
    };
    on("pointerup", (event) => release(event, false));
    on("pointercancel", (event) => release(event, true));
    on("pointerleave", () => this.hover(null));

    on(
      "wheel",
      (event) => {
        event.preventDefault();
        this.touched = true;
        const at = this.at(event);
        const pixels = event.deltaMode === 1 ? event.deltaY * 18 : event.deltaY;
        this.camera.zoomAt(Math.exp(-Math.max(-120, Math.min(120, pixels)) * (event.ctrlKey ? 0.012 : 0.0022)), at.x, at.y);
        // The detailed flat outline returns when the wheel rests.
        window.clearTimeout(this.settle);
        this.settle = window.setTimeout(() => this.invalidate(), 140);
      },
      { passive: false },
    );

    // Trackpad pinches in WebKit come as their own events.
    const gesture = (name: string, run: (event: { scale: number; clientX: number; clientY: number }) => void): void =>
      this.signCanvas.addEventListener(
        name,
        (event) => {
          event.preventDefault();
          run(event as unknown as { scale: number; clientX: number; clientY: number });
        },
        { signal },
      );
    gesture("gesturestart", () => {
      this.gestureZoom = this.camera.zoom;
    });
    gesture("gesturechange", (event) => {
      const at = this.at(event);
      this.camera.zoomAt((this.gestureZoom * event.scale) / this.camera.zoom, at.x, at.y);
    });
    window.addEventListener("resize", () => this.measure(), { signal });
    this.watchDensity();
  }

  /**
   * A window that goes to a screen with another density keeps its size. WebKit
   * then sends no "resize" and the observer is silent, so the Earth would stay
   * blurred until the next change. The query covers a little more than the
   * present value, because browsers round values such as 4/3 in their own way.
   */
  private watchDensity(): void {
    const ratio = window.devicePixelRatio || 1;
    window.matchMedia(`(min-resolution: ${ratio - 0.01}dppx) and (max-resolution: ${ratio + 0.01}dppx)`).addEventListener(
      "change",
      () => {
        this.measure();
        this.watchDensity();
      },
      { once: true, signal: this.off.signal },
    );
  }

  private middle(): { x: number; y: number } {
    const [a, b] = [...this.pointers.values()] as [{ x: number; y: number }, { x: number; y: number }];
    return { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 };
  }

  private spread(): number {
    const [a, b] = [...this.pointers.values()] as [{ x: number; y: number }, { x: number; y: number }];
    return Math.max(20, Math.hypot(a.x - b.x, a.y - b.y));
  }

  /** Asks for a frame only when the pointer reaches another sign. */
  private hover(at: { x: number; y: number } | null): void {
    const hit = at ? this.signs.hit(at.x, at.y) : null;
    if (this.signs.setHover(hit ? (hit.kind === "exit" ? hit.id : hit.ids[0]!) : null)) this.invalidate();
    const cursor = hit ? "pointer" : "";
    if (this.signCanvas.style.cursor !== cursor) this.signCanvas.style.cursor = cursor;
  }

  private click(at: { x: number; y: number }): void {
    const hit = this.signs.hit(at.x, at.y);
    if (hit?.kind === "exit") {
      this.events.onExit(hit.id);
      return;
    }
    if (hit) {
      if (hit.coincident || this.camera.zoom >= MAX_ZOOM * 0.95) this.events.onGroup(hit, at.x, at.y);
      else this.camera.moveTo(hit.point, this.camera.zoom * 2.4, performance.now());
      return;
    }
    const point = this.camera.unproject(at.x, at.y);
    if (!point) {
      this.events.onEmpty();
      return;
    }
    void loadPicker().then((picker) => {
      const code = picker.at(point);
      if (code) this.events.onCountry(code);
      else this.events.onEmpty();
    }, () => undefined);
  }

  /** Pixel position of a place, for tests that click on it. */
  locate(point: LonLat): { x: number; y: number; facing: number } {
    return this.camera.project(point);
  }

  /** The exits that have a sign now and the names on the ground, for tests that count them. */
  get shown(): MarkerLayer["shown"] {
    return this.signs.shown;
  }

  /** Everything has arrived and is drawn, and nothing moves. */
  get settled(): boolean {
    return (this.status === "globe" || this.status === "flat") && this.coming === 0 && this.request === 0 && !this.camera.moving && !this.drawing;
  }

  dispose(): void {
    if (this.off.signal.aborted) return;
    this.off.abort();
    running.delete(this);
    cancelAnimationFrame(this.request);
    window.clearTimeout(this.settle);
    this.sizes.disconnect();
    if (this.globe) keepGlobe({ globe: this.globe, canvas: this.globeCanvas, refined: this.refined });
    this.flat?.dispose();
    this.signs.dispose();
    this.globe = null;
    this.flat = null;
    this.root.replaceChildren();
  }
}

/** Waits for a quiet moment. WebKit has no idle callback, so a short wait stands in. */
function idle(): Promise<void> {
  return new Promise((done) => {
    if (typeof requestIdleCallback === "function") requestIdleCallback(() => done(), { timeout: 400 });
    else setTimeout(done, 60);
  });
}
