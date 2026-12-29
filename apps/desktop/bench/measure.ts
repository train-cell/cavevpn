import { execFileSync } from "node:child_process";
import { createReadStream, existsSync, statSync } from "node:fs";
import { createServer, type Server } from "node:http";
import { extname, join, normalize } from "node:path";
import type { Browser, CDPSession, Page } from "@playwright/test";

/**
 * Measures an interface from the outside. The probes know only what every
 * version has: a main action, a search field, a navigation bar and a canvas.
 * So an old build and a new one can be compared under the same conditions.
 */
export interface Numbers {
  graphics: string;
  start: { usefulMs: number[]; globeMs: number[] };
  /** With the exits a build starts with, and with a thousand of them where it can have those. */
  search: { ms: number[]; manyMs: number[] };
  drag: { frameMs: number[]; workMs: number[]; longTasksMs: number[]; seconds: number };
  idle: Quiet;
  hidden: Quiet;
  memory: { minutes: number; viewChanges: number; samples: Memory[] };
}
export interface Quiet {
  seconds: number;
  /** Callbacks of requestAnimationFrame. */
  frames: number;
  /** Calls that draw with the graphics card. */
  draws: number;
  /** Time that the page kept the processor busy, for each second. */
  busyMs: number;
}
export interface Memory {
  minute: number;
  heapMB: number;
  nodes: number;
  listeners: number;
  /** Memory of the page and of the graphics process, as the system counts it. */
  pageMB: number | null;
  graphicsMB: number | null;
}
export interface Options {
  url: string;
  /** What to add for a run with many exits. An interface without it ignores it. */
  query: string;
  starts: number;
  quietSeconds: number;
  dragSeconds: number;
  /** 0 changes the page 50 times without a pause. */
  minutes: number;
  only?: ReadonlySet<string>;
  /** Harm that runs in the page, to prove that the budget notices it. */
  spoil?: () => void;
}

const TYPES: Record<string, string> = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".json": "application/json", ".txt": "text/plain; charset=utf-8", ".woff2": "font/woff2" };

/** Serves a finished build. Every version is served in exactly the same way. */
export async function serve(folder: string): Promise<{ url: string; server: Server }> {
  if (!existsSync(join(folder, "index.html"))) throw new Error(`there is no build in ${folder}`);
  const server = createServer((request, response) => {
    const path = normalize(new URL(request.url ?? "/", "http://localhost").pathname);
    const file = join(folder, path === "/" ? "index.html" : path);
    if (!file.startsWith(folder) || !existsSync(file) || !statSync(file).isFile()) return void response.writeHead(404).end();
    response.writeHead(200, { "content-type": TYPES[extname(file)] ?? "application/octet-stream" });
    createReadStream(file).pipe(response);
  });
  await new Promise<void>((done) => server.listen(0, "127.0.0.1", done));
  const address = server.address();
  if (address === null || typeof address === "string") throw new Error("the server has no port");
  return { url: `http://127.0.0.1:${address.port}/`, server };
}

const ACTION = '[data-testid="main-action"], [data-testid="primary-cta"]';

interface Probe {
  frames: number;
  draws: number;
  usefulMs: number | null;
  globeMs: number | null;
  hidden: boolean;
  tasks: number[];
  /** Time of the callbacks, added up for each frame. */
  work: Map<number, number>;
}
declare global {
  interface Window {
    caveProbe: Probe;
  }
}

/** Runs in the page before its own code. */
function install(action: string): void {
  const probe: Probe = { frames: 0, draws: 0, usefulMs: null, globeMs: null, hidden: false, tasks: [], work: new Map() };
  window.caveProbe = probe;
  const frame = window.requestAnimationFrame.bind(window);
  window.requestAnimationFrame = (run) =>
    frame((now) => {
      const from = performance.now();
      run(now);
      probe.frames++;
      probe.work.set(now, (probe.work.get(now) ?? 0) + performance.now() - from);
    });
  let big = false;
  for (const kind of [window.WebGLRenderingContext, window.WebGL2RenderingContext]) {
    for (const name of ["drawArrays", "drawElements"] as const) {
      const draw = kind.prototype[name] as (...args: number[]) => void;
      Object.assign(kind.prototype, {
        [name](this: WebGLRenderingContext, ...args: number[]) {
          probe.draws++;
          // The Earth has thousands of corners. A test of the graphics card has a few.
          if ((name === "drawArrays" ? args[2]! : args[1]!) > 300) big = true;
          return draw.apply(this, args);
        },
      });
    }
  }
  const seen = (node: Element | null): boolean => {
    for (let at = node; at; at = at.parentElement) if (Number(getComputedStyle(at).opacity) < 0.95) return false;
    return node !== null;
  };
  const look = (): void => {
    const button = document.querySelector<HTMLButtonElement>(action);
    if (probe.usefulMs === null && button && !button.disabled && button.textContent?.trim()) probe.usefulMs = performance.now();
    if (probe.globeMs === null && big && seen(document.querySelector("canvas"))) probe.globeMs = performance.now();
    if (probe.usefulMs === null || probe.globeMs === null) frame(look);
  };
  frame(look);
  for (const [name, value] of [["hidden", () => probe.hidden], ["visibilityState", () => (probe.hidden ? "hidden" : "visible")]] as const) Object.defineProperty(document, name, { configurable: true, get: value });
  try {
    new PerformanceObserver((list) => probe.tasks.push(...list.getEntries().map((entry) => entry.duration))).observe({ type: "longtask" });
  } catch {
    // Only Chromium names long tasks.
  }
}

