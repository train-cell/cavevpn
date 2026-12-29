import type { Command, GatewayBinding, Profile, Snapshot } from "@cavevpn/contracts";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { currentPanel, perform, previewGateway, type App } from "../../src/app";
import { DemoAgent } from "../../src/demo/agent";
import { DEMO_START, type DemoClock } from "../../src/demo/clock";
import { SCENES, demoBinding, demoExits, demoProfiles } from "../../src/demo/data";
import { readOptions } from "../../src/demo/start";
import { createStore } from "../../src/lib/store";
import { Actions } from "../../src/state/actions";
import { createAgent, type Gateway } from "../../src/state/agent";
import { factsOf } from "../../src/state/facts";
import { panelOf, type Panel } from "../../src/state/panel";
import { gapOf, gapText } from "../../src/state/route";
import type { UiState } from "../../src/state/ui";
import { freezeTime, loaded, settle, stateWith } from "./helpers";

const home = demoProfiles().find((p) => p.profileId === "prof-home")!;
const behind: Profile = { ...home, profileId: "prof-behind", displayName: "Πύλη και έξοδος", routingMode: "GATEWAY_EXIT" };
const gateway = (binding: GatewayBinding | null) => ({ gateway: loaded<Gateway>({ binding, offer: null }) });
const panel = (snapshot: Snapshot, binding: GatewayBinding | null, more: { profile?: Profile; exitId?: string; place?: { id: string; exitIds: string[] } } = {}): Panel =>
  panelOf({ agent: stateWith(snapshot, { ...gateway(binding), profiles: loaded([...demoProfiles(), behind]) }), profile: more.profile ?? home, exitId: more.exitId ?? null, place: more.place ?? null, now: DEMO_START });

const GAPS = [
  [null, "none", "open-devices"],
  [demoBinding("pending"), "pending", "open-devices"],
  [demoBinding("revoked"), "ended", "open-devices"],
  [demoBinding("expired"), "ended", "open-devices"],
  [{ ...demoBinding("active"), gatewayId: "gw-2" }, "other", "open-profile"],
] as const;

