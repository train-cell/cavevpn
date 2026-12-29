import { describe, expect, it } from "vitest";
import type { Capabilities, Exit, Profile, Snapshot } from "@cavevpn/contracts";
import { STATE_LABELS } from "@cavevpn/ui";
import { DEMO_START } from "../../src/demo/clock";
import { SCENES, at, demoBinding, demoCapabilities, demoExits, demoProfiles } from "../../src/demo/data";
import { strictLacks } from "../../src/state/abilities";
import type { Gateway } from "../../src/state/agent";
import { factsOf } from "../../src/state/facts";
import { panelOf, type Panel } from "../../src/state/panel";
import { statusOf } from "../../src/state/status";
import { carryingExit, defaultProfile, neverAnswered } from "../../src/state/connection";
import { knownService, loaded, stateWith } from "./helpers";

const profile = (id: string) => demoProfiles().find((p) => p.profileId === id)!;
const panel = (snapshot: Snapshot | null, more: { profileId?: string; exitId?: string | null; exits?: Exit[]; link?: "connecting" | "unreachable" } = {}): Panel =>
  panelOf({
    agent: stateWith(snapshot, { ...(more.exits ? { exits: loaded(more.exits) } : {}), ...(more.link ? { link: more.link } : {}) }),
    profile: profile(more.profileId ?? "prof-exit"),
    exitId: more.exitId ?? null,
    now: DEMO_START,
  });

describe("strict protection", () => {
  const mac = { capabilities: loaded(demoCapabilities("macos-arm64")) };
  const on = (snapshot: Snapshot, id: string, more: Parameters<typeof stateWith>[1] = mac): Panel => panelOf({ agent: stateWith(snapshot, more), profile: profile(id), exitId: null, now: DEMO_START });

  it("does not start where the computer cannot keep it, and says what is missing", () => {
    for (const id of ["prof-movie", "prof-combined"]) {
      const p = on(SCENES.OFF(), id);
      expect([p.main, p.lacks], id).toEqual([{ action: "connect", enabled: false }, ["guard-before-network"]]);
    }
    const change = on(SCENES.EXIT_ACTIVE(), "prof-movie");
    expect([change.main, change.others]).toEqual([{ action: "apply-profile", enabled: false }, ["clear-selection"]]);
  });
  it("is asked only of a profile that wants it", () => {
    expect(on(SCENES.OFF(), "prof-exit").main).toEqual({ action: "connect", enabled: true });
    expect(on(SCENES.OFF(), "prof-local").main).toEqual({ action: "enable-filters", enabled: true });
    expect(on(SCENES.OFF(), "prof-movie", {}).main).toEqual({ action: "connect", enabled: true });
  });
  it("is left to the service while nobody knows, and is never taken for a yes", () => {
    expect(on(SCENES.OFF(), "prof-movie", { capabilities: loaded<Capabilities>(null) }).main.enabled).toBe(true);
    expect(strictLacks(null)).toBeNull();
    expect(strictLacks({ ...demoCapabilities(), items: [] })).toBeNull();
    expect(strictLacks(demoCapabilities())).toEqual([]);
    const silent = demoCapabilities("macos-arm64").items.map((item) => ({ ...item, requirements: [] }));
    expect(strictLacks({ ...demoCapabilities(), items: silent })).toEqual(["strict-killswitch"]);
  });
});

describe("the way out", () => {
  it("is open while the service looks what is left after a restart", () => {
    const p = panel(SCENES.restart());
    expect([p.main, p.others, p.strict]).toEqual([{ action: "disconnect", enabled: true }, ["recovery"], true]);
    expect(panel({ ...SCENES.restart(), operation: null }).main).toEqual({ action: "disconnect", enabled: true });
    expect(panel(SCENES.RECOVERING()).strict).toBe(false);
  });
  it("is open while the service checks again by itself", () => {
    expect(panel(SCENES.recheck()).main).toEqual({ action: "disconnect", enabled: true });
  });
  it("waits for the network that is being put back", () => {
    const restoring = { ...SCENES.RECOVERING(), operation: { ...SCENES.CONNECTING().operation!, type: "recovery-restore" as const } };
    expect(panel(restoring).main).toEqual({ action: "wait", enabled: false });
  });
});