const ready = (page: Page): Promise<unknown> => page.waitForFunction(() => window.caveProbe.usefulMs !== null && window.caveProbe.globeMs !== null, undefined, { timeout: 60_000 });
const settle = (page: Page): Promise<void> => page.waitForTimeout(3000);

async function open(browser: Browser, url: string, spoil?: () => void): Promise<{ page: Page; tools: CDPSession; close: () => Promise<void> }> {
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2, locale: "el-GR", timezoneId: "Europe/Athens" });
  const page = await context.newPage();
  await page.addInitScript(install, ACTION);
  if (spoil) await page.addInitScript(spoil);
  const tools = await context.newCDPSession(page);
  await tools.send("Performance.enable");
  await page.goto(url);
  await ready(page);
  return { page, tools, close: () => context.close() };
}

const busy = async (tools: CDPSession): Promise<number> => {
  const { metrics } = await tools.send("Performance.getMetrics");
  return (metrics.find((m) => m.name === "TaskDuration")?.value ?? 0) * 1000;
};

async function quiet(page: Page, tools: CDPSession, seconds: number): Promise<Quiet> {
  await page.evaluate(() => Object.assign(window.caveProbe, { frames: 0, draws: 0 }));
  const from = await busy(tools);
  await page.waitForTimeout(seconds * 1000);
  const busyMs = ((await busy(tools)) - from) / seconds;
  return { seconds, busyMs, ...(await page.evaluate(() => ({ frames: window.caveProbe.frames, draws: window.caveProbe.draws }))) };
}

async function drag(page: Page, seconds: number): Promise<Numbers["drag"]> {
  const box = (await page.locator("canvas").last().boundingBox())!;
  const [x, y] = [box.x + box.width / 2, box.y + box.height / 2];
  const reach = Math.min(box.width, box.height) / 4;
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x + 12, y + 4, { steps: 3 });
  await page.evaluate(() => {
    window.caveProbe.tasks.length = 0;
    window.caveProbe.work.clear();
  });
  const from = Date.now();
  const stamps = page.evaluate(
    (time) =>
      new Promise<number[]>((done) => {
        const all: number[] = [];
        const until = performance.now() + time;
        const step = (now: number): void => {
          all.push(now);
          if (performance.now() < until) window.requestAnimationFrame(step);
          else done(all);
        };
        window.requestAnimationFrame(step);
      }),
    seconds * 1000,
  );
  while (Date.now() - from < seconds * 1000) {
    const turn = ((Date.now() - from) / 1000) * 2.2;
    await page.mouse.move(x + Math.sin(turn) * reach, y + Math.sin(turn * 0.7) * reach * 0.6);
  }
  const times = await stamps;
  await page.mouse.up();
  const { work, tasks } = await page.evaluate(() => ({ work: [...window.caveProbe.work.values()], tasks: [...window.caveProbe.tasks] }));
  return { seconds, frameMs: times.slice(1).map((time, i) => time - times[i]!), workMs: work, longTasksMs: tasks };
}

const SEARCH = 'input[type="search"], input[inputmode="search"]';
const WORDS = ["γερμανια", "athens", "φρανκ", "new york", "νεα ζηλ", "exit 77"];

/** From a key to the last change of the page that it caused, with the layout of it. */
async function search(page: Page): Promise<number[]> {
  const field = page.locator(SEARCH).first();
  await field.click();
  return field.evaluate(async (input: HTMLInputElement, words: string[]) => {
    const write = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
    const out: number[] = [];
    let last = 0;
    const watch = new MutationObserver(() => {
      void document.body.offsetHeight;
      last = performance.now();
    });
    watch.observe(document.body, { subtree: true, childList: true, characterData: true, attributes: true });
    for (const word of words) {
      for (let n = 1; n <= word.length; n++) {
        const from = performance.now();
        last = 0;
        write.call(input, word.slice(0, n));
        input.dispatchEvent(new Event("input", { bubbles: true }));
        void document.body.offsetHeight;
        const now = performance.now();
        await new Promise((done) => setTimeout(done, 80));
        out.push(Math.max(now, last) - from);
      }
      write.call(input, "");
      input.dispatchEvent(new Event("input", { bubbles: true }));
      await new Promise((done) => setTimeout(done, 80));
    }
    watch.disconnect();
    return out;
  }, WORDS);
}

