import { AgentError } from "@cavevpn/contracts";
import { beforeEach, describe, expect, it } from "vitest";
import { apiError } from "../../src/bridge/errors";
import { readLink } from "../../src/bridge/tauri";
import type { DemoClock } from "../../src/demo/clock";
import { SCENES, demoExits, demoPreferences, demoService, demoSnapshot } from "../../src/demo/data";
import { newestTest } from "../../src/state/speed";
import { resultOf } from "../../src/demo/speed";
import { Actions } from "../../src/state/actions";
import { createAgent, isConfirmed } from "../../src/state/agent";
import { HandBridge, freezeTime, settle } from "./helpers";

let clock: DemoClock;
let bridge: HandBridge;
beforeEach(() => {
  clock = freezeTime();
  bridge = new HandBridge();
});

const active = (more = {}) => ({ ...SCENES.EXIT_ACTIVE(), ...more });

describe("the picture of the agent", () => {
  it("takes the first snapshot as the truth", async () => {
    const agent = createAgent(bridge);
    agent.start();
    expect(isConfirmed(agent.store.get())).toBe(false);
    await settle();
    expect(isConfirmed(agent.store.get())).toBe(true);
    expect(agent.store.get().exits.data).toHaveLength(demoExits().length);
  });

  it("ignores an event that is older than what it knows", async () => {
    const agent = createAgent(bridge);
    agent.start();
    await settle();
    bridge.send(demoSnapshot({ state: "OFF", sequence: 8, generation: 3 }));
    bridge.send(active({ sequence: 9, generation: 2 }));
    bridge.send(active({ sequence: 7, generation: 3 }));
    expect(agent.store.get().snapshot?.state).toBe("OFF");
  });

  it("asks again when an event comes from another run of the agent", async () => {
    const agent = createAgent(bridge);
    agent.start();
    await settle();
    const before = bridge.count("core.snapshot");
    bridge.emit("exits.changed", {}, "another-run");
    bridge.emit("exits.changed", {}, "another-run");
    clock.advance(200);
    await settle();
    expect(bridge.count("core.snapshot")).toBe(before + 1);
  });

  it("reads the rules again on another network, and the networks only when somebody wanted them", async () => {
    const agent = createAgent(bridge);
    agent.start();
    await settle();
    const before = bridge.count("service.status");
    bridge.emit("networks.changed", {});
    await settle();
    expect(bridge.count("service.status")).toBe(before + 1);
    expect(bridge.count("networks.list")).toBe(0);
    bridge.answers["networks.list"] = () => ({ items: [] });
    await agent.load("networks");
    bridge.emit("networks.changed", {});
    await settle();
    expect(bridge.count("service.status")).toBe(before + 2);
    expect(bridge.count("networks.list")).toBe(2);
  });

  describe("a speed test", () => {
    const running = { operationId: "op-1", phase: "download" as const, percent: 30, mbps: 90, latencyMs: 60, bytesUsed: 1000 };
    const past = [resultOf({ way: "direct", mode: null, exitId: null, profileId: null }, -900)];
    const own = resultOf({ way: "tunnel", mode: "DIRECT", exitId: "exit-fra", profileId: "prof-exit" }, 0);
    const started = async () => {
      const agent = createAgent(bridge);
      bridge.answers["speed.results"] = () => ({ running: null, results: past });
      agent.start();
      await settle();
      return agent;
    };
    it("asks for all results when it hears of one before it has read them", async () => {
      const agent = await started();
      expect(bridge.count("speed.results")).toBe(0);
      bridge.emit("speed.changed", { running: null, result: own });
      await settle();
      expect(bridge.count("speed.results")).toBe(1);
      expect(agent.store.get().speed.data?.results).toEqual(past);
    });
    it("puts a result beside the others and forgets the numbers on the way to it", async () => {
      const agent = await started();
      await agent.load("speed");
      bridge.emit("speed.changed", { running, result: null });
      expect(agent.store.get()).toMatchObject({ speed: { data: { running, results: past } }, soFar: { downMbps: 90 } });
      bridge.emit("speed.changed", { running: null, result: own });
      expect(agent.store.get().speed.data).toEqual({ running: null, results: [own, ...past] });
      expect(agent.store.get().soFar).toBeNull();
    });
    it("shows a result at once and then what the service kept", async () => {
      const agent = await started();
      await agent.load("speed");
      // It counts the new one and the old one as the same way. Only the service knows that.
      bridge.answers["speed.results"] = () => ({ running: null, results: [own] });
      bridge.emit("speed.changed", { running: null, result: own });
      expect(agent.store.get().speed.data?.results).toEqual([own, ...past]);
      await settle();
      expect(agent.store.get().speed.data?.results).toEqual([own]);
    });
    it("takes only what this account was told alone for a test of its own", async () => {
      const agent = await started();
      const work = (operationId: string) => ({ operationId, type: "speed-test", stage: "PREFLIGHT", generation: 1, startedAt: "2026-12-29T10:00:00Z", result: "pending" });
      bridge.emit("operation.progress", work("op-9"));
      expect(agent.store.get().operations["op-9"]).toBeDefined();
      expect(newestTest(agent.store.get())).toBeNull();
      bridge.emit("operation.progress", work("op-1"));
      bridge.emit("speed.changed", { running, result: null });
      expect(newestTest(agent.store.get())?.operationId).toBe("op-1");
      // A window that opens in the middle of a test learns it from the answer.
      bridge.answers["speed.results"] = () => ({ running: { ...running, operationId: "op-9" }, results: past });
      const other = createAgent(bridge);
      other.start();
      await other.load("speed");
      bridge.emit("operation.progress", work("op-9"));
      expect(newestTest(other.store.get())?.operationId).toBe("op-9");
    });
    it("does not go on in the window when the service is gone", async () => {
      const agent = await started();
      await agent.load("speed");
      bridge.emit("speed.changed", { running, result: null });
      bridge.setLink("unreachable");
      expect(agent.store.get()).toMatchObject({ speed: { data: { running: null, results: past } }, soFar: null });
    });
  });

  it("confirms nothing after a lost link until a new snapshot arrives", async () => {
    const agent = createAgent(bridge);
    bridge.answers["core.snapshot"] = () => active();
    agent.start();
    await settle();
    expect(isConfirmed(agent.store.get())).toBe(true);
    bridge.setLink("unreachable");
    expect(isConfirmed(agent.store.get())).toBe(false);
    // The link is back, but the answer is still on its way.
    let answer: (value: ReturnType<typeof active>) => void = () => undefined;
    bridge.answers["core.snapshot"] = () => new Promise((done) => (answer = done));
    bridge.setLink("ready");
    await settle();
    expect(agent.store.get().link).toBe("ready");
    expect(isConfirmed(agent.store.get())).toBe(false);
    answer(active({ streamId: "demo-2" }));
    await settle();
    expect(isConfirmed(agent.store.get())).toBe(true);
  });

  it("never confirms a last known state", async () => {
    const agent = createAgent(bridge);
    bridge.answers["core.snapshot"] = () => SCENES["last-known"]();
    agent.start();
    await settle();
    bridge.setLink("ready");
    await settle();
    expect(isConfirmed(agent.store.get())).toBe(false);
  });

  it("remembers the exit of this run, and none from the run before", async () => {
    const agent = createAgent(bridge);
    agent.start();
    await settle();
    bridge.setLink("connecting");
    bridge.send(active({ streamId: "last-known", sequence: 90, generation: 90, activeExitId: "exit-old", requestedExitId: null }));
    expect(agent.store.get().last).toBeNull();
    bridge.setLink("ready");
    bridge.send(active({ sequence: 91, generation: 91, activeExitId: "exit-fra", requestedExitId: "exit-sto" }));
    expect(agent.store.get().last).toEqual({ exitId: "exit-sto", picked: false });
    bridge.send(demoSnapshot({ state: "OFF", sequence: 92, generation: 92 }));
    expect(agent.store.get().last).toEqual({ exitId: "exit-sto", picked: false });
  });

  it("reads every page of the exceptions and of the rules of a person", async () => {
    const page = <T>(all: readonly T[]) => ({ cursor }: { cursor?: string | null }) => {
      const from = Number(cursor ?? 0);
      return { items: all.slice(from, from + 2), nextCursor: from + 2 < all.length ? String(from + 2) : null };
    };
    const rules = ["a", "b", "c", "d", "e"].map((id) => ({ id, domain: `${id}.example.org`, includeSubdomains: false, createdAt: "2026-12-30T09:00:00Z" }));
    const exceptions = rules.map(({ id, domain }) => ({ id, domain, includeSubdomains: false, categories: ["ads" as const], createdAt: "2026-12-30T09:00:00Z", expiresAt: "2026-12-30T10:00:00Z" }));
    bridge.answers["personalRules.list"] = page(rules);
    bridge.answers["exceptions.list"] = page(exceptions);
    const agent = createAgent(bridge);
    agent.start();
    await settle();
    await agent.load("personalRules", "exceptions");
    expect(agent.store.get().personalRules.data).toHaveLength(5);
    expect(agent.store.get().exceptions.data?.map((e) => e.id)).toEqual(["a", "b", "c", "d", "e"]);
  });

  it("reads every page of a long list", async () => {
    const all = Array.from({ length: 450 }, (_, i) => ({ ...demoExits()[0]!, exitId: `e${i}` }));
    bridge.answers["exits.list"] = ({ cursor }) => {
      const from = Number(cursor ?? 0);
      return { items: all.slice(from, from + 200), nextCursor: from + 200 < all.length ? String(from + 200) : null };
    };
    const agent = createAgent(bridge);
    agent.start();
    await settle();
    await settle();
    expect(agent.store.get().exits.data?.map((e) => e.exitId)).toEqual(all.map((e) => e.exitId));
  });

  it("keeps the old list and names the problem when a refresh fails", async () => {
    const agent = createAgent(bridge);
    agent.start();
    await settle();
    bridge.answers["exits.list"] = () => {
      throw new AgentError(apiError("TIMEOUT"));
    };
    await agent.load("exits");
    const { exits } = agent.store.get();
    expect(exits.data).not.toBeNull();
    expect(exits.error?.reasonCode).toBe("TIMEOUT");
  });

  it("does not let a slow old answer replace a newer one", async () => {
    const agent = createAgent(bridge);
    agent.start();
    await settle();
    const slow: ((items: ReturnType<typeof demoExits>) => void)[] = [];
    bridge.answers["exits.list"] = () => new Promise((done) => slow.push((items) => done({ items, nextCursor: null })));
    void agent.load("exits");
    void agent.load("exits");
    slow[1]!([demoExits()[1]!]);
    await settle();
    slow[0]!([demoExits()[0]!]);
    await settle();
    expect(agent.store.get().exits.data?.map((e) => e.exitId)).toEqual([demoExits()[1]!.exitId]);
  });

  it("turns an unreachable agent and a wrong version into different links", async () => {
    const agent = createAgent(bridge);
    bridge.answers["core.snapshot"] = () => {
      throw new AgentError(apiError("SCHEMA_UNSUPPORTED"));
    };
    expect(await agent.resync()).toBe(false);
    expect(agent.store.get().link).toBe("incompatible");
    bridge.answers["core.snapshot"] = () => {
      throw new Error("dial unix agent.sock: secret detail");
    };
    expect(await agent.resync()).toBe(false);
    expect(agent.store.get().link).toBe("unreachable");
    expect(JSON.stringify(agent.store.get())).not.toContain("secret");
  });
});