describe("a check that passed with a note", () => {
  const facts = (snapshot: Snapshot) => Object.fromEntries(factsOf({ link: "ready", snapshot }, demoExits()[0]!, DEMO_START, "en").map((f) => [f.id, [f.tone, f.value]]));
  const noted = (...checks: string[]): Snapshot => ({ ...SCENES.EXIT_ACTIVE(), evidence: SCENES.EXIT_ACTIVE().evidence.map((e) => (checks.includes(e.check) ? { ...e, reasonCode: "FAMILY_NOT_ANSWERED" } : e)) });

  it("is green only without the note", () => {
    expect(facts(SCENES.EXIT_ACTIVE())["ipv6"]).toEqual(["ok", "Through the exit"]);
    expect(facts(SCENES.quiet())["ipv6"]).toEqual(["neutral", "Inside the tunnel, no answer yet"]);
    for (const [check, id] of [["dns", "dns"], ["block", "block"]] as const) expect(facts(noted(check))[id]?.[0], check).toBe("neutral");
  });
  it("leaves the state as it is, because nothing leaks", () => {
    expect(statusOf({ link: "ready", snapshot: SCENES.quiet() }, DEMO_START, "en")).toEqual(statusOf({ link: "ready", snapshot: SCENES.EXIT_ACTIVE() }, DEMO_START, "en"));
  });
  it("shows the exit as proven when one family answered, and not when none did", () => {
    expect(facts(noted("egressV6"))["exit"]?.[0]).toBe("ok");
    expect(facts(noted("egressV4"))["exit"]?.[0]).toBe("ok");
    expect(facts(noted("egressV4", "egressV6"))["exit"]?.[0]).toBe("neutral");
    const onlyV4 = noted("egressV4");
    expect(facts({ ...onlyV4, checks: { ...onlyV4.checks, egressV6: "unsupported" } })["exit"]?.[0]).toBe("neutral");
  });
});

describe("a guard that was removed", () => {
  it("never looks like protection, although it is back", () => {
    const snapshot = SCENES.tampered();
    const facts = factsOf({ link: "ready", snapshot }, null, DEMO_START, "en");
    expect(facts.map((f) => f.tone)).not.toContain("ok");
    expect(facts.find((f) => f.id === "block")?.tone).toBe("error");
    expect(statusOf({ link: "ready", snapshot }, DEMO_START, "en")).toMatchObject({ tone: "error", title: STATE_LABELS.en.ERROR });
    expect(panel(snapshot)).toMatchObject({ kind: "unsure", active: null });
  });
});

describe("a connection that is not whole", () => {
  it("cannot be paused while the service looks for the exit, also when its profile still counts as active", () => {
    const p = panel(SCENES.gone());
    expect([p.kind, p.main.action, p.activeProfile?.profileId, p.canPause]).toEqual(["active", "disconnect", "prof-exit", false]);
    // Limited in another way it still carries the traffic, and the service lets it pause.
    expect(panel(SCENES.DEGRADED()).canPause).toBe(true);
  });
  it("is not called unprotected when only the proof is missing that nothing goes beside it", () => {
    const [exit, , , block] = factsOf(stateWith(SCENES.unproven()), demoExits()[0]!, DEMO_START, "en");
    expect([exit, block]).toMatchObject([{ value: "Φρανκφούρτη 1", tone: "warn" }, { tone: "unknown" }]);
    const beside = "The tunnel works. It is not proven that nothing leaves beside it.";
    expect(statusOf(stateWith(SCENES.unproven()), DEMO_START, "en")).toMatchObject({ tone: "warn", title: "Limited protection", detail: beside });
    // It carries the traffic, so it can be ended and paused like any other.
    expect(panel(SCENES.unproven())).toMatchObject({ kind: "active", main: { action: "disconnect", enabled: true }, canPause: true });
    // A strict profile cannot go on like this. The words stay, and the state is the one of the service.
    const strict = { ...SCENES.unproven(), state: "ERROR" as const };
    expect(statusOf(stateWith(strict), DEMO_START, "en")).toMatchObject({ tone: "warn", title: "Protection not confirmed", detail: beside });
    expect(panel(strict)).toMatchObject({ kind: "unsure", main: { action: "retry", enabled: true }, canPause: false });
    // A guard that does not hold, a wrong address and a tunnel that is gone are no question of proof.
    for (const worse of [SCENES.ERROR(), { ...strict, reasonCode: "EXIT_MISMATCH" }, { ...strict, checks: { ...strict.checks, block: "fail" as const } }])
      expect(statusOf(stateWith(worse), DEMO_START, "en")).toMatchObject({ tone: "error", detail: "Traffic from this computer may leave without protection." });
  });
});

