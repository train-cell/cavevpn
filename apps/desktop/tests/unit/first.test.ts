import { AgentError, type Profile, type Snapshot } from "@cavevpn/contracts";
import { beforeEach, describe, expect, it } from "vitest";
import type { App } from "../../src/app";
import { apiError } from "../../src/bridge/errors";
import { demoCapabilities, demoPreferences, demoProfiles, demoService, demoSnapshot, managedProfile } from "../../src/demo/data";
import { createStore } from "../../src/lib/store";
import { Actions } from "../../src/state/actions";
import { createAgent } from "../../src/state/agent";
import { FIRST_PROFILES, watchFirstProfiles } from "../../src/state/firstProfiles";
import type { UiState } from "../../src/state/ui";
import { HandBridge, freezeTime, settle } from "./helpers";

const no = (code: Parameters<typeof apiError>[0], safeParams?: Record<string, unknown>): AgentError => new AgentError({ ...apiError(code, false), ...(safeParams ? { safeParams } : {}) } as never);

/** The part of the service that keeps profiles, with the rules it really has for them. */
class Service extends HandBridge {
  stored: Profile[] = [];
  /** Names that belong to another account of the computer. */
  foreign = new Set<string>();
  snapshot: Snapshot = demoSnapshot();
  status = demoService();
  preferences = demoPreferences();
  capabilities = demoCapabilities();

  constructor() {
    super();
    this.answers = {
      "core.snapshot": () => this.snapshot,
      "exits.list": () => ({ items: [], nextCursor: null }),
      "profiles.list": () => ({ items: this.stored, nextCursor: null }),
      "capabilities.get": () => this.capabilities,
      "service.status": () => ({ service: this.status, preferences: this.preferences, updates: [], rules: [] }),
      "profiles.save": ({ profile }) => {
        if (this.foreign.has(profile.profileId)) throw no("NOT_FOUND");
        const old = this.stored.find((p) => p.profileId === profile.profileId);
        if (old && old.revision !== profile.revision) throw no("STALE_REVISION", { revision: old.revision });
        const saved = { ...profile, revision: profile.revision + 1 };
        this.stored = [...this.stored.filter((p) => p !== old), saved];
        return saved;
      },
    };
  }
  get saved(): Profile[] {
    return this.calls.filter((c) => c.command === "profiles.save").map((c) => (c.payload as { profile: Profile }).profile);
  }
}

function open(service: Service, ui: Partial<UiState> = {}): App {
  const agent = createAgent(service);
  const app: App = { agent, actions: new Actions(agent), ui: createStore({ view: "map", welcomed: false, look: { language: "en" }, ...ui } as unknown as UiState) };
  watchFirstProfiles(app);
  agent.start();
  return app;
}
const settled = async (): Promise<void> => {
  for (let i = 0; i < 6; i++) await settle();
};
const failure = (app: App): string | undefined => app.actions.store.get().failures[FIRST_PROFILES]?.reasonCode;

let service: Service;
beforeEach(() => {
  freezeTime();
  service = new Service();
});

