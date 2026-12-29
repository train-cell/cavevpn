import type { Command } from "@cavevpn/contracts";
import { beforeEach, describe, expect, it } from "vitest";
import type { App } from "../../src/app";
import { DemoAgent } from "../../src/demo/agent";
import type { DemoClock } from "../../src/demo/clock";
import { readOptions } from "../../src/demo/start";
import { createStore } from "../../src/lib/store";
import { Actions } from "../../src/state/actions";
import { createAgent } from "../../src/state/agent";
import { compare, comparisonBlock, connectAgain, measure, resumeNow, stopComparison, stopTest } from "../../src/state/comparison";
import { endedBadly, newestTest, wayNow, type Way } from "../../src/state/speed";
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
const stepIs = (app: App, step: "tunnel" | "pause" | "direct" | "resume", mark: string) => (): boolean => app.ui.get().compare?.steps[step] === mark;
const over = (app: App) => (): boolean => app.ui.get().compare?.state !== "running";
const WAY: Way = { way: "tunnel", mode: "DIRECT", exitId: "exit-fra", profileId: "prof-exit" };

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
  it("counts as one without a VPN during a pause", async () => {
    const { app } = await start("scene=PAUSED&speedserver=cloudflare");
    const test = measure(app);
    await pass(25_000);
    expect(await test).toEqual({ kind: "ok" });
    expect(app.agent.store.get().speed.data?.results).toMatchObject([{ way: "direct", mode: null, exitId: null, profileId: null }]);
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

describe("a service that somebody else uses too", () => {
  const busy = (demo: DemoAgent): number => demo.log.filter((l) => l.command === "speed.run").length;
  it("lets the comparison wait and go on", async () => {
    const { app, demo } = await start();
    demo.speed.someoneElse(2500);
    void compare(app);
    await pass(2000);
    expect(app.ui.get().compare?.steps.tunnel).toBe("running");
    await passUntil(over(app));
    expect(app.ui.get().compare).toMatchObject({ state: "done", why: null });
    expect(app.agent.store.get().speed.data?.results).toHaveLength(2);
  });
  it("ends the comparison when it does not become free, and touches nothing", async () => {
    const { app, demo } = await start();
    demo.speed.someoneElse(60_000);
    void compare(app);
    await passUntil(over(app), 10_000);
    expect(app.ui.get().compare).toMatchObject({ state: "stopped", why: { kind: "failed", error: { reasonCode: "BUSY" } } });
    expect(changes(demo)).not.toContain("connection.pause");
  });
  it("starts no test after somebody has stopped the comparison in the wait", async () => {
    const { app, demo } = await start();
    demo.speed.someoneElse(1500);
    void compare(app);
    await pass(300);
    expect(busy(demo)).toBe(1);
    stopComparison(app);
    await passUntil(over(app));
    expect(app.ui.get().compare).toMatchObject({ state: "stopped", why: { kind: "cancelled" } });
    await pass(5000);
    expect(busy(demo)).toBe(1);
    expect(app.agent.store.get().speed.data).toEqual({ running: null, results: [] });
  });
  it("does not keep the VPN paused for a test that nobody wants any more", async () => {
    const { app, demo } = await start();
    void compare(app);
    await passUntil(stepIs(app, "tunnel", "done"));
    demo.speed.someoneElse(4000);
    await passUntil(stepIs(app, "direct", "running"));
    await pass(300);
    stopComparison(app);
    await pass(4000);
    expect(over(app)()).toBe(true);
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
    // One with the VPN, and one that found the service busy.
    expect(busy(demo)).toBe(2);
    expect(app.ui.get().compare).toMatchObject({ why: { kind: "cancelled" } });
  });
  it("does not take the news of the other test for its own", async () => {
    const { app, demo } = await start();
    demo.speed.someoneElse(2000, true, "cancelled");
    await settle();
    expect(newestTest(app.agent.store.get())).toBeNull();
    await pass(3000);
    expect([newestTest(app.agent.store.get()), endedBadly(app.agent.store.get(), null)]).toEqual([null, null]);
  });
});

describe("a stop", () => {
  it("that comes before the answer to the start ends the test all the same", async () => {
    const { app, demo } = await start();
    const call = demo.call.bind(demo);
    demo.call = async (command, payload) => {
      const answer = await call(command, payload);
      if (command === "speed.run") await new Promise<void>((done) => clock.after(500, done));
      return answer;
    };
    // A service that looks for the test only after it has told of it.
    const cancel = demo.speed.cancel.bind(demo.speed);
    let told = 0;
    demo.speed.cancel = () => void (++told > 1 && cancel());
    void compare(app);
    await pass(200);
    stopComparison(app);
    await pass(2000);
    expect(over(app)()).toBe(true);
    expect(changes(demo)).toEqual(["speed.run", "speed.cancel", "speed.cancel"]);
    expect(app.agent.store.get().speed.data?.running).toBeNull();
  });
  it("is asked once more when the picture was old, and not again after another refusal", async () => {
    const { app, demo } = await start();
    void measure(app);
    await pass(1000);
    demo.elsewhere({}, true);
    await stopTest(app);
    expect(changes(demo)).toEqual(["speed.run", "speed.cancel", "speed.cancel"]);
    expect(app.agent.store.get().speed.data?.running).toBeNull();
    expect(app.actions.store.get().failures).toEqual({});

    void measure(app);
    await pass(1000);
    demo.setFailure("speed.cancel", "BUSY");
    await stopTest(app);
    expect(changes(demo).slice(3)).toEqual(["speed.run", "speed.cancel"]);
    expect(app.actions.store.get().failures["speed:cancel"]).toMatchObject({ reasonCode: "BUSY" });
  });
});

describe("the comparison", () => {
  it("measures, pauses, measures and resumes", async () => {
    const { app, demo } = await start();
    void compare(app);
    await passUntil(over(app));
    expect(app.ui.get().compare).toMatchObject({ state: "done", why: null });
    expect(steps(app)).toEqual(["done", "done", "done", "done"]);
    expect(changes(demo)).toEqual(["speed.run", "connection.pause", "speed.run", "connection.resume"]);
    // The shortest pause, so that the service brings the VPN back soon if nobody else does.
    expect(demo.log.find((l) => l.command === "connection.pause")?.payload).toEqual({ minutes: 5 });
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
    expect(app.agent.store.get().speed.data?.results.map((r) => r.way)).toEqual(["direct", "tunnel"]);
  });

  it("does not measure before the state says that the VPN is paused", async () => {
    const { app, demo } = await start();
    const call = demo.call.bind(demo);
    // The end of the work is told first and the new state a little later.
    demo.call = async (command, payload) => {
      if (command !== "connection.pause") return call(command, payload);
      clock.after(700, () => void call(command, payload));
      return { operationId: "op-early", operation: { operationId: "op-early", type: "pause", stage: "done", generation: 2, startedAt: "2026-12-29T10:00:30Z", result: "ok" } } as never;
    };
    void compare(app);
    await passUntil(over(app));
    expect(steps(app)).toEqual(["done", "done", "done", "done"]);
    expect(changes(demo)).toEqual(["speed.run", "connection.pause", "speed.run", "connection.resume"]);
  });

  it("has no active exit in the pause and keeps what was asked for, as the service does", async () => {
    const { app } = await start();
    void compare(app);
    await passUntil(stepIs(app, "direct", "running"));
    expect(app.agent.store.get().snapshot).toMatchObject({ state: "PAUSED", activeProfileId: null, activeExitId: null, requestedProfileId: WAY.profileId, requestedExitId: WAY.exitId });
    await passUntil(over(app));
    expect(app.agent.store.get().snapshot).toMatchObject({ pausedUntil: null, activeExitId: WAY.exitId });
  });

  it("touches nothing when the first test fails", async () => {
    const { app, demo } = await start("scene=EXIT_ACTIVE&speedserver=cloudflare&speedend=busy");
    void compare(app);
    await passUntil(over(app));
    expect(steps(app)).toEqual(["failed", "skipped", "skipped", "skipped"]);
    expect(app.ui.get().compare?.why).toMatchObject({ kind: "failed", error: { reasonCode: "SPEED_SERVER_BUSY" } });
    expect(changes(demo)).toEqual(["speed.run"]);
  });

  it("resumes when the test in the pause fails", async () => {
    const { app, demo } = await start();
    void compare(app);
    await passUntil(stepIs(app, "direct", "running"));
    demo.speed.end.how = "failed";
    await passUntil(over(app));
    expect(steps(app)).toEqual(["done", "done", "failed", "done"]);
    expect(app.ui.get().compare?.why).toMatchObject({ error: { reasonCode: "SPEED_SERVER_FAILED" } });
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
  });

  it("resumes when the person stops it in the pause", async () => {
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

  it("does not pause when the person stops it before", async () => {
    const { app, demo } = await start();
    void compare(app);
    await pass(3000);
    stopComparison(app);
    await passUntil(over(app));
    expect(app.ui.get().compare).toMatchObject({ state: "stopped", why: { kind: "cancelled" } });
    expect(changes(demo)).toEqual(["speed.run", "speed.cancel"]);
  });

  it("does not pause either when the first test was over before it could be stopped", async () => {
    const { app, demo } = await start("scene=EXIT_ACTIVE&speedserver=cloudflare&fail=speed.cancel:BUSY");
    void compare(app);
    await pass(3000);
    stopComparison(app);
    await passUntil(over(app));
    expect(app.ui.get().compare).toMatchObject({ steps: { tunnel: "done", pause: "skipped" }, why: { kind: "cancelled" } });
    expect(changes(demo)).not.toContain("connection.pause");
  });

  it("resumes without a second test when it is stopped while it pauses", async () => {
    const { app, demo } = await start();
    app.ui.subscribe(() => {
      const compared = app.ui.get().compare;
      if (compared?.steps.pause === "running" && !compared.stopping) stopComparison(app);
    });
    void compare(app);
    await passUntil(over(app));
    expect(steps(app)).toEqual(["done", "done", "skipped", "done"]);
    expect(changes(demo)).toEqual(["speed.run", "connection.pause", "connection.resume"]);
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
  });

  it("goes on being connected when it cannot pause", async () => {
    const { app, demo } = await start("scene=EXIT_ACTIVE&speedserver=cloudflare&fail=connection.pause:CONFLICT");
    void compare(app);
    await passUntil(over(app));
    expect(steps(app)).toEqual(["done", "failed", "skipped", "skipped"]);
    expect(app.ui.get().compare?.why).toMatchObject({ kind: "failed", error: { reasonCode: "CONFLICT" } });
    expect(changes(demo)).not.toContain("connection.resume");
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
  });

  describe("when the VPN does not resume", () => {
    const stuck = async (): Promise<{ app: App; demo: DemoAgent }> => {
      const both = await start("scene=EXIT_ACTIVE&speedserver=cloudflare&fail=connection.resume:BUSY");
      void compare(both.app);
      await passUntil(over(both.app));
      return both;
    };
    it("says so and stays in the pause", async () => {
      const { app } = await stuck();
      expect(steps(app)).toEqual(["done", "done", "done", "failed"]);
      expect(app.ui.get().compare).toMatchObject({ state: "stopped", why: { kind: "failed", error: { reasonCode: "BUSY" } } });
      expect(app.agent.store.get().snapshot?.state).toBe("PAUSED");
    });
    it("can be asked once more", async () => {
      const { app, demo } = await stuck();
      demo.setFailure("connection.resume", null);
      const again = resumeNow(app);
      await pass(5000);
      expect(await again).toEqual({ kind: "ok" });
      expect(wayNow(app.agent.store.get())).toEqual(WAY);
    });
    it("comes back by itself after five minutes, without a word of the window", async () => {
      const { app, demo } = await stuck();
      const before = changes(demo);
      await passUntil(() => wayNow(app.agent.store.get())?.way === "tunnel", 5 * 60_000);
      expect(wayNow(app.agent.store.get())).toEqual(WAY);
      expect(changes(demo)).toEqual(before);
    });
    it("is nothing that a new window knows of, and the pause ends without it", async () => {
      const { demo } = await stuck();
      const agent = createAgent(demo);
      agent.start();
      await settle();
      expect(agent.store.get().snapshot).toMatchObject({ state: "PAUSED", pausedUntil: expect.any(String) as string });
      expect(comparisonBlock(agent.store.get())).toBe("paused");
      await passUntil(() => wayNow(agent.store.get())?.way === "tunnel", 5 * 60_000);
    });
  });

  it("says that traffic is stopped when nobody answers after the pause, and follows the service back", async () => {
    const { app, demo } = await start("scene=EXIT_ACTIVE&speedserver=cloudflare&pauseend=away");
    void compare(app);
    await passUntil(over(app));
    expect(steps(app)).toEqual(["done", "done", "done", "failed"]);
    expect(app.ui.get().compare).toMatchObject({ state: "stopped", why: { kind: "failed", error: { reasonCode: "TUNNEL_LOST" } } });
    expect(app.agent.store.get().snapshot?.state).toBe("BLOCKED");
    demo.answerAgain();
    await passUntil(() => wayNow(app.agent.store.get())?.way === "tunnel");
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
  });

  it("goes through a gateway and back, although no exit has a name there", async () => {
    const { app, demo } = await start("scene=HOME_ACTIVE&speedserver=cloudflare&gateway=active");
    const before = wayNow(app.agent.store.get());
    expect(before).toMatchObject({ mode: "HOME_GATEWAY", exitId: null });
    void compare(app);
    await passUntil(over(app));
    expect(app.ui.get().compare).toMatchObject({ state: "done", why: null });
    expect(wayNow(app.agent.store.get())).toEqual(before);
    expect(app.agent.store.get().speed.data?.results.map((r) => [r.way, r.mode, r.exitId])).toEqual([["direct", null, null], ["tunnel", "HOME_GATEWAY", null]]);
    expect(changes(demo)).toEqual(["speed.run", "connection.pause", "speed.run", "connection.resume"]);
  });

  it("connects again where there is no pause to end", async () => {
    const { app, demo } = await start("scene=OFF&speedserver=cloudflare");
    const again = connectAgain(app, WAY);
    await pass(5000);
    expect(await again).toEqual({ kind: "ok" });
    expect(changes(demo)).toEqual(["connection.connect"]);
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
  });

  it("takes a pause that is over already for what was wished", async () => {
    const { app } = await start();
    expect(await resumeNow(app)).toEqual({ kind: "ok" });
    const off = await start("scene=OFF&speedserver=cloudflare");
    expect(await resumeNow(off.app)).toMatchObject({ kind: "failed", error: { reasonCode: "CONFLICT", safeParams: { reason: "NOT_PAUSED" } } });
  });

  it("asks for nothing when the pause ended in the middle of the test, for example after a sleep", async () => {
    const { app, demo } = await start();
    void compare(app);
    await passUntil(stepIs(app, "direct", "running"));
    await pass(3000);
    // What the service does when the time of the pause is over.
    (demo as unknown as { resume(): void }).resume();
    await passUntil(over(app));
    expect(steps(app)).toEqual(["done", "done", "failed", "done"]);
    expect(app.ui.get().compare?.why).toMatchObject({ kind: "failed", error: { reasonCode: "SPEED_WAY_CHANGED" } });
    expect(changes(demo)).not.toContain("connection.resume");
    expect(wayNow(app.agent.store.get())).toEqual(WAY);
  });

  it("leaves a connection alone that somebody else has changed meanwhile", async () => {
    for (const scene of ["HOME_ACTIVE", "OFF"] as const) {
      const { app, demo } = await start();
      void compare(app);
      await passUntil(stepIs(app, "direct", "running"));
      demo.show(scene);
      await passUntil(over(app));
      expect(app.ui.get().compare).toMatchObject({ state: "stopped", why: { kind: "changed" }, steps: { resume: "skipped" } });
      expect(changes(demo)).not.toContain("connection.resume");
      expect(app.agent.store.get().snapshot?.state).toBe(scene);
    }
  });

  it("comes back after a short loss of the service and still resumes", async () => {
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
    expect(changes(demo).filter((c) => c === "connection.pause")).toHaveLength(1);
  });

  it("is not offered where there is nothing to pause", async () => {
    const blocked = async (query: string): Promise<string | null> => comparisonBlock((await start(`speedserver=cloudflare&${query}`)).app.agent.store.get());
    expect(await blocked("scene=EXIT_ACTIVE")).toBeNull();
    expect(await blocked("scene=OFF")).toBe("off");
    expect(await blocked("scene=LOCAL_FILTERS")).toBe("off");
    expect(await blocked("scene=PAUSED")).toBe("paused");
    expect(await blocked("scene=CONNECTING")).toBe("moving");
    expect(await blocked("scene=BLOCKED")).toBe("unsure");
    expect(await blocked("scene=EXIT_ACTIVE&managed")).toBe("managed");
  });
  it("is not offered with a profile that cannot be paused, and does not start then", async () => {
    const { app, demo } = await start("scene=EXIT_ACTIVE&speedserver=cloudflare&managed");
    const only = (id: string, more: object): void => demo.elsewhere({ profiles: (all) => all.map((p) => ({ ...p, failureMode: "manual" as const, blockWithoutExitIp: false, preset: "none" as const, ...(p.profileId === id ? more : {}) })) });
    // The last two: a profile that is not in use, and an administrator who allows a pause.
    for (const [id, more, why] of [["prof-exit", { failureMode: "strict" }, "strict"], ["prof-exit", { preset: "combined" }, "strict"], ["prof-exit", { blockWithoutExitIp: true }, "strict"], ["managed", { failureMode: "strict" }, "managed"], ["managed", { blockWithoutExitIp: true }, "managed"], ["prof-home", { failureMode: "strict" }, null], ["managed", {}, null]] as const) {
      only(id, more);
      await settle();
      expect(comparisonBlock(app.agent.store.get()), `${id} ${JSON.stringify(more)}`).toBe(why);
    }
    only("prof-exit", { failureMode: "strict" });
    await settle();
    await compare(app);
    expect(app.ui.get().compare).toBeNull();
    expect(changes(demo)).toEqual([]);
    // The service would refuse it as well.
    await expect(demo.call("connection.pause", { minutes: 5 })).rejects.toMatchObject({ detail: { reasonCode: "CONFLICT", safeParams: { reason: "STRICT_CANNOT_PAUSE" } } });
  });
});