describe("a profile that asks for a check of the public IP", () => {
  const strict = { ...profile("prof-exit"), blockWithoutExitIp: true };
  const at = (snapshot: Snapshot, more: Parameters<typeof stateWith>[1] = {}): Panel => panelOf({ agent: stateWith(snapshot, more), profile: strict, exitId: null, now: DEMO_START });
  const unseen = loaded(demoExits().map((exit) => ({ ...exit, exitIpStatus: "not-configured" as const })));

  it("needs an exit whose address is confirmed, and nobody can go on without that", () => {
    const p = at(SCENES.OFF(), { exits: unseen });
    expect([p.chosen?.exitId, p.mismatches, p.main, p.others]).toEqual(["exit-fra", ["no-expected-ip"], { action: "connect", enabled: false }, []]);
    expect(at(SCENES.OFF()).main).toEqual({ action: "connect", enabled: true });
  });
  it("needs a service that says the address", () => {
    const p = at(SCENES.OFF(), { service: loaded(knownService({ exitIpVerifierUrl: null })) });
    expect([p.lacks, p.main.enabled]).toEqual([["exit-ip-verifier"], false]);
    // Unknown is no reason to stop anybody. The real service refuses by itself.
    expect(at(SCENES.OFF(), { service: { data: null, error: null, loading: true, at: null } }).main.enabled).toBe(true);
  });
  it("offers a connection without the check only after that service did not answer", () => {
    const after = (reasonCode: string): Panel => at({ ...SCENES.OFF(), operation: { ...SCENES.silent().operation!, reasonCode } });
    expect(after("VERIFIER_UNREACHABLE").others).toEqual(["connect-unverified"]);
    expect(after("EXIT_MISMATCH").others).toEqual([]);
  });
  it("needs that service behind the gateway too, where only the gateway knows the exit", () => {
    const behind: Profile = { ...profile("prof-home"), routingMode: "GATEWAY_EXIT", blockWithoutExitIp: true };
    const through = (snapshot: Snapshot, exitIpVerifierUrl: string | null): Panel =>
      panelOf({ agent: stateWith(snapshot, { service: loaded(knownService({ exitIpVerifierUrl })) }), profile: behind, exitId: null, now: DEMO_START });
    expect([through(SCENES.OFF(), null).lacks, through(SCENES.OFF(), null).main.enabled]).toEqual([["exit-ip-verifier"], false]);
    const p = through({ ...SCENES.OFF(), operation: { ...SCENES.silent().operation!, reasonCode: "VERIFIER_UNREACHABLE" } }, "https://ip.example.org/");
    expect([p.main, p.others]).toEqual([{ action: "connect", enabled: true }, ["connect-unverified"]]);
  });
});