describe("the first profiles", () => {
  it("are a VPN and the local filters, with nothing open and nothing that starts by itself", async () => {
    const app = open(service);
    await settled();
    const [vpn, filters] = service.saved;
    expect(service.saved).toHaveLength(2);
    const calm = { failureMode: "manual", preferredExitId: null, allowedExitIds: [], lanAccess: false, preset: "none", revision: 0, blockWithoutExitIp: false, gatewayId: null, autoConnect: { onLogin: false, onUntrustedWifi: false, trustedNetworkIds: [], onlyOnAcPower: false } };
    expect(vpn).toEqual({ ...calm, profileId: "vpn", displayName: "VPN", routingMode: "DIRECT", dnsPolicy: "tunnel" });
    expect(filters).toEqual({ ...calm, profileId: "local-filters", displayName: "Τοπικά φίλτρα", routingMode: "LOCAL_FILTER", dnsPolicy: "local-filter" });
    expect(app.agent.store.get().profiles.data?.map((p) => p.profileId)).toEqual(["vpn", "local-filters"]);
    expect(failure(app)).toBeUndefined();
  });

  it("wait for the language, which the guide asks for first", async () => {
    service.preferences = { ...demoPreferences(), language: "system", onboardingDone: false };
    const app = open(service, { view: "welcome" });
    await settled();
    expect(service.saved).toEqual([]);
    app.agent.patch("service", (s) => ({ ...s, preferences: { ...s.preferences, language: "en" } }));
    app.ui.set({ welcomed: true });
    await settled();
    expect(service.saved.map((p) => p.displayName)).toEqual(["VPN", "Local filters"]);
  });

  it("come without the filters where these cannot run", async () => {
    service.capabilities = { ...demoCapabilities(), items: demoCapabilities().items.map((i) => (i.name === "local-filters" ? { ...i, supported: false } : i)) };
    open(service);
    const mac = new Service();
    // The system could do it, and the package brings no program that answers names.
    mac.capabilities = demoCapabilities("macos-arm64", "none");
    open(mac);
    await settled();
    expect(service.saved.map((p) => p.profileId)).toEqual(["vpn"]);
    expect(mac.saved.map((p) => p.profileId)).toEqual(["vpn"]);
  });

  it("are there once, also with two windows and after a second start", async () => {
    open(service);
    open(service);
    await settled();
    expect(service.stored.map((p) => p.profileId).sort()).toEqual(["local-filters", "vpn"]);
    const before = service.saved.length;
    const again = open(service);
    await settled();
    expect(service.saved).toHaveLength(before);
    expect(failure(again)).toBeUndefined();
  });

  it("are both made when something else changes at the same moment", async () => {
    const save = service.answers["profiles.save"]!;
    let first = true;
    service.answers["profiles.save"] = (request) => {
      // What the service says when its settings have moved on. The words are the same as for a profile that is there.
      if (first) {
        first = false;
        throw no("STALE_REVISION", { revision: 7 });
      }
      return save(request);
    };
    open(service);
    await settled();
    expect(service.stored.map((p) => p.profileId)).toEqual(["vpn", "local-filters"]);
  });

  it("take the next name when another account of the computer has the first", async () => {
    service.foreign = new Set(["vpn", "vpn-2", "local-filters"]);
    open(service);
    await settled();
    expect(service.stored.map((p) => p.profileId)).toEqual(["vpn-3", "local-filters-2"]);
  });
});

describe("no profile is made", () => {
  const nothing = async (): Promise<void> => {
    open(service);
    await settled();
    expect(service.saved).toEqual([]);
  };
  it("while there is one, also when only the administrator made it", async () => {
    service.stored = [managedProfile()];
    await nothing();
    service.stored = demoProfiles().slice(0, 1);
    await nothing();
  });
  it("when the list could not be read", async () => {
    service.answers["profiles.list"] = () => {
      throw no("INTERNAL");
    };
    await nothing();
  });
  for (const storage of ["read-only", "full"] as const) {
    it(`when the storage of the service is ${storage}, because the empty list may be untrue`, async () => {
      service.status = { ...demoService(), storage };
      await nothing();
    });
  }
  for (const state of ["RECOVERING", "ERROR", "BLOCKED", "CONNECTING", "CHECKING", "DISCONNECTING", "DEGRADED"] as const) {
    it(`while the service is ${state}`, async () => {
      service.snapshot = demoSnapshot({ state });
      await nothing();
    });
  }
  it("before the service has said how it is and what it can do", async () => {
    service.answers["service.status"] = () => {
      throw no("INTERNAL");
    };
    await nothing();
    service = new Service();
    service.answers["capabilities.get"] = () => {
      throw no("INTERNAL");
    };
    await nothing();
  });
  it("from what was true before the link broke", async () => {
    service.answers["core.snapshot"] = () => {
      throw no("AGENT_UNREACHABLE");
    };
    await nothing();
  });
});

describe("a first profile that cannot be stored", () => {
  it("is said once, and asking again tries again", async () => {
    const save = service.answers["profiles.save"]!;
    service.answers["profiles.save"] = () => {
      throw no("INTERNAL");
    };
    const app = open(service);
    await settled();
    expect(failure(app)).toBe("INTERNAL");
    await app.agent.load("profiles");
    await settled();
    expect(service.saved).toHaveLength(1);
    service.answers["profiles.save"] = save;
    app.actions.forget(FIRST_PROFILES);
    await settled();
    expect(service.stored).toHaveLength(2);
  });
  it("does not go round in circles when the service stores nothing", async () => {
    service.answers["profiles.save"] = ({ profile }) => ({ ...profile, revision: 1 });
    open(service);
    await settled();
    expect(service.saved).toHaveLength(2);
  });
});