const rss = (pid: number | undefined): number | null => {
  if (!pid || process.platform === "win32") return null;
  try {
    return Number(execFileSync("ps", ["-o", "rss=", "-p", String(pid)], { encoding: "utf8" })) / 1024;
  } catch {
    return null;
  }
};

async function memory(browser: Browser, url: string, minutes: number, spoil?: () => void): Promise<Numbers["memory"]> {
  const { page, tools, close } = await open(browser, url, spoil);
  const whole = await browser.newBrowserCDPSession();
  await settle(page);
  const sample = async (minute: number): Promise<Memory> => {
    await tools.send("HeapProfiler.collectGarbage");
    const [{ usedSize }, counters, { processInfo }] = [await tools.send("Runtime.getHeapUsage"), await tools.send("Memory.getDOMCounters"), await whole.send("SystemInfo.getProcessInfo")];
    const pages = processInfo.filter((p) => p.type === "renderer").map((p) => rss(p.id) ?? 0);
    return { minute, heapMB: usedSize / 1048576, nodes: counters.nodes, listeners: counters.jsEventListeners, pageMB: pages.length ? Math.max(...pages) : null, graphicsMB: rss(processInfo.find((p) => p.type === "GPU")?.id) };
  };
  const buttons = page.locator("nav button");
  const count = await buttons.count();
  let viewChanges = 0;
  const change = async (): Promise<void> => {
    // Every other step goes back to the map, because opening it costs the most.
    await buttons.nth(viewChanges % 2 ? 0 : 1 + ((viewChanges / 2) % (count - 1))).click();
    viewChanges++;
  };
  // The first visit to a page loads its code. That is no leak.
  for (let i = 0; i < count * 2; i++) {
    await change();
    await page.waitForTimeout(150);
  }
  viewChanges = 0;
  const samples = [await sample(0)];
  if (minutes === 0) {
    for (let i = 0; i < 50; i++) {
      await change();
      await page.waitForTimeout(60);
    }
    await buttons.first().click();
    await settle(page);
    samples.push(await sample(0));
  }
  for (let minute = 1; minute <= minutes; minute++) {
    const until = Date.now() + 60_000;
    while (Date.now() < until) {
      await change();
      await page.waitForTimeout(3000);
    }
    samples.push(await sample(minute));
  }
  await whole.detach();
  await close();
  return { minutes, viewChanges, samples };
}

export async function measure(browser: Browser, options: Options): Promise<Partial<Numbers> & { graphics: string }> {
  const { url, query, starts, quietSeconds, dragSeconds, minutes, only, spoil } = options;
  const wants = (part: keyof Numbers): boolean => !only || only.has(part);
  const plain = `${url}?${query}`;
  const main = await open(browser, plain, spoil);
  const graphics = await main.page.evaluate(() => {
    const gl = document.createElement("canvas").getContext("webgl");
    const info = gl?.getExtension("WEBGL_debug_renderer_info");
    return gl && info ? String(gl.getParameter(info.UNMASKED_RENDERER_WEBGL)) : "none";
  });
  const out: Partial<Numbers> & { graphics: string } = { graphics };
  if (wants("start")) {
    out.start = { usefulMs: [], globeMs: [] };
    for (let i = 0; i < starts; i++) {
      await main.page.reload();
      await ready(main.page);
      const { usefulMs, globeMs } = await main.page.evaluate(() => ({ usefulMs: window.caveProbe.usefulMs!, globeMs: window.caveProbe.globeMs! }));
      out.start.usefulMs.push(usefulMs);
      out.start.globeMs.push(globeMs);
    }
  }
  await settle(main.page);
  if (wants("idle")) out.idle = await quiet(main.page, main.tools, quietSeconds);
  if (wants("drag")) {
    out.drag = await drag(main.page, dragSeconds);
    await settle(main.page);
  }
  if (wants("hidden")) {
    const hide = (hidden: boolean): Promise<void> =>
      main.page.evaluate((next) => {
        window.caveProbe.hidden = next;
        document.dispatchEvent(new Event("visibilitychange"));
      }, hidden);
    await hide(true);
    await main.page.waitForTimeout(500);
    out.hidden = await quiet(main.page, main.tools, quietSeconds);
    await hide(false);
  }
  await main.close();
  if (wants("search")) {
    const times = async (address: string): Promise<number[]> => {
      const one = await open(browser, address, spoil);
      await settle(one.page);
      const all = await search(one.page);
      await one.close();
      return all;
    };
    out.search = { ms: await times(plain), manyMs: await times(`${plain}&exits=1000`) };
  }
  if (wants("memory")) out.memory = await memory(browser, plain, minutes, spoil);
  return out;
}