describe("the connection panel", () => {
  it("names the only exit there is, with what it lacks", () => {
    const only = { ...demoExits()[0]!, exitId: "exit-new", providesDns: false, rank: null };
    const p = panel(SCENES.OFF(), { exits: [only], profileId: "prof-movie" });
    expect([p.kind, p.chosen?.exitId, p.mismatches, p.main.enabled]).toEqual(["ready", "exit-new", ["no-dns"], false]);
  });
  it("offers to add an exit, and the filters apart from it, when there is no exit", () => {
    const p = panel(SCENES.OFF(), { exits: [] });
    expect([p.kind, p.main.action, p.others]).toEqual(["empty", "add-exit", ["enable-filters"]]);
    // Without a profile for them the button would lead nowhere.
    const vpn = profile("prof-exit");
    const agent = stateWith(SCENES.OFF(), { exits: loaded([]), profiles: loaded([vpn]) });
    expect(panelOf({ agent, profile: vpn, exitId: null, now: DEMO_START }).others).toEqual([]);
  });
  it("names the filters and never says connect for them", () => {
    expect(panel(SCENES.OFF(), { profileId: "prof-local" }).main.action).toBe("enable-filters");
    expect(panel(SCENES.LOCAL_FILTERS(), { profileId: "prof-local" }).main.action).toBe("disable-filters");
  });
  it("connects to the exit of the profile with one press", () => {
    const p = panel(SCENES.OFF());
    expect([p.main.action, p.main.enabled, p.chosen?.exitId]).toEqual(["connect", true, "exit-fra"]);
  });
  it("does not guess an exit when several fit and none is preferred or ranked", () => {
    const exits = demoExits().map((e) => ({ ...e, rank: null }));
    const p = panelOf({ agent: stateWith(SCENES.OFF(), { exits: loaded(exits) }), profile: { ...profile("prof-exit"), preferredExitId: null }, exitId: null, now: DEMO_START });
    expect([p.kind, p.main.action, p.chosen]).toEqual(["choose", "choose-exit", null]);
  });
  it("says why the preferred exit cannot be used instead of taking the best one of another country", () => {
    const exits = demoExits().map((e) => (e.exitId === "exit-ams" ? { ...e, enabled: false } : e));
    const p = panelOf({ agent: stateWith(SCENES.OFF(), { exits: loaded(exits) }), profile: profile("prof-movie"), exitId: null, now: DEMO_START });
    expect([p.chosen?.exitId, p.mismatches, p.main]).toEqual(["exit-ams", ["disabled"], { action: "connect", enabled: false }]);
  });
  it("stays inside the place that was picked", () => {
    const inside = (id: string, exitIds: string[], snapshot = SCENES.OFF()) => panelOf({ agent: stateWith(snapshot), profile: profile("prof-exit"), exitId: null, place: { id, exitIds }, now: DEMO_START });
    expect(inside("country-se", ["exit-sto"]).chosen?.exitId).toBe("exit-sto");
    // Several fit and the service has ranked them.
    expect(inside("country-xx", ["exit-sto", "exit-ams"]).chosen?.exitId).toBe("exit-ams");
    const none = inside("country-pt", []);
    expect([none.kind, none.main.action, none.chosen, none.place]).toEqual(["choose", "choose-exit", null, { id: "country-pt", exits: 0, missing: [] }]);
    const unfit = inside("country-xx", ["exit-nyc-2", "exit-syd"]);
    expect([unfit.main.action, unfit.chosen, unfit.place?.missing]).toEqual(["choose-exit", null, ["no-dns", "disabled"]]);
    // Looking at a country while connected asks for nothing.
    expect(inside("country-se", ["exit-sto"], SCENES.EXIT_ACTIVE()).main.action).toBe("disconnect");
    // An attempt that failed elsewhere does not pull the choice out of the place.
    expect(inside("country-se", ["exit-sto"], SCENES.silent()).chosen?.exitId).toBe("exit-sto");
  });
  it("names an exit that is gone, and puts nothing in its place", () => {
    const p = panel(SCENES.OFF(), { exitId: "exit-old" });
    expect([p.gone, p.chosen, p.main.action]).toEqual([true, null, "choose-exit"]);
  });
  it("does not call an unread list empty", () => {
    const p = panelOf({ agent: stateWith(SCENES.OFF(), { exits: loaded<Exit[]>(null) }), profile: profile("prof-exit"), exitId: null, now: DEMO_START });
    expect([p.kind, p.main]).toEqual(["ready", { action: "connect", enabled: false }]);
  });
  it("speaks about an exit first when the person has not chosen anything", () => {
    const state = { profiles: loaded(demoProfiles()), exits: loaded<Exit[]>([]), gateway: loaded<Gateway>({ binding: null, offer: null }), snapshot: SCENES.OFF() };
    expect(defaultProfile(state, null, DEMO_START)?.profileId).toBe("prof-exit");
    expect(defaultProfile(state, "prof-local", DEMO_START)?.profileId).toBe("prof-local");
    // A gateway that this computer has joined works without any exit.
    expect(defaultProfile({ ...state, gateway: loaded<Gateway>({ binding: demoBinding("active"), offer: null }) }, null, DEMO_START)?.profileId).toBe("prof-home");
  });
  describe("after an exit was used while the app runs", () => {
    const free: Profile = { ...profile("prof-exit"), preferredExitId: null };
    const unranked = () => demoExits().map((e) => ({ ...e, rank: null }));
    const next = (exitId: string, more: { picked?: boolean; profile?: Profile; exits?: Exit[]; place?: { id: string; exitIds: string[] }; pick?: string } = {}) =>
      panelOf({ agent: stateWith(SCENES.OFF(), { exits: loaded(more.exits ?? unranked()), last: { exitId, picked: more.picked ?? false } }), profile: more.profile ?? free, exitId: more.pick ?? null, place: more.place ?? null, now: DEMO_START });

    it("goes on with it when the profile prefers none", () => {
      const p = next("exit-sto");
      expect([p.kind, p.main, p.chosen?.exitId]).toEqual(["ready", { action: "connect", enabled: true }, "exit-sto"]);
      // The best one of the moment does not take its place.
      expect(next("exit-sto", { exits: demoExits() }).chosen?.exitId).toBe("exit-sto");
    });
    it("gives way to what the person picks now", () => {
      expect(next("exit-sto", { picked: true, pick: "exit-ams" }).chosen?.exitId).toBe("exit-ams");
      expect(next("exit-sto", { picked: true, place: { id: "country-nl", exitIds: ["exit-ams"] } }).chosen?.exitId).toBe("exit-ams");
      expect(next("exit-sto", { place: { id: "country-xx", exitIds: ["exit-ams", "exit-sto"] }, exits: demoExits() }).chosen?.exitId).toBe("exit-sto");
    });
    it("comes before the preferred exit of a profile only when the person picked it", () => {
      expect(next("exit-sto", { picked: true, profile: profile("prof-exit") }).chosen?.exitId).toBe("exit-sto");
      expect(next("exit-sto", { profile: profile("prof-exit") }).chosen?.exitId).toBe("exit-fra");
    });
    it("is not taken where the profile does not allow it", () => {
      const only = { ...free, allowedExitIds: ["exit-fra", "exit-ams"] };
      expect(next("exit-sto", { picked: true, profile: only })).toMatchObject({ kind: "choose", chosen: null, main: { action: "choose-exit" } });
      expect(next("exit-sto", { picked: true, profile: { ...profile("prof-exit"), allowedExitIds: only.allowedExitIds } }).chosen?.exitId).toBe("exit-fra");
      expect(next("exit-fra", { picked: true, profile: profile("prof-home") }).chosen).toBeNull();
    });
    it("leaves the choice open when it is gone, and says why when it is off", () => {
      expect(next("exit-sto", { picked: true, exits: unranked().filter((e) => e.exitId !== "exit-sto") })).toMatchObject({ kind: "choose", chosen: null, gone: false });
      const off = next("exit-sto", { exits: unranked().map((e) => (e.exitId === "exit-sto" ? { ...e, enabled: false } : e)) });
      expect([off.chosen?.exitId, off.mismatches, off.main.enabled]).toEqual(["exit-sto", ["disabled"], false]);
    });
  });
  it("tries the same exit again after a failed attempt", () => {
    expect(panel(SCENES.silent()).chosen?.exitId).toBe("exit-new");
    expect(panel(SCENES.silent(), { exitId: "exit-sto" }).chosen?.exitId).toBe("exit-sto");
  });
  it("says that the system asks for permission, and lets the person cancel", () => {
    const p = panel(SCENES.permission());
    expect([p.kind, p.main.action, p.main.enabled]).toEqual(["permission", "cancel", true]);
  });
  it("shows a running change as moving, without an active exit", () => {
    for (const scene of ["CONNECTING", "CHECKING"] as const) {
      const p = panel(SCENES[scene]());
      expect([p.kind, p.main.action, p.active]).toEqual(["moving", "cancel", null]);
    }
  });
  it("does not offer to cancel a disconnect", () => {
    expect(panel(SCENES.DISCONNECTING()).main).toEqual({ action: "wait", enabled: false });
  });
  it("keeps the active exit and the selected one apart", () => {
    const p = panel(SCENES.EXIT_ACTIVE(), { exitId: "exit-sto" });
    expect([p.kind, p.active?.exitId, p.chosen?.exitId, p.main.action, p.others]).toEqual(["change", "exit-fra", "exit-sto", "switch", ["clear-selection"]]);
    expect(p.canPause).toBe(false);
  });
  it("stops a change to an exit that does not fit and says why", () => {
    const p = panel(SCENES.EXIT_ACTIVE(), { exitId: "exit-nyc-2" });
    expect([p.main.enabled, p.mismatches]).toEqual([false, ["no-dns"]]);
  });
  it("offers a retry and recovery while blocked, never a silent way out", () => {
    const p = panel(SCENES.BLOCKED());
    expect([p.kind, p.main.action, p.others, p.active]).toEqual(["blocked", "retry", ["recovery", "disconnect"], null]);
  });
  it("keeps a confirmed block and an unknown state apart", () => {
    expect(panel(SCENES.ERROR()).kind).toBe("unsure");
  });
  it("offers a pause only for a profile that allows traffic without the VPN", () => {
    expect(panel(SCENES.EXIT_ACTIVE()).canPause).toBe(true);
    for (const id of ["prof-movie", "prof-combined"]) expect(panel({ ...SCENES.EXIT_ACTIVE(), activeProfileId: id }, { profileId: id }).canPause).toBe(false);
    // Nothing may leave without an address that was confirmed, and in a pause there is none.
    const careful = demoProfiles().map((p) => ({ ...p, blockWithoutExitIp: true }));
    expect(panelOf({ agent: stateWith(SCENES.EXIT_ACTIVE(), { profiles: loaded(careful) }), profile: careful[0]!, exitId: null, now: DEMO_START }).canPause).toBe(false);
  });
  it("has no active exit while paused", () => {
    expect(panel(SCENES.PAUSED()).active).toBeNull();
    expect(carryingExit({ link: "ready", snapshot: SCENES.PAUSED() })).toBeNull();
  });
  it("offers nothing that changes the network without the agent", () => {
    expect(panel(SCENES.EXIT_ACTIVE(), { link: "connecting" }).main).toEqual({ action: "wait", enabled: false });
    expect(panel(null, { link: "unreachable" }).main.action).toBe("retry-link");
  });
  it("tells an own server that never answered from one that is only down now", () => {
    const exits = demoExits();
    expect(neverAnswered(exits.find((e) => e.exitId === "exit-new")!)).toBe(true);
    expect(neverAnswered({ ...exits[0]!, health: "down" })).toBe(false);
    expect(neverAnswered(exits.find((e) => e.exitId === "exit-tyo")!)).toBe(false);
  });
});

