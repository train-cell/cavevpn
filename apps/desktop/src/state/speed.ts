import type { ApiError, Operation, Preferences, SpeedProgress, SpeedResult } from "@cavevpn/contracts";
import type { AgentState } from "./agent";
import { isConfirmed } from "./agent";
import { ACTIVE_STATES, MOVING_STATES } from "./connection";

export type SpeedServer = NonNullable<Preferences["speedServer"]>;

/** The way that every program takes: straight to the Internet, or through one exit or gateway with one profile. */
export interface Way {
  way: SpeedResult["way"];
  /** A profile can go through the gateway to the house, and later through the same gateway to an exit. */
  mode: SpeedResult["mode"];
  /** None when a gateway carries the traffic. The gateway chooses what comes after it. */
  exitId: string | null;
  profileId: string | null;
}

export const DIRECT: Way = { way: "direct", mode: null, exitId: null, profileId: null };
export const wayKey = ({ way, mode, exitId, profileId }: Way): string => (way === "direct" ? "direct" : `${mode ?? ""}/${exitId ?? ""}/${profileId ?? ""}`);

type State = Pick<AgentState, "link" | "snapshot">;

/** The way right now, or null while there is none that would stay the same during a test. In a pause it is the line itself. */
export function wayNow(state: State): Way | null {
  if (!isConfirmed(state)) return null;
  const { state: name, activeExitId, activeProfileId, desired } = state.snapshot;
  if (name === "OFF" || name === "LOCAL_FILTERS" || name === "PAUSED") return DIRECT;
  if (!ACTIVE_STATES.includes(name)) return null;
  const viaGateway = name === "HOME_ACTIVE" || (name === "DEGRADED" && desired === "HOME_GATEWAY") ? "HOME_GATEWAY" : "GATEWAY_EXIT";
  return { way: "tunnel", mode: activeExitId === null ? viaGateway : "DIRECT", exitId: activeExitId, profileId: activeProfileId };
}

/** Why nothing can be measured now. The service would refuse with the same word. */
export function whyNotNow(state: State): "BUSY" | "SPEED_NOT_NOW" | "AGENT_UNREACHABLE" | null {
  if (!isConfirmed(state)) return "AGENT_UNREACHABLE";
  if (wayNow(state)) return null;
  return MOVING_STATES.includes(state.snapshot.state) ? "BUSY" : "SPEED_NOT_NOW";
}

const byAge = (a: SpeedResult, b: SpeedResult): number => Date.parse(b.at) - Date.parse(a.at);

/** Puts a new result in the place of the old one of the same way. */
export const withResult = (all: readonly SpeedResult[], result: SpeedResult): SpeedResult[] => [result, ...all.filter((old) => wayKey(old) !== wayKey(result))].sort(byAge);

export interface Column {
  key: string;
  way: Way | null;
  result: SpeedResult | null;
  /** Every program goes this way at the moment. */
  now: boolean;
}

/**
 * What stands side by side. The first is always the line without a VPN and the
 * second always a VPN, also before anything was measured, so that the places
 * are known from the start and nothing jumps when a number comes. Each way has
 * one place, whatever the service sends.
 */
export function columnsOf(results: readonly SpeedResult[], now: Way | null): Column[] {
  const nowKey = now ? wayKey(now) : null;
  const column = (way: Way, result: SpeedResult | null): Column => ({ key: wayKey(way), way, result, now: wayKey(way) === nowKey });
  const direct = results.find((r) => r.way === "direct") ?? null;
  const newest = new Map<string, SpeedResult>();
  for (const r of results.filter((one) => one.way === "tunnel").sort(byAge)) if (!newest.has(wayKey(r))) newest.set(wayKey(r), r);
  const tunnels = [...newest.values()].map((r) => column(r, r));
  const current = now?.way === "tunnel" ? (tunnels.find((c) => c.key === nowKey) ?? column(now, null)) : null;
  const others = tunnels.filter((c) => c !== current);
  const second = [...(current ? [current] : []), ...others];
  return [column(DIRECT, direct), ...(second.length ? second : [{ key: "none", way: null, result: null, now: false }])];
}

/** The network that this computer is on, or null while nobody has said. */
export const networkNow = (state: Pick<AgentState, "networks">): string | null => state.networks.data?.find((n) => n.current)?.networkId ?? null;

/** Where a result was measured, seen from here. What is not known is neither this network nor another one. */
export function placeOf({ networkId }: SpeedResult, network: string | null): "here" | "elsewhere" | "unknown" {
  if (networkId === null || network === null) return "unknown";
  return networkId === network ? "here" : "elsewhere";
}

const DAY = 24 * 60 * 60_000;
export const isOld = ({ at }: SpeedResult, now: number): boolean => !(now - Date.parse(at) < DAY);

export interface Difference {
  /** Per cent, rounded. Null when one of the two numbers is missing. */
  down: number | null;
  up: number | null;
  /** Milliseconds. */
  idle: number | null;
}
export type NoDifference = "old" | "server" | "network" | "unknown-network";

const percent = (part: number | null, whole: number | null): number | null => (part === null || whole === null || !(whole > 0) ? null : Math.round((part / whole - 1) * 100));

/**
 * How a VPN path differs from the line without it. Two numbers are compared
 * only when nothing but the way was different: the same server, the same
 * network and the same day. A network that is not known is not "the same".
 */