describe("an account without access", () => {
  const command = "sudo some-tool allow me";
  const refuse = (): never => {
    throw new AgentError(apiError("PERMISSION_DENIED"));
  };

  it("keeps the line it was given while every question fails, and connects by itself", async () => {
    const agent = createAgent(bridge);
    bridge.answers["core.snapshot"] = refuse;
    agent.start();
    await settle();
    expect(agent.store.get()).toMatchObject({ link: "denied", accessCommand: null });
    bridge.setLink("denied", command);
    await agent.resync();
    expect(agent.store.get()).toMatchObject({ link: "denied", accessCommand: command });
    expect(isConfirmed(agent.store.get())).toBe(false);
    bridge.answers["core.snapshot"] = () => demoSnapshot();
    bridge.setLink("ready");
    await settle();
    expect(agent.store.get()).toMatchObject({ link: "ready", accessCommand: null });
    expect(isConfirmed(agent.store.get())).toBe(true);
  });
  it("forgets the line when the service is gone", () => {
    const agent = createAgent(bridge);
    agent.start();
    bridge.setLink("denied", command);
    expect(agent.store.get().accessCommand).toBe(command);
    bridge.setLink("unreachable");
    expect(agent.store.get()).toMatchObject({ link: "unreachable", accessCommand: null });
  });
  it("reads what the shell sends, and never shows a line that hides something", () => {
    expect(readLink("ready")).toEqual(["ready", null]);
    expect(readLink("denied")).toEqual(["denied", null]);
    expect(readLink({ state: "denied", command })).toEqual(["denied", command]);
    expect(readLink({ state: "ready", command })).toEqual(["ready", null]);
    for (const odd of [undefined, null, 7, "new-state", {}, { state: "constructor" }, [command]]) expect(readLink(odd)).toEqual(["unreachable", null]);
    for (const hidden of [`${command}\nrm -r x`, `${command}\r`, `a\u202eb`, `a\u200bb`, "\u001b[2K", " ", "x".repeat(1001), 5]) expect(readLink({ state: "denied", command: hidden })).toEqual(["denied", null]);
  });
});