describe("the status line", () => {
  const GREEN = ["HOME_ACTIVE", "EXIT_ACTIVE"];
  it("uses the exact words of each state and the protected look for two of them only", () => {
    for (const state of Object.keys(STATE_LABELS.el) as Snapshot["state"][]) {
      for (const lang of ["el", "en"] as const) {
        const status = statusOf({ link: "ready", snapshot: SCENES[state]() }, DEMO_START, lang);
        expect(status.title.replace(/\d\d:\d\d/, "{time}")).toBe(STATE_LABELS[lang][state]);
        expect(status.tone === "ok").toBe(GREEN.includes(state));
      }
    }
  });
  it("shows nothing as protected for a state that is only the last known one", () => {
    const old = SCENES.EXIT_ACTIVE();
    const cases = [
      { link: "ready", snapshot: SCENES["last-known"]() },
      { link: "connecting", snapshot: SCENES["last-known"]() },
      { link: "unreachable", snapshot: old },
      { link: "incompatible", snapshot: old },
      { link: "denied", snapshot: old },
    ] as const;
    for (const state of cases) {
      for (const lang of ["el", "en"] as const) {
        const status = statusOf(state, DEMO_START, lang);
        expect(status.confirmed).toBe(false);
        expect(status.tone).toBe("unknown");
        expect(status.title).not.toBe(STATE_LABELS[lang].EXIT_ACTIVE);
        expect(factsOf(state, demoExits()[0]!, DEMO_START, lang).map((f) => f.tone)).toEqual(["unknown", "unknown", "unknown", "unknown"]);
      }
      expect(carryingExit(state)).toBeNull();
    }
  });
  it("stops being green when a proof runs out and no event comes", () => {
    const state = { link: "ready", snapshot: SCENES.EXIT_ACTIVE() } as const;
    const later = Date.parse(at(200));
    expect(statusOf(state, DEMO_START, "en").tone).toBe("ok");
    expect(statusOf(state, later, "en").tone).toBe("warn");
    expect(factsOf(state, demoExits()[0]!, later, "en").filter((f) => f.tone === "ok")).toEqual([]);
  });
  it("names exactly what is missing in a limited protection", () => {
    expect(statusOf({ link: "ready", snapshot: SCENES.DEGRADED() }, DEMO_START, "en").detail).toBe("Not confirmed: public IP.");
  });
});