describe("a profile that goes through the gateway", () => {
  it("connects without any exit once this computer has joined", () => {
    for (const profile of [home, behind]) {
      for (const exits of [demoExits(), []]) {
        const p = panelOf({ agent: stateWith(SCENES.OFF(), { ...gateway(demoBinding("active")), exits: loaded(exits) }), profile, exitId: null, now: DEMO_START });
        expect(p).toMatchObject({ kind: "ready", main: { action: "connect", enabled: true }, chosen: null, gateway: { label: "Σπίτι", gap: null } });
      }
    }
  });
  it("does not offer to connect without the gateway, and leads to where that is put right", () => {
    for (const [binding, gap, action] of GAPS) {
      expect(gapOf(home, loaded<Gateway>({ binding, offer: null }))).toBe(gap);
      const p = panel(SCENES.OFF(), binding);
      expect([p.kind, p.main, p.gateway?.gap]).toEqual(["gateway", { action, enabled: true }, gap]);
      // The same while another connection runs.
      const change = panel(SCENES.EXIT_ACTIVE(), binding);
      expect([change.kind, change.main, change.others]).toEqual(["change", { action, enabled: true }, ["clear-selection"]]);
      for (const lang of ["el", "en"] as const) expect(gapText(gap, lang).next).not.toBe("");
    }
  });
  it("waits while the service has not said anything about the gateway", () => {
    const unread = { gateway: loaded<Gateway>(null) };
    const p = panelOf({ agent: stateWith(SCENES.OFF(), unread), profile: home, exitId: null, now: DEMO_START });
    expect([p.kind, p.main, p.gateway]).toEqual(["ready", { action: "connect", enabled: false }, { label: null, gap: "unread" }]);
  });
  it("takes no exit that was picked, and says so instead of asking for it", () => {
    for (const [snapshot, profile] of [[SCENES.OFF(), home], [SCENES.OFF(), behind], [SCENES.HOME_ACTIVE(), home], [SCENES.EXIT_ACTIVE(), home]] as const) {
      const p = panel(snapshot, demoBinding("active"), { profile, exitId: "exit-fra" });
      expect([p.main.enabled, p.mismatches, p.chosen?.exitId]).toEqual([false, ["takes-no-exit"], "exit-fra"]);
    }
    // Looking at a country asks for nothing.
    expect(panel(SCENES.OFF(), demoBinding("active"), { place: { id: "country-de", exitIds: ["exit-fra"] } })).toMatchObject({ main: { action: "connect", enabled: true }, place: null });
  });
  it("is named by its gateway while it carries traffic, and has no exit", () => {
    const p = panel(SCENES.HOME_ACTIVE(), demoBinding("active"));
    expect([p.kind, p.active, p.through, p.main.action]).toEqual(["active", null, "Σπίτι", "disconnect"]);
    expect(panel(SCENES.EXIT_ACTIVE(), demoBinding("active"), { profile: demoProfiles()[0]! }).through).toBe("Φρανκφούρτη 1");
    expect(panel({ ...SCENES.CONNECTING(), requestedProfileId: "prof-home", requestedExitId: null }, demoBinding("active")).towards).toBe("Σπίτι");
  });
  it("is never called an exit without a name", () => {
    const fact = (snapshot: Snapshot, id: string) => factsOf({ link: "ready", snapshot }, null, DEMO_START, "en").find((f) => f.id === id)?.value;
    const exit: Snapshot = { ...SCENES.EXIT_ACTIVE(), desired: "GATEWAY_EXIT", activeProfileId: "prof-behind", activeExitId: null, requestedExitId: null };
    expect([fact(SCENES.HOME_ACTIVE(), "exit"), fact(SCENES.HOME_ACTIVE(), "ipv6")]).toEqual(["Home IP", "Through the gateway"]);
    expect([fact(exit, "exit"), fact(exit, "ipv6")]).toEqual(["The one the gateway sets", "Through the exit"]);
    // Limited protection says where traffic leaves too, and that is not home when there is an exit behind the gateway.
    expect(fact({ ...exit, state: "DEGRADED" }, "exit")).toBe("The one the gateway sets");
    expect(fact({ ...SCENES.HOME_ACTIVE(), state: "DEGRADED" }, "exit")).toBe("Home IP");
    expect(fact({ ...exit, checks: { ...exit.checks, egressV6: "unsupported" } }, "ipv6")).toBe("Not offered by the gateway");
  });
});

