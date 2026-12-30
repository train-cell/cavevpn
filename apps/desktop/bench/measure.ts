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
  /** The same close up, where the map writes the most names. */
  close: Numbers["drag"];
  idle: Quiet;
  hidden: Quiet;
  /** A file that is loaded after every page has been open once is loaded for nothing. */
  memory: { samples: Memory[]; loads: string[] };
  /** Changes between the Earth and a list or the flat map, while measurements keep arriving. */
  refresh: Refresh[];
}
export interface Refresh {
  /** Changes before it. */
  when: number;
  /** Measurements that had arrived by then. */
  arrived: number;
  /** Graphics contexts that were ever made, and those that still hold memory. */
  made: number;
  alive: number;
  listeners: number;
  nodes: number;
  heapMB: number;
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
  /** Changes of view before it, or the rest that followed them. */
  when: string;
  heapMB: number;
  /** Living objects of the engine, such as elements and styles. The heap around them may keep free room. */
  objectsMB: number;
  nodes: number;
  listeners: number;
  /** What the page and the graphics process hold for themselves. */
  pageMB: number;
  graphicsMB: number;
}
export interface Options {
  url: string;
  /** What to add for a run with many exits. An interface without it ignores it. */
  query: string;
  starts: number;
  quietSeconds: number;
  dragSeconds: number;
  /** Changes the view without haste for so long. 0 changes it quickly, as often as `changes` says. */
  minutes: number;
  changes?: number[];
  /** Quiet time before a last look at the memory. Browsers give room back only then. */
  restSeconds?: number;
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
  /** Weak, so that looking at them does not keep them. */
  contexts: WeakRef<WebGLRenderingContext>[];
  arrived: number;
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
  const probe: Probe = { frames: 0, draws: 0, usefulMs: null, globeMs: null, hidden: false, tasks: [], contexts: [], arrived: 0, work: new Map() };
  window.caveProbe = probe;
  const frame = window.requestAnimationFrame.bind(window);
  window.requestAnimationFrame = (run) =>
    frame((now) => {
      const from = performance.now();
      run(now);
      probe.frames++;
      probe.work.set(now, (probe.work.get(now) ?? 0) + performance.now() - from);
    });
  const known = new WeakSet<object>();
  const getContext = HTMLCanvasElement.prototype.getContext;
  HTMLCanvasElement.prototype.getContext = function (this: HTMLCanvasElement, ...args: Parameters<typeof getContext>) {
    const context = getContext.apply(this, args);
    if ((context instanceof WebGLRenderingContext || context instanceof WebGL2RenderingContext) && !known.has(context)) {
      known.add(context);
      probe.contexts.push(new WeakRef(context));
    }
    return context;
  } as typeof getContext;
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

/**
 * What each process holds for itself, from Chromium's own books. The size that
 * `ps` prints also counts what processes share, so it says little about a page.
 */
async function processes(whole: CDPSession): Promise<{ pageMB: number; graphicsMB: number; objectsMB: number }> {
  type Dump = { pid: number; args?: { dumps?: { process_totals?: { private_footprint_bytes?: string }; allocators?: Record<string, { attrs?: { size?: { value: string } } }> } } };
  const events: Dump[] = [];
  const collect = ({ value }: { value: object[] }): void => void events.push(...(value as Dump[]));
  whole.on("Tracing.dataCollected", collect);
  const complete = new Promise((done) => whole.once("Tracing.tracingComplete", done));
  await whole.send("Tracing.start", { transferMode: "ReportEvents", traceConfig: { includedCategories: ["disabled-by-default-memory-infra"], excludedCategories: ["*"], memoryDumpConfig: { triggers: [] } } } as never);
  await whole.send("Tracing.requestMemoryDump", { levelOfDetail: "detailed" });
  await whole.send("Tracing.end");
  await complete;
  whole.off("Tracing.dataCollected", collect);
  const mb = (hex: string | undefined): number => parseInt(hex ?? "", 16) / 1048576;
  const { processInfo } = await whole.send("SystemInfo.getProcessInfo");
  const own = (type: string): { pid: number; size: number }[] =>
    processInfo
      .filter((p) => p.type === type)
      .map((p) => ({ pid: p.id, size: mb(events.find((e) => e.pid === p.id && e.args?.dumps?.process_totals)?.args!.dumps!.process_totals!.private_footprint_bytes) }))
      .sort((a, b) => b.size - a.size);
  const [page, graphics] = [own("renderer")[0], own("GPU")[0]];
  const objects = events.find((e) => e.pid === page?.pid && e.args?.dumps?.allocators?.["blink_gc/main/allocated_objects"])?.args!.dumps!.allocators!["blink_gc/main/allocated_objects"];
  return { pageMB: page?.size ?? NaN, graphicsMB: graphics?.size ?? NaN, objectsMB: mb(objects?.attrs?.size?.value) };
}

async function memory(browser: Browser, url: string, { minutes, changes = [50], restSeconds = 0, spoil }: Options): Promise<Numbers["memory"]> {
  const { page, tools, close } = await open(browser, url, spoil);
  const whole = await browser.newBrowserCDPSession();
  await settle(page);
  const samples: Memory[] = [];
  const sample = async (when: string): Promise<void> => {
    await tools.send("HeapProfiler.collectGarbage");
    const [{ usedSize }, counters] = [await tools.send("Runtime.getHeapUsage"), await tools.send("Memory.getDOMCounters")];
    samples.push({ when, heapMB: usedSize / 1048576, nodes: counters.nodes, listeners: counters.jsEventListeners, ...(await processes(whole)) });
  };
  const buttons = page.locator("nav button");
  const count = await buttons.count();
  let viewChanges = 0;
  const change = async (): Promise<void> => {
    // Every other step goes back to the map, because opening it costs the most.
    await buttons.nth(viewChanges % 2 ? 0 : 1 + ((viewChanges / 2) % (count - 1))).click();
    viewChanges++;
  };
  const restOnMap = async (seconds: number): Promise<void> => {
    await buttons.first().click();
    await page.waitForTimeout(seconds * 1000);
  };
  // The first visit to a page loads its code. That is no leak.
  for (let i = 0; i < count * 2; i++) {
    await change();
    await page.waitForTimeout(150);
  }
  await restOnMap(3);
  viewChanges = 0;
  const loads: string[] = [];
  page.on("request", (request) => loads.push(new URL(request.url()).pathname));
  await sample("0");
  for (const mark of minutes ? [] : changes) {
    while (viewChanges < mark) {
      await change();
      await page.waitForTimeout(60);
    }
    await restOnMap(3);
    await sample(`${mark}`);
  }
  for (let minute = 1; minute <= minutes; minute++) {
    const until = Date.now() + 60_000;
    while (Date.now() < until) {
      await change();
      await page.waitForTimeout(3000);
    }
    await sample(`${viewChanges}`);
  }
  if (restSeconds) {
    await restOnMap(restSeconds);
    await sample(`${restSeconds} s of rest`);
  }
  await whole.detach();
  await close();
  return { samples, loads };
}

const CHANGES = 50;

/** Opens the Earth again and again while the connection reports its numbers ten times each second. */
async function refresh(browser: Browser, url: string, spoil?: () => void): Promise<Refresh[]> {
  const { page, tools, close } = await open(browser, `${url}&pace=100`, spoil);
  await page.evaluate(() => {
    const { caveDemo } = window as { caveDemo?: { agent: { onEvent: (heard: (event: { event: string }) => void) => void } } };
    caveDemo?.agent.onEvent(({ event }) => void (event === "metrics.tick" && window.caveProbe.arrived++));
  });
  const buttons = page.locator("nav button");
  const kind = page.locator(".map__tools button").last();
  const earth = page.locator('[data-testid="map"][data-status="globe"]');
  const change = async (n: number): Promise<void> => {
    // Away to the page that lists the measurements, or to the flat map, and back.
    const away = n % 2 ? buttons.nth(5) : kind;
    const back = n % 2 ? buttons.first() : kind;
    await away.click();
    await earth.waitFor({ state: "detached" });
    await page.waitForTimeout(120);
    await back.click();
    await earth.waitFor();
    await page.waitForTimeout(120);
  };
  const out: Refresh[] = [];
  const sample = async (when: number): Promise<void> => {
    await tools.send("HeapProfiler.collectGarbage");
    const [{ usedSize }, { nodes, jsEventListeners }] = [await tools.send("Runtime.getHeapUsage"), await tools.send("Memory.getDOMCounters")];
    const seen = await page.evaluate(() => {
      const { contexts, arrived } = window.caveProbe;
      return { arrived, made: contexts.length, alive: contexts.filter((one) => one.deref()?.isContextLost() === false).length };
    });
    out.push({ when, ...seen, listeners: jsEventListeners, nodes, heapMB: usedSize / 1048576 });
  };
  await settle(page);
  // The first visit loads code, and the charts fill up. That is no leak.
  for (let n = 0; n < 6; n++) await change(n);
  await page.waitForTimeout(12_000);
  await sample(0);
  for (let n = 1; n <= CHANGES; n++) {
    await change(n);
    if (n % 10 === 0) await sample(n);
  }
  await close();
  return out;
}

export async function measure(browser: Browser, options: Options): Promise<Partial<Numbers> & { graphics: string }> {
  const { url, query, starts, quietSeconds, dragSeconds, only, spoil } = options;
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
  if (wants("close")) {
    const box = (await main.page.locator("canvas").last().boundingBox())!;
    await main.page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    for (let turn = 0; turn < 8; turn++) await main.page.mouse.wheel(0, -120);
    await settle(main.page);
    out.close = await drag(main.page, dragSeconds);
    for (let turn = 0; turn < 12; turn++) await main.page.mouse.wheel(0, 120);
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
  if (wants("memory")) out.memory = await memory(browser, plain, options);
  if (wants("refresh")) out.refresh = await refresh(browser, plain, spoil);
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
  for (const [name, one] of [["dragging", n.drag], ["dragging close up", n.close]] as const) {
    if (!one) continue;
    // Every frame of a 60 Hz display, with a little room for the clock.
    most(`${name}, p95 between frames in ms`, quantile(one.frameMs, 0.95), 18);
    most(`${name}, longest task in ms`, Math.max(0, ...one.longTasksMs), 50);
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
    most("living objects of the engine gained in MB", last.objectsMB - first.objectsMB, 0.8);
    most("files loaded again by changing the view", n.memory.loads.length, 0);
    most("page elements gained", last.nodes - first.nodes, 50);
    most("event listeners gained", last.listeners - first.listeners, 5);
  }
  if (n.refresh) {
    const [first, last] = [n.refresh[0]!, n.refresh.at(-1)!];
    most("changes for which no measurement arrived", Math.max(0, last.when - (last.arrived - first.arrived)), 0);
    most("graphics contexts alive at once", Math.max(...n.refresh.map((one) => one.alive)), 1);
    most("graphics contexts gained with measurements", last.made - first.made, 0);
    most("event listeners gained with measurements", last.listeners - first.listeners, 5);
    most("page elements gained with measurements", last.nodes - first.nodes, 50);
    most("script memory gained with measurements in MB", last.heapMB - first.heapMB, 3);
  }
  return out;
}

/** One line for each question, so that two builds can be read side by side. */
export function lines(n: Partial<Numbers>): [name: string, value: string][] {
  const ms = (value: number): string => `${value.toFixed(value < 10 ? 1 : 0)} ms`;
  const out: [string, string][] = [];
  if (n.start) {
    out.push(["first useful screen, median", ms(quantile(n.start.usefulMs, 0.5))], ["first useful screen, worst", ms(quantile(n.start.usefulMs, 1))]);
    out.push(["globe visible, median", ms(quantile(n.start.globeMs, 0.5))], ["globe visible, worst", ms(quantile(n.start.globeMs, 1))]);
  }
  if (n.search) {
    for (const [name, all] of [["", n.search.ms], [", 1,000 exits if the build can", n.search.manyMs]] as const) out.push([`search answer${name}, median`, ms(quantile(all, 0.5))], [`search answer${name}, p95`, ms(quantile(all, 0.95))]);
  }
  for (const [name, one] of [["dragging", n.drag], ["dragging close up", n.close]] as const) {
    if (!one) continue;
    out.push([`${name}, frames each second`, (one.frameMs.length / (one.frameMs.reduce((a, b) => a + b, 0) / 1000)).toFixed(1)]);
    out.push([`${name}, time between frames p95`, ms(quantile(one.frameMs, 0.95))], [`${name}, own work in a frame p95`, ms(quantile(one.workMs, 0.95))], [`${name}, long tasks`, `${one.longTasksMs.length}${one.longTasksMs.length ? `, worst ${ms(Math.max(...one.longTasksMs))}` : ""}`]);
  }
  for (const [name, q] of [["idle", n.idle], ["hidden", n.hidden]] as const) if (q) out.push([`${name} ${q.seconds} s, frames / draws`, `${q.frames} / ${q.draws}`], [`${name}, processor each second`, ms(q.busyMs)]);
  if (n.memory) {
    const { samples, loads } = n.memory;
    const row = (name: string, value: (one: Memory) => string): void => void out.push([name, samples.map(value).join(" / ")]);
    row("memory below, after so many view changes", (one) => one.when);
    row("script memory in MB", (one) => one.heapMB.toFixed(1));
    row("living objects of the engine in MB", (one) => one.objectsMB.toFixed(1));
    row("page elements", (one) => `${one.nodes}`);
    row("event listeners", (one) => `${one.listeners}`);
    row("page process, own memory in MB", (one) => one.pageMB.toFixed(0));
    row("graphics process, own memory in MB", (one) => one.graphicsMB.toFixed(0));
    out.push(["files loaded again by changing the view", loads.length ? `${loads.length} (${[...new Set(loads)].join(", ")})` : "0"]);
  }
  if (n.refresh) {
    const row = (name: string, value: (one: Refresh) => string | number): void => void out.push([name, n.refresh!.map(value).join(" / ")]);
    row("with measurements, after so many changes between Earth and list", (one) => one.when);
    row("measurements that arrived", (one) => one.arrived);
    row("graphics contexts alive / ever made", (one) => `${one.alive} of ${one.made}`);
    row("event listeners, with measurements", (one) => one.listeners);
    row("page elements, with measurements", (one) => one.nodes);
    row("script memory in MB, with measurements", (one) => one.heapMB.toFixed(1));
  }
  return out;
}
