import type { Operation, SpeedProgress, SpeedResult } from "@cavevpn/contracts";
import { describe, expect, it } from "vitest";
import { SCENES, demoSnapshot } from "../../src/demo/data";
import { resultOf } from "../../src/demo/speed";
import { arc, pointAt, ringAt, RINGS } from "../../src/metrics/dial";
import { DIRECT, STOPS, columnsOf, differenceOf, endedBadly, finishedPhases, follow, isOld, networkNow, newestTest, placeOf, readServerUrl, runningTest, shareOf, wayKey, wayNow, whyNotNow, withResult, type SoFar, type Way } from "../../src/state/speed";
import { loaded, stateWith } from "./helpers";

const NOW = Date.parse("2026-12-29T10:00:00Z");
const through = (exitId: string, profileId = "prof-exit"): Way => ({ way: "tunnel", mode: "DIRECT", exitId, profileId });
const FRA = through("exit-fra");
const NYC = through("exit-nyc");
const HOME: Way = { way: "tunnel", mode: "HOME_GATEWAY", exitId: null, profileId: "prof-home" };
const BEYOND: Way = { ...HOME, mode: "GATEWAY_EXIT" };

describe("the way of a test", () => {
  const at = (name: keyof typeof SCENES) => stateWith(SCENES[name]());
  it("is the line itself without a VPN, also with local filters and in a pause", () => {
    expect(wayNow(at("OFF"))).toEqual(DIRECT);
    expect([wayNow(at("PAUSED")), whyNotNow(at("PAUSED"))]).toEqual([DIRECT, null]);
    expect(wayNow(at("LOCAL_FILTERS"))).toEqual(DIRECT);
  });
  it("is the exit and the profile while a VPN is on", () => {
    expect(wayNow(at("EXIT_ACTIVE"))).toEqual(FRA);
  });
  it("has no exit through a gateway, and still says where it leads", () => {
    expect(wayNow(at("HOME_ACTIVE"))).toEqual(HOME);
    const beyond = { ...SCENES.EXIT_ACTIVE(), activeProfileId: "prof-home", activeExitId: null, desired: "GATEWAY_EXIT" as const };
    expect(wayNow(stateWith(beyond))).toEqual(BEYOND);
    // A check that fails does not change the way.
    expect(wayNow(stateWith({ ...beyond, state: "DEGRADED" }))).toEqual(BEYOND);
    expect(wayNow(stateWith({ ...SCENES.HOME_ACTIVE(), state: "DEGRADED" }))).toEqual(HOME);
  });
  it("is nothing during a change, a block or an error, with the word of the service", () => {
    expect((["BLOCKED", "ERROR", "CONNECTING"] as const).map((name) => [wayNow(at(name)), whyNotNow(at(name))])).toEqual([[null, "SPEED_NOT_NOW"], [null, "SPEED_NOT_NOW"], [null, "BUSY"]]);
  });
  it("is not taken from a state that nobody confirms", () => {
    const lost = { ...at("OFF"), link: "unreachable" as const };
    expect([wayNow(lost), whyNotNow(lost)]).toEqual([null, "AGENT_UNREACHABLE"]);
  });
  it("tells two profiles on one exit apart", () => {
    expect(wayKey(FRA)).not.toBe(wayKey(through("exit-fra", "prof-movie")));
  });
});

describe("the results", () => {
  it("keeps the last one of each way, the newest first", () => {
    const old = [resultOf(FRA, -600), resultOf(DIRECT, -900)];
    const again = resultOf(DIRECT, 0, { resultId: "new" });
    expect(withResult(old, again).map((r) => [r.way, r.resultId === "new"])).toEqual([["direct", true], ["tunnel", false]]);
  });
  const keys = (results: SpeedResult[], now: Way | null) => columnsOf(results, now).map((c) => [c.key, c.result !== null, c.now]);
  it("has two places before anything was measured", () => {
    expect(keys([], DIRECT)).toEqual([["direct", false, true], ["none", false, false]]);
  });
  it("puts the VPN that is on in the second place, also when it was not measured", () => {
    expect(keys([resultOf(NYC, -600)], FRA)).toEqual([["direct", false, false], [wayKey(FRA), false, true], [wayKey(NYC), true, false]]);
    expect(keys([resultOf(NYC, -60), resultOf(FRA, -600), resultOf(DIRECT, -900)], FRA)).toEqual([["direct", true, false], [wayKey(FRA), true, true], [wayKey(NYC), true, false]]);
  });
  it("keeps the two ways through one gateway apart, and never has two places for one way", () => {
    const both = [resultOf(HOME, -600), resultOf(DIRECT, -900), resultOf(BEYOND, -5400)];
    expect(keys(both, HOME)).toEqual([["direct", true, false], [wayKey(HOME), true, true], [wayKey(BEYOND), true, false]]);
    // A service that counts them as one way sends only the last. The other is then not measured.
    expect(keys([both[2]!], HOME)).toEqual([["direct", false, false], [wayKey(HOME), false, true], [wayKey(BEYOND), true, false]]);
    const twice = columnsOf([resultOf(HOME, -600), resultOf(HOME, -60, { resultId: "newer" }), ...both], HOME);
    expect(new Set(twice.map((c) => c.key)).size).toBe(twice.length);
    expect(twice.filter((c) => c.now).map((c) => c.result?.resultId)).toEqual(["newer"]);
    expect(withResult(both, resultOf(HOME, 0)).map((r) => r.mode)).toEqual(["HOME_GATEWAY", null, "GATEWAY_EXIT"]);
  });
  it("marks no place while the connection changes", () => {
    expect(keys([resultOf(FRA, -600)], null)).toEqual([["direct", false, false], [wayKey(FRA), true, false]]);
  });
});

