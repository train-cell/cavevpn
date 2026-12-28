import { AgentError } from "@cavevpn/contracts";
import { beforeEach, describe, expect, it } from "vitest";
import { apiError } from "../../src/bridge/errors";
import type { DemoClock } from "../../src/demo/clock";
import { SCENES, demoExits, demoSnapshot } from "../../src/demo/data";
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
});
