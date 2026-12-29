import type { Command } from "@cavevpn/contracts";
import { beforeEach, describe, expect, it } from "vitest";
import type { App } from "../../src/app";
import { DemoAgent } from "../../src/demo/agent";
import type { DemoClock } from "../../src/demo/clock";
import { readOptions } from "../../src/demo/start";
import { createStore } from "../../src/lib/store";
import { Actions } from "../../src/state/actions";
import { createAgent } from "../../src/state/agent";
import { compare, comparisonBlock, connectAgain, measure, stopComparison, stopTest } from "../../src/state/comparison";
import { wayNow } from "../../src/state/speed";
import type { UiState } from "../../src/state/ui";
import { freezeTime, settle } from "./helpers";

let clock: DemoClock;
beforeEach(() => {
  clock = freezeTime();
});

/** The window without its picture, on the service of the demo. */
async function start(query = "scene=EXIT_ACTIVE&speedserver=cloudflare"): Promise<{ app: App; demo: DemoAgent }> {
  const demo = new DemoAgent(clock, readOptions(new URLSearchParams(query)));
  const agent = createAgent(demo);
  agent.start();
  await settle();
  await agent.load("speed");
  return { app: { agent, ui: createStore({ compare: null } as unknown as UiState), actions: new Actions(agent) }, demo };
}
/** Time passes in small pieces, so that whoever waits can go on in between. */
async function pass(ms: number): Promise<void> {
  for (let left = ms; left > 0; left -= 100) {
    clock.advance(100);
    await settle();
  }
}
async function passUntil(done: () => boolean, ms = 200_000): Promise<void> {
  for (let left = ms; left > 0 && !done(); left -= 100) await pass(100);
  expect(done()).toBe(true);
}
const changes = (demo: DemoAgent): Command[] => demo.log.map((l) => l.command).filter((c) => /^(connection\.|speed\.(run|cancel))/.test(c));
const steps = (app: App): string[] => Object.values(app.ui.get().compare!.steps);
const stepIs = (app: App, step: "tunnel" | "disconnect" | "direct" | "reconnect", mark: string) => (): boolean => app.ui.get().compare?.steps[step] === mark;
const over = (app: App) => (): boolean => app.ui.get().compare?.state !== "running";
const WAY = { way: "tunnel", exitId: "exit-fra", profileId: "prof-exit" };

describe("one test", () => {
  it("ends with a result in its place", async () => {
    const { app } = await start("scene=OFF&speedserver=cloudflare");
    const test = measure(app);
    await pass(25_000);
    expect(await test).toEqual({ kind: "ok" });
    expect(app.agent.store.get().speed.data).toMatchObject({ running: null, results: [{ way: "direct" }] });
  });
  it("says why it failed, with the word of the service", async () => {
    const { app } = await start("scene=OFF&speedserver=cloudflare&speedend=failed");
    const test = measure(app);
    await pass(25_000);
    expect(await test).toMatchObject({ kind: "failed", error: { reasonCode: "SPEED_SERVER_FAILED" } });
    expect(app.agent.store.get().speed.data?.results).toEqual([]);
  });
  it("leaves no result when it is cancelled", async () => {
    const { app, demo } = await start("scene=OFF&speedserver=cloudflare&speedpast=both");
    const before = app.agent.store.get().speed.data?.results;
    const test = measure(app);
    await pass(5000);
    await stopTest(app);
    await settle();
    expect(await test).toEqual({ kind: "cancelled" });
    expect(app.agent.store.get().speed.data).toEqual({ running: null, results: before });
    expect(changes(demo)).toEqual(["speed.run", "speed.cancel"]);
  });
  it("does not wait for ever for a service that went silent", async () => {
    const { app, demo } = await start("scene=OFF&speedserver=cloudflare");
    const test = measure(app);
    await settle();
    // The service forgets it. No message ever comes.
    (demo.speed as unknown as { test: { stop: () => void } }).test.stop();
    await pass(121_000);
    expect(await test).toMatchObject({ kind: "failed", error: { reasonCode: "TIMEOUT" } });
  });
});