export const quantile = (values: readonly number[], q: number): number => {
  if (values.length === 0) return Number.NaN;
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.min(sorted.length - 1, Math.ceil(q * sorted.length) - 1)]!;
};

/** What the interface may cost. Each sentence that comes back names a budget that was broken. */
export function broken(n: Partial<Numbers>): string[] {
  const out: string[] = [];
  const most = (name: string, value: number, limit: number): void => {
    if (!(value <= limit)) out.push(`${name}: ${value.toFixed(1)}, the limit is ${limit}`);
  };
  if (n.start) {
    most("first useful screen in ms", quantile(n.start.usefulMs, 0.5), 300);
    most("globe visible in ms", quantile(n.start.globeMs, 0.5), 800);
  }
  if (n.search) most("search answer p95 in ms", quantile(n.search.manyMs, 0.95), 16);
  if (n.drag) {
    // Every frame of a 60 Hz display, with a little room for the clock.
    most("dragging, p95 between frames in ms", quantile(n.drag.frameMs, 0.95), 18);
    most("dragging, longest task in ms", Math.max(0, ...n.drag.longTasksMs), 50);
  }
  for (const [name, quiet] of [["idle", n.idle], ["hidden", n.hidden]] as const) {
    if (!quiet) continue;
    most(`${name}, frames`, quiet.frames, 0);
    most(`${name}, draws`, quiet.draws, 0);
    most(`${name}, busy ms each second`, quiet.busyMs, 5);
  }
  if (n.memory) {
    const [first, last] = [n.memory.samples[0]!, n.memory.samples.at(-1)!];
    most("script memory gained in MB", last.heapMB - first.heapMB, 3);
    most("page elements gained", last.nodes - first.nodes, 50);
    most("event listeners gained", last.listeners - first.listeners, 5);
  }
  return out;
}

/** One line for each question, so that two builds can be read side by side. */
export function lines(n: Partial<Numbers>): [name: string, value: string][] {
  const ms = (value: number): string => `${value.toFixed(value < 10 ? 1 : 0)} ms`;
  const mb = (value: number | null): string => (value === null ? "unknown" : `${value.toFixed(1)} MB`);
  const out: [string, string][] = [];
  if (n.start) {
    out.push(["first useful screen, median", ms(quantile(n.start.usefulMs, 0.5))], ["first useful screen, worst", ms(quantile(n.start.usefulMs, 1))]);
    out.push(["globe visible, median", ms(quantile(n.start.globeMs, 0.5))], ["globe visible, worst", ms(quantile(n.start.globeMs, 1))]);
  }
  if (n.search) {
    for (const [name, all] of [["", n.search.ms], [", 1,000 exits if the build can", n.search.manyMs]] as const) out.push([`search answer${name}, median`, ms(quantile(all, 0.5))], [`search answer${name}, p95`, ms(quantile(all, 0.95))]);
  }
  if (n.drag) {
    out.push(["dragging, frames each second", (n.drag.frameMs.length / (n.drag.frameMs.reduce((a, b) => a + b, 0) / 1000)).toFixed(1)]);
    out.push(["dragging, time between frames p95", ms(quantile(n.drag.frameMs, 0.95))], ["dragging, own work in a frame p95", ms(quantile(n.drag.workMs, 0.95))], ["dragging, long tasks", `${n.drag.longTasksMs.length}${n.drag.longTasksMs.length ? `, worst ${ms(Math.max(...n.drag.longTasksMs))}` : ""}`]);
  }
  for (const [name, q] of [["idle", n.idle], ["hidden", n.hidden]] as const) if (q) out.push([`${name} ${q.seconds} s, frames / draws`, `${q.frames} / ${q.draws}`], [`${name}, processor each second`, ms(q.busyMs)]);
  if (n.memory) {
    const [first, last] = [n.memory.samples[0]!, n.memory.samples.at(-1)!];
    const span = `${n.memory.viewChanges} view changes${n.memory.minutes ? ` in ${n.memory.minutes} min` : ""}`;
    out.push([`script memory over ${span}`, `${mb(first.heapMB)} to ${mb(last.heapMB)}`], ["page elements", `${first.nodes} to ${last.nodes}`], ["event listeners", `${first.listeners} to ${last.listeners}`]);
    out.push(["page process", `${mb(first.pageMB)} to ${mb(last.pageMB)}`], ["graphics process", `${mb(first.graphicsMB)} to ${mb(last.graphicsMB)}`]);
  }
  return out;
}
