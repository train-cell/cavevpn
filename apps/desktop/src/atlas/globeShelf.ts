import type { GlobeRenderer } from "./GlobeRenderer";

export interface KeptGlobe {
  globe: GlobeRenderer;
  canvas: HTMLCanvasElement;
  /** Hills and fine coasts are already on the graphics card. */
  refined: boolean;
}

/** After this long without a map on the screen the graphics memory goes back. */
export const KEEP_MS = 60_000;

let kept: KeptGlobe | null = null;
let timer = 0;

/**
 * One globe waits here while another page is open. Opening the map again is then
 * immediate. It also keeps the number of graphics contexts at one: WebKit frees
 * a closed context only when it collects garbage, and refuses new ones before that.
 */
export function keepGlobe(next: KeptGlobe): void {
  releaseGlobe();
  kept = next;
  next.canvas.addEventListener("webglcontextlost", releaseGlobe, { once: true });
  timer = window.setTimeout(releaseGlobe, KEEP_MS);
}

export function takeGlobe(): KeptGlobe | null {
  const found = kept;
  window.clearTimeout(timer);
  found?.canvas.removeEventListener("webglcontextlost", releaseGlobe);
  kept = null;
  return found;
}

export function releaseGlobe(): void {
  takeGlobe()?.globe.dispose();
}