describe("where and when something was measured", () => {
  const list = (current: string | null) => ({ networks: loaded([{ networkId: "net-1", label: null, kind: "wifi" as const, current: current === "net-1" }]) });
  it("is this network, another one, or not known", () => {
    expect([networkNow(list("net-1")), networkNow(list(null)), networkNow({ networks: { ...loaded([]), data: null } })]).toEqual(["net-1", null, null]);
    const at = (networkId: string | null) => resultOf(DIRECT, -900, { networkId });
    expect([placeOf(at("net-1"), "net-1"), placeOf(at("net-2"), "net-1"), placeOf(at(null), "net-1"), placeOf(at("net-1"), null), placeOf(at(null), null)]).toEqual(["here", "elsewhere", "unknown", "unknown", "unknown"]);
  });
  it("is old after a day, and a time that cannot be read is not new", () => {
    const now = Date.parse(resultOf(DIRECT, 0).at);
    expect([isOld(resultOf(DIRECT, -86_399), now), isOld(resultOf(DIRECT, -86_400), now), isOld(resultOf(DIRECT, 0, { at: "?" }), now)]).toEqual([false, true, true]);
  });
});

describe("the difference", () => {
  const direct = resultOf(DIRECT, -900, { downMbps: 200, upMbps: 40, idleMs: 14.2 });
  const tunnel = (more: Partial<SpeedResult> = {}): SpeedResult => resultOf(FRA, -600, { downMbps: 150, upMbps: 50, idleMs: 43.1, ...more });
  it("is per cent of the line for speeds and milliseconds for time", () => {
    expect(differenceOf(direct, tunnel(), NOW)).toEqual({ down: -25, up: 25, idle: 29 });
  });
  it("is unknown where a number is missing, and never a hundred per cent less", () => {
    expect(differenceOf(direct, tunnel({ upMbps: null, idleMs: null }), NOW)).toEqual({ down: -25, up: null, idle: null });
    expect(differenceOf({ ...direct, downMbps: 0 }, tunnel(), NOW)).toMatchObject({ down: null });
  });
  it("needs the same server", () => {
    expect(differenceOf(direct, tunnel({ serverHost: "speed.example.net" }), NOW)).toBe("server");
    expect(differenceOf(direct, tunnel({ serverKind: "librespeed" }), NOW)).toBe("server");
  });
  it("needs the same network, and a network that is not known is not the same", () => {
    expect(differenceOf(direct, tunnel({ networkId: "net-9" }), NOW)).toBe("network");
    expect(differenceOf({ ...direct, networkId: null }, tunnel({ networkId: null }), NOW)).toBe("unknown-network");
  });
  it("needs both from the last 24 hours", () => {
    const day = 24 * 3600;
    const aged = (seconds: number): SpeedResult => ({ ...direct, at: new Date(NOW - seconds * 1000).toISOString() });
    expect(differenceOf(aged(day - 1), tunnel(), NOW)).toMatchObject({ down: -25 });
    expect(differenceOf(aged(day), tunnel(), NOW)).toBe("old");
    expect(differenceOf(direct, { ...tunnel(), at: "not a time" }, NOW)).toBe("old");
  });
});