export function differenceOf(direct: SpeedResult, tunnel: SpeedResult, now: number): Difference | NoDifference {
  if (direct.serverKind !== tunnel.serverKind || direct.serverHost !== tunnel.serverHost) return "server";
  if (direct.networkId === null || tunnel.networkId === null) return "unknown-network";
  if (direct.networkId !== tunnel.networkId) return "network";
  if ([direct, tunnel].some((r) => isOld(r, now))) return "old";
  return {
    down: percent(tunnel.downMbps, direct.downMbps),
    up: percent(tunnel.upMbps, direct.upMbps),
    idle: direct.idleMs === null || tunnel.idleMs === null ? null : Math.round(tunnel.idleMs - direct.idleMs),
  };
}

/**
 * The scale of the dial. The steps are not equal, because most lines are slow
 * next to the fastest ones, so every step has its number beside it.
 */
export const STOPS = [0, 5, 10, 25, 50, 100, 250, 500, 1000] as const;

/** Where a speed stands on the dial, from 0 to 1. A faster line fills it, and its number is still right. */
export function shareOf(mbps: number | null): number {
  if (mbps === null || !(mbps > 0)) return 0;
  const step = STOPS.findIndex((stop) => mbps <= stop);
  if (step < 0) return 1;
  const [from, to] = [STOPS[step - 1]!, STOPS[step]!];
  return (step - 1 + (mbps - from) / (to - from)) / (STOPS.length - 1);
}

/**
 * The newest test of this account. Work of the service is told to everybody who
 * may use it, so the type alone says nothing: a test of somebody else could not
 * be cancelled here, and its end is not news for this person.
 */
export const newestTest = ({ operations, ownTests }: Pick<AgentState, "operations" | "ownTests">): Operation | null =>
  Object.values(operations)
    .filter((o) => o.type === "speed-test" && ownTests.includes(o.operationId))
    .reduce<Operation | null>((newest, o) => (newest && Date.parse(newest.startedAt) > Date.parse(o.startedAt) ? newest : o), null);

/** A test that runs now. A late answer about one that has ended does not bring it back. */
export function runningTest(state: Pick<AgentState, "link" | "snapshot" | "operations" | "speed">): SpeedProgress | null {
  const running = state.speed.data?.running ?? null;
  if (!running || !isConfirmed(state)) return null;
  const operation = state.operations[running.operationId];
  return operation && operation.result !== "pending" ? null : running;
}

/**
 * What a running test has said until now. The final numbers come only with the
 * result, so these are shown as "so far". It is kept from every message, also
 * from those that no picture was made of.
 */
export interface SoFar {
  operationId: string;
  phase: SpeedProgress["phase"];
  /** Round trips that were reported while nothing else was on the line. */
  trips: readonly number[];
  /** The last speed of each direction. */
  downMbps: number | null;
  upMbps: number | null;
}

export function follow(before: SoFar | null, { operationId, phase, latencyMs, mbps }: SpeedProgress): SoFar {
  const old = before?.operationId === operationId ? before : { operationId, phase, trips: [], downMbps: null, upMbps: null };
  return {
    operationId,
    phase,
    trips: phase === "latency" && latencyMs !== null ? [...old.trips, latencyMs] : old.trips,
    downMbps: phase === "download" ? (mbps ?? old.downMbps) : old.downMbps,
    upMbps: phase === "upload" ? (mbps ?? old.upMbps) : old.upMbps,
  };
}

/** The numbers of the phases that are over. A phase that this window did not see from its start has none. */
export function finishedPhases(so: SoFar | null): { idleMs: number | null; downMbps: number | null } {
  if (!so || so.phase === "latency") return { idleMs: null, downMbps: null };
  const sorted = [...so.trips].sort((a, b) => a - b);
  const middle = sorted.length >> 1;
  const idleMs = sorted.length ? (sorted.length % 2 ? sorted[middle]! : (sorted[middle - 1]! + sorted[middle]!) / 2) : null;
  return { idleMs, downMbps: so.phase === "upload" ? so.downMbps : null };
}

export const CLOUDFLARE: SpeedServer = { kind: "cloudflare", url: "https://speed.cloudflare.com" };

export type AddressProblem = "empty" | "https" | "address" | "extra";

/** The folder of an own server as a full address, or what is wrong with it. */
export function readServerUrl(text: string): { url: string } | { problem: AddressProblem } {
  const raw = text.trim();
  if (!raw) return { problem: "empty" };
  if (/\s/.test(raw)) return { problem: "address" };
  let url: URL;
  try {
    url = new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(raw) ? raw : `https://${raw}`);
  } catch {
    return { problem: "address" };
  }
  if (url.protocol !== "https:") return { problem: "https" };
  if (url.username || url.password || url.search || url.hash) return { problem: "extra" };
  if (!url.hostname.includes(".") && !url.hostname.startsWith("[") && url.hostname !== "localhost") return { problem: "address" };
  // A person may copy the address of one of the two files. The folder is meant.
  const folder = url.pathname.replace(/(?:garbage|empty)\.php$/, "");
  return { url: `${url.origin}${folder.endsWith("/") ? folder : `${folder}/`}` };
}

export const hostOf = (server: SpeedServer): string => new URL(server.url).host;

/** What the newest test ended with, when that was not a result. */
export function endedBadly(state: Pick<AgentState, "operations" | "ownTests">, failure: ApiError | null): Pick<ApiError, "reasonCode" | "safeParams"> | null {
  if (failure) return failure;
  const last = newestTest(state);
  return last?.result === "error" ? { reasonCode: (last.reasonCode ?? "INTERNAL") as ApiError["reasonCode"] } : null;
}
