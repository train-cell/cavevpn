import { AgentError, type AgentEvent, type Operation, type Preferences, type SpeedProgress, type SpeedResult } from "@cavevpn/contracts";
import { apiError } from "../bridge/errors";
import { DIRECT, wayKey, type Way } from "../state/speed";
import type { DemoClock } from "./clock";
import { at } from "./data";

/** How the tests of the demo end. */
export type SpeedEnd = "ok" | "busy" | "failed" | "limit" | "changed" | "offline" | "partial";
/** What was measured before the window opened. */
export type SpeedPast = "none" | "direct" | "tunnel" | "both" | "many" | "old" | "elsewhere" | "partial" | "gateway" | "modes";
export type SpeedChoice = "none" | "cloudflare" | "librespeed";

export const SERVERS: Record<SpeedChoice, Preferences["speedServer"]> = {
  none: null,
  cloudflare: { kind: "cloudflare", url: "https://speed.cloudflare.com" },
  librespeed: { kind: "librespeed", url: "https://speed.example.net/backend/" },
};

/** An invented line, and what is left of it on the way through an exit. A far exit answers later. */
interface Line {
  down: number;
  up: number;
  ms: number;
}
const LINE: Line = { down: 212.6, up: 43.8, ms: 14.2 };
const EXITS: Record<string, Line> = {
  "exit-fra": { down: 174.3, up: 38.6, ms: 43.1 },
  "exit-ams": { down: 168.9, up: 37.2, ms: 47.9 },
  "exit-sto": { down: 151.4, up: 35.5, ms: 65.7 },
  "exit-nyc": { down: 96.8, up: 27.1, ms: 119.4 },
};
/** At home the traffic goes out where it would have gone out anyway. */
const HOME: Line = { down: 203.9, up: 42.6, ms: 16.8 };
const lineOf = (way: Way): Line => (way.way === "direct" ? LINE : way.mode === "HOME_GATEWAY" ? HOME : (EXITS[way.exitId ?? ""] ?? { down: 88.2, up: 24.4, ms: 138.5 }));

const LATENCY_MS = 1600;
const DIRECTION_MS = 10_000;
const SLOW_START_MS = 2000;
const STEP_MS = 200;
const round = (value: number): number => Math.round(value * 10) / 10;

export function resultOf(way: Way, seconds: number, more: Partial<SpeedResult> = {}): SpeedResult {
  const { down, up, ms } = lineOf(way);
  return {
    resultId: `speed-demo-${wayKey(way)}-${seconds}`,
    at: at(seconds),
    way: way.way,
    mode: way.mode,
    exitId: way.exitId,
    profileId: way.profileId,
    serverKind: "cloudflare",
    serverHost: "speed.cloudflare.com",
    networkId: "net-2",
    downMbps: down,
    upMbps: up,
    idleMs: ms,
    jitterMs: round(ms / 16),
    downLoadedMs: round(ms * 1.4 + 9),
    upLoadedMs: round(ms * 1.6 + 12),
    bytesUsed: Math.round(((down + up) * DIRECTION_MS * 125) / 1.06),
    reasonCode: null,
    ...more,
  };
}

const through = (exitId: string, profileId = "prof-exit"): Way => ({ way: "tunnel", mode: "DIRECT", exitId, profileId });
/** The gateway chooses what comes after it, so its ways have no exit here. */
const viaGateway = (mode: "HOME_GATEWAY" | "GATEWAY_EXIT"): Way => ({ way: "tunnel", mode, exitId: null, profileId: "prof-home" });
const PAST: Record<SpeedPast, () => SpeedResult[]> = {
  none: () => [],
  direct: () => [resultOf(DIRECT, -900)],
  tunnel: () => [resultOf(through("exit-fra"), -600)],
  both: () => [resultOf(through("exit-fra"), -600), resultOf(DIRECT, -900)],
  many: () => [resultOf(through("exit-fra"), -600), resultOf(DIRECT, -900), resultOf(through("exit-nyc"), -5400), resultOf(through("exit-ams", "prof-movie"), -7200), resultOf(through("exit-removed"), -9000)],
  old: () => [resultOf(through("exit-fra"), -600), resultOf(DIRECT, -26 * 3600)],
  elsewhere: () => [resultOf(through("exit-fra"), -600), resultOf(DIRECT, -900, { networkId: "net-1" })],
  // At home over the gateway, and without it three days ago at the office.
  gateway: () => [resultOf(viaGateway("HOME_GATEWAY"), -600), resultOf(DIRECT, -3 * 86_400, { networkId: "net-1" })],
  // The same profile went through the gateway to an exit before it was changed.
  modes: () => [resultOf(viaGateway("HOME_GATEWAY"), -600), resultOf(DIRECT, -900), resultOf(viaGateway("GATEWAY_EXIT"), -5400)],
  partial: () => [resultOf(through("exit-fra"), -600, { upMbps: null, upLoadedMs: null, reasonCode: "SPEED_SERVER_FAILED" }), resultOf(DIRECT, -900)],
};

/** The code of an error is a wide class, and the reason says exactly what it was. */
const refusal = (reason: string): AgentError => new AgentError({ ...apiError("CONFLICT", false), safeParams: { reason } });

interface Host {
  clock: DemoClock;
  way: () => Way | null;
  network: () => string;
  why: () => "BUSY" | "SPEED_NOT_NOW" | "AGENT_UNREACHABLE" | null;
  server: () => Preferences["speedServer"];
  operation: () => Operation;
  over: (operation: Operation, result: "ok" | "cancelled") => Operation;
  emit: <E extends "operation.progress" | "speed.changed">(event: E, data: Extract<AgentEvent, { event: E }>["data"], more?: Partial<AgentEvent>) => void;
}

