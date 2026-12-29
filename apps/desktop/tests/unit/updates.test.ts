import { AgentError, type UpdateStatus } from "@cavevpn/contracts";
import { beforeEach, describe, expect, it } from "vitest";
import type { App } from "../../src/app";
import { apiError } from "../../src/bridge/errors";
import { demoPreferences, demoService, demoSnapshot, demoUpdates } from "../../src/demo/data";
import { Actions } from "../../src/state/actions";
import { createAgent } from "../../src/state/agent";
import { createStore } from "../../src/lib/store";
import type { UiState } from "../../src/state/ui";
import { askForUpdate, asksForTime, watchLaterInstall, withoutUpdates, wouldInterrupt } from "../../src/state/updates";
import { HandBridge, freezeTime, settle } from "./helpers";

let bridge: HandBridge;
let app: App;
let updates: UpdateStatus[];
beforeEach(async () => {
  freezeTime();
  bridge = new HandBridge();
  updates = demoUpdates("ready");
  bridge.answers["core.snapshot"] = () => demoSnapshot({ state: "EXIT_ACTIVE", sequence: 1 });
  bridge.answers["service.status"] = () => ({ service: demoService(), preferences: demoPreferences(), updates, rules: [] });
  bridge.answers["updates.install"] = () => ({ operationId: "o", operation: null as never });
  const agent = createAgent(bridge);
  app = { agent, actions: new Actions(agent), ui: createStore({ later: null } as unknown as UiState) };
  agent.start();
  await settle();
});
const installs = (): unknown[] => bridge.calls.filter((c) => c.command === "updates.install").map((c) => c.payload);
const line = (channel: string): UpdateStatus => app.agent.store.get().service.data!.updates.find((u) => u.channel === channel)!;

describe("an installation that waits", () => {
  it("starts only when the service confirms that everything is off, and once", async () => {
    const stop = watchLaterInstall(app);
    app.ui.set({ later: { channel: "service", version: "0.2.0" } });
    bridge.send(demoSnapshot({ state: "DISCONNECTING", sequence: 2 }));
    bridge.send(demoSnapshot({ state: "LOCAL_FILTERS", sequence: 3 }));
    await settle();
    expect(installs()).toEqual([]);
    bridge.send(demoSnapshot({ state: "OFF", sequence: 4 }));
    bridge.send(demoSnapshot({ state: "OFF", sequence: 5 }));
    await settle();
    expect(installs()).toEqual([{ channel: "service", version: "0.2.0", allowDisconnect: false }]);
    expect(app.ui.get().later).toBeNull();
    stop();
  });
  it("does not take a lost link for a disconnect", async () => {
    watchLaterInstall(app);
    app.ui.set({ later: { channel: "service", version: "0.2.0" } });
    bridge.setLink("unreachable");
    await settle();
    expect(installs()).toEqual([]);
    expect(app.ui.get().later).not.toBeNull();
  });
  it("installs nothing when the version is no longer the one the person agreed to", async () => {
    watchLaterInstall(app);
    app.ui.set({ later: { channel: "service", version: "0.1.9" } });
    bridge.send(demoSnapshot({ state: "OFF", sequence: 2 }));
    await settle();
    expect(installs()).toEqual([]);
  });
});

describe("a check for new versions", () => {
  it("keeps a result that came before the answer to the question", async () => {
    const atlas = { ...line("atlas"), state: "idle" as const };
    bridge.answers["updates.check"] = () => {
      bridge.emit("updates.changed", { ...atlas, state: "available", availableVersion: "5.2.0" }, app.agent.store.get().snapshot!.streamId);
      return { ...atlas, state: "checking" };
    };
    await askForUpdate(app, line("atlas"), "updates.check");
    expect(line("atlas").state).toBe("available");
  });
  it("shows that the work has begun when nothing newer is there", async () => {
    bridge.answers["updates.check"] = () => ({ ...line("atlas"), state: "checking" });
    await askForUpdate(app, line("atlas"), "updates.check");
    expect(line("atlas").state).toBe("checking");
  });
});

describe("what the service says about updates", () => {
  it("tells a question about the moment from another change that is running", () => {
    expect(asksForTime({ ...apiError("BUSY"), safeParams: { reason: "ACTIVE_CONNECTION" } })).toBe(true);
    expect(asksForTime(apiError("BUSY"))).toBe(false);
    expect(asksForTime(new AgentError(apiError("TIMEOUT")).detail)).toBe(false);
  });
  it("counts local filters as something that would stop", () => {
    const service = demoUpdates("ready")[1]!;
    expect(wouldInterrupt(service, demoSnapshot({ state: "LOCAL_FILTERS" }))).toBe(true);
    expect(wouldInterrupt(service, demoSnapshot({ state: "OFF" }))).toBe(false);
    expect(wouldInterrupt(demoUpdates("ready")[2]!, demoSnapshot({ state: "EXIT_ACTIVE" }))).toBe(false);
  });
  it("knows a build without a key", () => {
    expect(withoutUpdates(demoUpdates("nokey"))).toBe(true);
    expect(withoutUpdates(demoUpdates("system"))).toBe(false);
    expect(withoutUpdates([])).toBe(false);
  });
});