describe("what the window asks for", () => {
  let clock: DemoClock;
  beforeEach(() => {
    clock = freezeTime();
    vi.stubGlobal("window", { location: { hash: "" }, history: { replaceState: () => undefined } });
  });
  /** The window without its picture, on the service of the demo. */
  async function start(query: string): Promise<{ app: App; demo: DemoAgent; sent: () => unknown[] }> {
    const demo = new DemoAgent(clock, readOptions(new URLSearchParams(query)));
    demo.elsewhere({ profiles: (all) => [...all, behind] });
    const agent = createAgent(demo);
    agent.start();
    await settle();
    const ui = createStore({ view: "map", profileId: null, exitId: null, placeId: null, focus: null, recents: [] } as unknown as UiState);
    const isChange = (command: Command): boolean => command.startsWith("connection.");
    return { app: { agent, ui, actions: new Actions(agent) }, demo, sent: () => demo.log.filter((l) => isChange(l.command)).map((l) => [l.command, l.payload]) };
  }
  const pass = async (): Promise<void> => {
    for (let i = 0; i < 30; i++) {
      clock.advance(100);
      await settle();
    }
  };
  const main = (app: App) => perform(app, currentPanel(app).main.action);

  it("connects through the gateway, and the service has nothing against it", async () => {
    for (const [profile, state] of [[home, "HOME_ACTIVE"], [behind, "EXIT_ACTIVE"]] as const) {
      const { app, sent } = await start("gateway=active");
      app.ui.set({ profileId: profile.profileId });
      expect(await main(app)).toMatchObject({ ok: true });
      await pass();
      expect(sent()).toEqual([["connection.connect", { profileId: profile.profileId, exitId: null }]]);
      expect(app.agent.store.get().snapshot).toMatchObject({ state, desired: profile.routingMode, activeProfileId: profile.profileId, activeExitId: null });
    }
  });
  it("changes to it and back while connected", async () => {
    const { app, sent } = await start("scene=EXIT_ACTIVE&gateway=active");
    app.ui.set({ profileId: "prof-home" });
    expect(await main(app)).toMatchObject({ ok: true });
    await pass();
    app.ui.set({ profileId: "prof-exit" });
    expect(await main(app)).toMatchObject({ ok: true });
    await pass();
    expect(sent()).toEqual([
      ["connection.connect", { profileId: "prof-home", exitId: null }],
      ["connection.switch", { profileId: "prof-exit", exitId: "exit-fra" }],
    ]);
  });
  it("tries again without the exit that another profile would use", async () => {
    const { app, demo, sent } = await start("gateway=active");
    demo.push({ ...SCENES.BLOCKED(), requestedProfileId: "prof-home", activeProfileId: null, requestedExitId: null, desired: "HOME_GATEWAY" });
    app.ui.set({ profileId: "prof-exit" });
    expect(await perform(app, "retry")).toMatchObject({ ok: true });
    expect(sent()).toEqual([["connection.connect", { profileId: "prof-home", exitId: null }]]);
  });
  it("sends nothing for an exit that the profile does not take", async () => {
    const { app, sent } = await start("scene=HOME_ACTIVE");
    app.ui.set({ exitId: "exit-fra" });
    for (const action of ["switch", "apply-profile", "connect"] as const) expect(await perform(app, action)).toMatchObject({ ok: false });
    expect(sent()).toEqual([]);
  });
  it("knows about the gateway from the start, and again after every change of it", async () => {
    const { app, demo } = await start("gateway=pending");
    expect(gapOf(home, app.agent.store.get().gateway)).toBe("pending");
    demo.show("HOME_ACTIVE");
    await settle();
    expect(gapOf(home, app.agent.store.get().gateway)).toBeNull();
  });
  it("cannot join twice, nor leave the gateway that the connection goes through, as the service has it", async () => {
    const { demo } = await start("scene=HOME_ACTIVE&gateway=active");
    const refused = (reason: string) => expect.objectContaining({ detail: expect.objectContaining({ reasonCode: "CONFLICT", safeParams: { reason } }) });
    await expect(demo.call("gateway.enroll", { invite: "x", label: "Σπίτι", deviceName: "x" } as never)).rejects.toEqual(refused("GATEWAY_JOINED"));
    await expect(demo.call("gateway.leave", { gatewayId: "gw-1" } as never)).rejects.toEqual(refused("GATEWAY_IN_USE"));
    demo.show("OFF");
    await demo.call("gateway.leave", { gatewayId: "gw-1" } as never);
    await expect(demo.call("gateway.leave", { gatewayId: "gw-1" } as never)).rejects.toMatchObject({ detail: { reasonCode: "NOT_FOUND" } });
  });
  it("turns the row of the gateway into a profile, or opens the page where something is missing", async () => {
    const { app } = await start("gateway=active");
    app.ui.set({ exitId: "exit-fra", placeId: "city-de-frankfurt" });
    previewGateway(app, demoBinding("active"));
    expect(app.ui.get()).toMatchObject({ view: "map", profileId: "prof-home", exitId: null, placeId: null });
    previewGateway(app, demoBinding("pending"));
    expect(app.ui.get().view).toBe("devices");
    previewGateway(app, { ...demoBinding("active"), gatewayId: "gw-2" });
    expect(app.ui.get().view).toBe("devices");
  });
});