/**
 * A speed test with invented numbers that behave like measured ones: they start
 * slowly, never stand quite still, and a way through an exit has less left and
 * answers later. It asks nobody.
 */
export class DemoSpeed {
  private results: SpeedResult[];
  private test: { operation: Operation; way: Way; since: number; progress: SpeedProgress; stop: () => void } | null = null;
  private count = 0;
  /** A test of another account. The service does one at a time. */
  private stranger: Operation | null = null;

  constructor(
    private readonly host: Host,
    past: SpeedPast,
    readonly end: { how: SpeedEnd },
  ) {
    this.results = PAST[past]();
  }

  read(): { running: SpeedProgress | null; results: SpeedResult[] } {
    return { running: this.test?.progress ?? null, results: this.results };
  }
  clear(): void {
    this.results = [];
  }

  /**
   * Somebody else who uses this computer measures for a while. "told" says so to
   * everybody, as a service did that sent the news of its work to every account.
   */
  someoneElse(ms: number, told = false, result: "ok" | "cancelled" = "ok"): void {
    const operation = this.host.operation();
    this.stranger = operation;
    const tell = (one: Operation): void => void (told && this.host.emit("operation.progress", one, { operationId: one.operationId }));
    tell(operation);
    this.host.clock.after(ms, () => {
      this.stranger = null;
      tell(this.host.over(operation, result));
    });
  }

  run(): { operationId: string; operation: Operation } {
    if (!this.host.server()) throw refusal("SPEED_NO_SERVER");
    const why = this.host.why();
    if (why === "SPEED_NOT_NOW") throw refusal(why);
    if (why || this.test || this.stranger) throw new AgentError(apiError("BUSY"));
    if (this.end.how === "offline") throw refusal("NO_NETWORK");
    const operation = this.host.operation();
    const { operationId } = operation;
    this.test = {
      operation,
      way: this.host.way()!,
      since: this.host.clock.mono(),
      progress: { operationId, phase: "latency", percent: 0, mbps: null, latencyMs: null, bytesUsed: 0 },
      stop: this.host.clock.every(STEP_MS, () => this.step()),
    };
    return { operationId, operation };
  }

  cancel(): void {
    if (this.test) this.finish("cancelled", null);
  }

  private step(): void {
    const test = this.test;
    if (!test) return;
    const now = this.host.way();
    if (!now || wayKey(now) !== wayKey(test.way) || (this.end.how === "changed" && this.passed > 7000)) return this.finish("SPEED_WAY_CHANGED", null);
    if (this.end.how === "busy" && this.passed > 900) return this.finish("SPEED_SERVER_BUSY", null);
    if (this.end.how === "failed" && this.passed > 5000) return this.finish("SPEED_SERVER_FAILED", null);
    if (this.end.how === "limit" && this.passed > 4200) return this.finish("SPEED_LIMIT", null);
    const line = lineOf(test.way);
    const all = LATENCY_MS + 2 * DIRECTION_MS;
    if (this.passed >= all) return this.finish(null, this.measured(test.way));
    const wave = (n: number): number => Math.sin(this.passed / 310 + n) * 0.6 + Math.sin(this.passed / 1370 + 2 * n) * 0.4;
    const upload = this.passed >= LATENCY_MS + DIRECTION_MS;
    const phase = this.passed < LATENCY_MS ? "latency" : upload ? "upload" : "download";
    const since = this.passed - LATENCY_MS - (upload ? DIRECTION_MS : 0);
    const full = upload ? line.up : line.down;
    // Half of the way is there after half a second, all of it after two, as with a real connection.
    const share = Math.min(1, Math.max(0, since) / SLOW_START_MS) ** 0.7;
    const mbps = phase === "latency" || since < 300 ? null : round(full * share * (1 + 0.035 * wave(upload ? 2 : 1)));
    const load = phase === "latency" ? 1 : 1.45;
    test.progress = {
      ...test.progress,
      phase,
      percent: Math.floor((this.passed / all) * 100),
      mbps,
      latencyMs: round(line.ms * load * (1 + 0.09 * wave(3))),
      bytesUsed: test.progress.bytesUsed + Math.round(((mbps ?? 0) * STEP_MS * 125)),
    };
    this.host.emit("speed.changed", { running: test.progress, result: null });
  }

  private get passed(): number {
    return this.host.clock.mono() - this.test!.since;
  }

  private measured(way: Way): SpeedResult {
    const seconds = (this.host.clock.now() - Date.parse(at(0))) / 1000;
    const server = this.host.server()!;
    const again = this.results.some((r) => wayKey(r) === wayKey(way)) ? 0.978 : 1;
    const first = resultOf(way, seconds, { networkId: this.host.network() });
    return {
      ...first,
      resultId: `speed-demo-${++this.count}`,
      downMbps: round(first.downMbps! * again),
      serverKind: server.kind,
      serverHost: new URL(server.url).host,
      bytesUsed: this.test!.progress.bytesUsed,
      ...(this.end.how === "partial" ? { upMbps: null, upLoadedMs: null, reasonCode: "SPEED_LIMIT" } : {}),
    };
  }

  private finish(why: "cancelled" | string | null, result: SpeedResult | null): void {
    const { operation, stop } = this.test!;
    stop();
    this.test = null;
    if (result) this.results = [result, ...this.results.filter((r) => wayKey(r) !== wayKey(result))];
    const ended = this.host.over(operation, why === "cancelled" ? "cancelled" : "ok");
    this.host.emit("speed.changed", { running: null, result });
    this.host.emit("operation.progress", why === null || why === "cancelled" ? ended : { ...ended, stage: "failed", result: "error", reasonCode: why }, { operationId: operation.operationId });
  }
}