describe("actions", () => {
  it("sends one command for a double click", async () => {
    const agent = createAgent(bridge);
    const actions = new Actions(agent);
    bridge.answers["connection.disconnect"] = () => ({ operationId: "o", operation: null as never });
    const [first, second] = await Promise.all([actions.call("connection", "connection.disconnect", {}), actions.call("connection", "connection.disconnect", {})]);
    expect(first.ok).toBe(true);
    expect(second.ok).toBe(false);
    expect(bridge.count("connection.disconnect")).toBe(1);
  });

  it("keeps a failure until the next try and asks for the new state after a stale one", async () => {
    const agent = createAgent(bridge);
    const actions = new Actions(agent);
    bridge.answers["preferences.patch"] = () => {
      throw new AgentError(apiError("STALE_REVISION"));
    };
    await actions.call("prefs", "preferences.patch", { theme: "dark" });
    expect(actions.store.get().failures["prefs"]?.reasonCode).toBe("STALE_REVISION");
    expect(bridge.count("core.snapshot")).toBe(1);
    bridge.answers["preferences.patch"] = () => ({}) as never;
    await actions.call("prefs", "preferences.patch", { theme: "dark" });
    expect(actions.store.get().failures["prefs"]).toBeUndefined();
    expect(actions.store.get().pending["prefs"]).toBeUndefined();
  });

  it("asks how the storage is when something was not saved, and again until something is", async () => {
    const agent = createAgent(bridge);
    const actions = new Actions(agent);
    let storage: "ok" | "full" = "full";
    bridge.answers["service.status"] = () => ({ service: { ...demoService(), storage }, preferences: demoPreferences(), updates: [], rules: [] });
    const save = (): Promise<unknown> => actions.call("prefs", "preferences.patch", { theme: "dark" });
    bridge.answers["preferences.patch"] = () => {
      throw new AgentError(apiError("STORAGE_FULL"));
    };
    await save();
    await settle();
    expect(agent.store.get().service.data?.service.storage).toBe("full");
    storage = "ok";
    bridge.answers["preferences.patch"] = () => ({}) as never;
    await save();
    await settle();
    expect(agent.store.get().service.data?.service.storage).toBe("ok");
    await save();
    await settle();
    expect(bridge.count("service.status")).toBe(2);
  });
});