describe("a test that runs", () => {
  const report = (more: Partial<SpeedProgress>): SpeedProgress => ({ operationId: "op-1", phase: "latency", percent: 1, mbps: null, latencyMs: null, bytesUsed: 0, ...more });
  const after = (...reports: Partial<SpeedProgress>[]): SoFar | null => reports.reduce<SoFar | null>((so, one) => follow(so, report(one)), null);
  it("has no number for a phase that is not over", () => {
    expect(finishedPhases(null)).toEqual({ idleMs: null, downMbps: null });
    expect(finishedPhases(after({ latencyMs: 40 }))).toEqual({ idleMs: null, downMbps: null });
    expect(finishedPhases(after({ latencyMs: 40 }, { phase: "download", mbps: 90 }))).toEqual({ idleMs: 40, downMbps: null });
  });
  it("gives the middle of the answer times at rest and the last speed of the download", () => {
    const so = after({ latencyMs: 40 }, { latencyMs: 90 }, { latencyMs: 44 }, { phase: "download", mbps: 90, latencyMs: 300 }, { phase: "download", mbps: 171 }, { phase: "upload", mbps: 3 });
    expect(finishedPhases(so)).toEqual({ idleMs: 44, downMbps: 171 });
    expect(finishedPhases(after({ latencyMs: 40 }, { latencyMs: 50 }, { phase: "download" }))).toEqual({ idleMs: 45, downMbps: null });
  });
  it("keeps the last speed of each direction, also through a message without one", () => {
    expect(after({ phase: "download", mbps: 171 }, { phase: "upload", mbps: 38 }, { phase: "upload" })).toMatchObject({ downMbps: 171, upMbps: 38 });
    expect(after({ phase: "upload", mbps: 38 }, { operationId: "op-2" })).toMatchObject({ downMbps: null, upMbps: null });
  });
  it("takes nothing from the test before it", () => {
    expect(finishedPhases(after({ latencyMs: 40 }, { phase: "download", mbps: 90 }, { operationId: "op-2", phase: "upload", mbps: 3 }))).toEqual({ idleMs: null, downMbps: null });
  });
  it("is over when its operation is, whatever a late message says", () => {
    const operation = (result: Operation["result"], reasonCode?: string): Record<string, Operation> => ({ "op-1": { operationId: "op-1", type: "speed-test", stage: "PREFLIGHT", generation: 1, startedAt: "2026-12-29T10:00:00Z", result, ...(reasonCode ? { reasonCode } : {}) } as Operation });
    const state = (operations: Record<string, Operation>) => ({ ...stateWith(demoSnapshot()), operations, ownTests: ["op-1"], speed: loaded({ running: report({}), results: [] }) });
    expect(runningTest(state({}))).not.toBeNull();
    expect(runningTest(state(operation("pending")))).not.toBeNull();
    expect(runningTest(state(operation("cancelled")))).toBeNull();
    expect(runningTest({ ...state({}), link: "unreachable" })).toBeNull();
    expect(endedBadly(state(operation("error", "SPEED_LIMIT")), null)).toEqual({ reasonCode: "SPEED_LIMIT" });
    expect(endedBadly(state(operation("error")), null)).toEqual({ reasonCode: "INTERNAL" });
    expect(endedBadly(state(operation("cancelled")), null)).toBeNull();
    // The same work of another account is not news for this one.
    const foreign = { ...state(operation("error", "SPEED_LIMIT")), ownTests: ["op-2"] };
    expect([newestTest(foreign), endedBadly(foreign, null)]).toEqual([null, null]);
  });
});

describe("the address of an own server", () => {
  it("becomes the full address of a folder", () => {
    const urls = ["https://speed.example.net/backend/", "https://speed.example.net/backend", "speed.example.net/backend", " https://speed.example.net/backend/garbage.php ", "https://speed.example.net/backend/empty.php"].map(readServerUrl);
    expect(new Set(urls.map((u) => JSON.stringify(u)))).toEqual(new Set([JSON.stringify({ url: "https://speed.example.net/backend/" })]));
    expect(readServerUrl("speed.example.net:8443")).toEqual({ url: "https://speed.example.net:8443/" });
    expect(readServerUrl("https://[2001:db8::7]/")).toEqual({ url: "https://[2001:db8::7]/" });
  });
  it("is refused with the reason", () => {
    const cases = { "": "empty", "  ": "empty", "http://speed.example.net": "https", "ftp://speed.example.net": "https", "https://": "address", server: "address", "two words.net": "address", "https://me:pass@speed.example.net": "extra", "https://speed.example.net/?a=1": "extra", "https://speed.example.net/#a": "extra" };
    expect(Object.keys(cases).map((text) => [text, (readServerUrl(text) as { problem?: string }).problem])).toEqual(Object.entries(cases));
  });
});

describe("the dial", () => {
  it("has every number of its scale at its mark and grows between them", () => {
    expect(STOPS.map(shareOf)).toEqual(STOPS.map((_, i) => i / (STOPS.length - 1)));
    expect(shareOf(175)).toBeCloseTo(5.5 / 8);
    expect([null, 0, -4, Number.NaN].map(shareOf)).toEqual([0, 0, 0, 0]);
    expect(shareOf(2400)).toBe(1);
  });
  it("draws nothing for zero and turns the long way round past half a circle", () => {
    expect(arc(0, 126)).toBe("");
    expect(arc(0.5, 126)).toMatch(/A126 126 0 0 1 /);
    expect(arc(0.9, 126)).toMatch(/A126 126 0 1 1 /);
    expect(pointAt(0.5, 126)).toEqual([160, 34]);
  });
  it("lets the rock pass without a jump", () => {
    for (let i = 0; i < RINGS; i++) expect(ringAt(i, 1)).toEqual(ringAt(i, 0));
    // A line that comes back to the depth cannot be seen at that moment.
    expect(ringAt(0, 0).opacity).toBe(0);
    expect(ringAt(0, 0.999).opacity).toBeLessThan(0.02);
  });
});