describe("the comparison", () => {
  it("measures, disconnects, measures and connects the same profile again", async () => {
    const { app, demo } = await start();
    void compare(app);
    await passUntil(over(app));
    expect(app.ui.get().compare).toMatchObject({ state: "done", why: null });
    expect(steps(app)).toEqual(["done", "done", "done", "done"]);
    expect(changes(demo)).toEqual(["speed.run", "connection.disconnect", "speed.run", "connection.connect"]);
    expect(demo.log.find((l) => l.command === "connection.connect")?.payload).toEqual({ profileId: "prof-exit", exitId: "exit-fra" });
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
    expect(app.agent.store.get().speed.data?.results.map((r) => r.way)).toEqual(["direct", "tunnel"]);
  });

  it("touches nothing when the first test fails", async () => {
    const { app, demo } = await start("scene=EXIT_ACTIVE&speedserver=cloudflare&speedend=busy");
    void compare(app);
    await passUntil(over(app));
    expect(steps(app)).toEqual(["failed", "skipped", "skipped", "skipped"]);
    expect(app.ui.get().compare?.why).toMatchObject({ kind: "failed", error: { reasonCode: "SPEED_SERVER_BUSY" } });
    expect(changes(demo)).toEqual(["speed.run"]);
  });

  it("connects again when the test without a VPN fails", async () => {
    const { app, demo } = await start();
    void compare(app);
    await passUntil(stepIs(app, "direct", "running"));
    demo.speed.end.how = "failed";
    await passUntil(over(app));
    expect(steps(app)).toEqual(["done", "done", "failed", "done"]);
    expect(app.ui.get().compare?.why).toMatchObject({ error: { reasonCode: "SPEED_SERVER_FAILED" } });
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
  });

  it("connects again when the person stops it without a VPN", async () => {
    const { app } = await start();
    void compare(app);
    await passUntil(stepIs(app, "direct", "running"));
    await pass(3000);
    stopComparison(app);
    expect(app.ui.get().compare).toMatchObject({ state: "running", stopping: true });
    await passUntil(over(app));
    expect(app.ui.get().compare).toMatchObject({ state: "stopped", why: { kind: "cancelled" } });
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
  });

  it("does not disconnect when the person stops it before", async () => {
    const { app, demo } = await start();
    void compare(app);
    await pass(3000);
    stopComparison(app);
    await passUntil(over(app));
    expect(app.ui.get().compare).toMatchObject({ state: "stopped", why: { kind: "cancelled" } });
    expect(changes(demo)).toEqual(["speed.run", "speed.cancel"]);
  });

  it("does not disconnect either when the first test was over before it could be stopped", async () => {
    const { app, demo } = await start("scene=EXIT_ACTIVE&speedserver=cloudflare&fail=speed.cancel:BUSY");
    void compare(app);
    await pass(3000);
    stopComparison(app);
    await passUntil(over(app));
    expect(app.ui.get().compare).toMatchObject({ steps: { tunnel: "done", disconnect: "skipped" }, why: { kind: "cancelled" } });
    expect(changes(demo)).not.toContain("connection.disconnect");
  });

  it("connects again without a second test when it is stopped while it disconnects", async () => {
    const { app, demo } = await start();
    void compare(app);
    await passUntil(stepIs(app, "disconnect", "running"));
    stopComparison(app);
    await passUntil(over(app));
    expect(steps(app)).toEqual(["done", "done", "skipped", "done"]);
    expect(changes(demo)).toEqual(["speed.run", "connection.disconnect", "connection.connect"]);
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
  });

  it("says that the VPN is off when it cannot be opened again, and can try once more", async () => {
    const { app, demo } = await start();
    void compare(app);
    await passUntil(stepIs(app, "direct", "running"));
    demo.setFailure("connection.connect", "BUSY");
    await passUntil(over(app));
    expect(steps(app)).toEqual(["done", "done", "done", "failed"]);
    expect(app.ui.get().compare).toMatchObject({ state: "stopped", why: { kind: "failed", error: { reasonCode: "BUSY" } } });
    expect(wayNow(app.agent.store.get())?.way).toBe("direct");
    demo.setFailure("connection.connect", null);
    const again = connectAgain(app, app.ui.get().compare!.way);
    await pass(5000);
    expect(await again).toEqual({ kind: "ok" });
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
  });

  it("goes on being connected when it cannot disconnect", async () => {
    const { app, demo } = await start("scene=EXIT_ACTIVE&speedserver=cloudflare&fail=connection.disconnect:BUSY");
    void compare(app);
    await passUntil(over(app));
    expect(steps(app)).toEqual(["done", "failed", "skipped", "skipped"]);
    expect(changes(demo)).not.toContain("connection.connect");
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
  });

  it("leaves a connection alone that somebody else opened meanwhile", async () => {
    const { app, demo } = await start();
    void compare(app);
    await passUntil(stepIs(app, "direct", "running"));
    demo.show("HOME_ACTIVE");
    await passUntil(over(app));
    expect(app.ui.get().compare).toMatchObject({ state: "stopped", why: { kind: "changed" } });
    expect(changes(demo)).not.toContain("connection.connect");
  });

  it("comes back after a short loss of the service and still connects again", async () => {
    const { app, demo } = await start();
    void compare(app);
    await passUntil(stepIs(app, "direct", "running"));
    demo.setLink("unreachable");
    await pass(5000);
    expect(app.ui.get().compare?.state).toBe("running");
    demo.setLink("ready");
    await passUntil(over(app));
    expect(steps(app)).toEqual(["done", "done", "failed", "done"]);
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
  });

  it("ends when the service stays away, and says so", async () => {
    const { app, demo } = await start();
    void compare(app);
    await passUntil(stepIs(app, "direct", "running"));
    demo.setLink("unreachable");
    await passUntil(over(app), 40_000);
    expect(app.ui.get().compare?.why).toMatchObject({ kind: "failed", error: { reasonCode: "AGENT_UNREACHABLE" } });
  });

  it("starts once, also when it is asked twice", async () => {
    const { app, demo } = await start();
    void compare(app);
    void compare(app);
    await passUntil(over(app));
    expect(changes(demo).filter((c) => c === "connection.disconnect")).toHaveLength(1);
  });

  it("is not offered where it would open what a rule keeps closed", async () => {
    const blocked = async (query: string): Promise<string | null> => comparisonBlock((await start(`speedserver=cloudflare&${query}`)).app.agent.store.get());
    expect(await blocked("scene=EXIT_ACTIVE")).toBeNull();
    expect(await blocked("scene=EXIT_ACTIVE&managed")).toBe("managed");
    expect(await blocked("scene=OFF")).toBe("off");
    expect(await blocked("scene=LOCAL_FILTERS")).toBe("off");
    expect(await blocked("scene=PAUSED")).toBe("paused");
    expect(await blocked("scene=CONNECTING")).toBe("moving");
    expect(await blocked("scene=BLOCKED")).toBe("unsure");
  });
  it("is not offered with a strict profile, and does not start then", async () => {
    const { app, demo } = await start();
    demo.elsewhere({ profiles: (all) => all.map((p) => ({ ...p, failureMode: "strict" as const })) });
    await settle();
    expect(comparisonBlock(app.agent.store.get())).toBe("strict");
    await compare(app);
    expect(app.ui.get().compare).toBeNull();
    expect(changes(demo)).toEqual([]);
  });
});
