import type { Profile, Snapshot } from "@cavevpn/contracts";
import { lang, type App } from "../app";
import { toApiError } from "../bridge/errors";
import { say, texts } from "../lib/text";
import { canFilter } from "./abilities";
import { isConfirmed, type AgentState } from "./agent";

const T = texts({
  vpn: ["VPN", "VPN"],
  filters: ["Τοπικά φίλτρα", "Local filters"],
});

/** What a profile begins with. Nothing starts by itself, nothing on the local network opens, and the person decides when protection is lost. */
export const newProfile = (profileId: string, displayName: string, more: Partial<Profile> = {}): Profile => ({
  profileId,
  displayName,
  routingMode: "DIRECT",
  dnsPolicy: "tunnel",
  failureMode: "manual",
  preferredExitId: null,
  allowedExitIds: [],
  lanAccess: false,
  preset: "none",
  // The service gives the first revision when it stores the profile.
  revision: 0,
  autoConnect: { onLogin: false, onUntrustedWifi: false, trustedNetworkIds: [], onlyOnAcPower: false },
  blockWithoutExitIp: false,
  gatewayId: null,
  ...more,
});

/** A name that no other profile has, also not one of another account of this computer. */
export const randomProfileId = (): string => `profile-${Array.from(crypto.getRandomValues(new Uint8Array(8)), (byte) => byte.toString(16).padStart(2, "0")).join("")}`;

/** The first profiles, with the one that is chosen in front. Filters only where they can run. */
export function firstProfiles(state: Pick<AgentState, "capabilities" | "service">, language: "el" | "en"): Profile[] {
  const t = say(T, language);
  return [newProfile("vpn", t("vpn")), ...(canFilter(state) ? [newProfile("local-filters", t("filters"), { routingMode: "LOCAL_FILTER", dnsPolicy: "local-filter" })] : [])];
}

/** States in which the service has finished looking at what an earlier run left behind. */
const SETTLED: readonly Snapshot["state"][] = ["OFF", "LOCAL_FILTERS", "HOME_ACTIVE", "EXIT_ACTIVE", "PAUSED"];

/**
 * True only when the service itself has said that this account has no profile.
 * An empty list can also come from a service that cannot read what it stored,
 * and a profile written then would cover up what is really there.
 */
export function hasNoProfile(state: AgentState): boolean {
  const { profiles, service, capabilities } = state;
  if (!isConfirmed(state) || !SETTLED.includes(state.snapshot.state)) return false;
  if (profiles.data?.length !== 0 || profiles.loading || profiles.error) return false;
  if (service.data?.service.storage !== "ok" || service.loading || service.error) return false;
  return capabilities.data !== null && !capabilities.loading;
}

/** So many accounts of one computer can have a first profile. */
const ACCOUNTS = 20;

async function store(app: App, profile: Profile): Promise<"stored" | "there" | "taken" | "refused"> {
  for (let again = false; ; again = true) {
    try {
      await app.agent.bridge.call("profiles.save", { profile });
      return "stored";
    } catch (cause) {
      switch (toApiError(cause).reasonCode) {
        // Either something else changed a moment ago, or the profile is there. The second answer can only mean the profile.
        case "STALE_REVISION":
          if (again) return "there";
          break;
        // The service does not say that it belongs to another account of this computer.
        case "NOT_FOUND":
          return "taken";
        // It protects less than the administrator asks for.
        case "POLICY_MANAGED":
          return "refused";
        default:
          throw cause;
      }
    }
  }
}

/** The names are always the same, so a second window or a second start finds what is there and makes nothing twice. */
async function storeFirst(app: App, profile: Profile): Promise<void> {
  for (let account = 1; account <= ACCOUNTS; account++) {
    const profileId = account === 1 ? profile.profileId : `${profile.profileId}-${account}`;
    if ((await store(app, { ...profile, profileId })) !== "taken") return;
  }
}

export const FIRST_PROFILES = "profiles:first";

/**
 * Gives somebody without a profile the first ones. The service keeps none of
 * its own, and without one no button of the window could connect.
 */
export function watchFirstProfiles(app: App): () => void {
  const { agent, ui, actions } = app;
  // One attempt for each time that there is none. If it changes nothing, repeating it would not either.
  let tried = false;
  const look = (): void => {
    const state = agent.store.get();
    if (state.link !== "ready" || state.profiles.data?.length) {
      tried = false;
      actions.forget(FIRST_PROFILES);
      return;
    }
    // A failure stays on the screen until the person asks again.
    if (tried || !hasNoProfile(state) || actions.store.get().failures[FIRST_PROFILES]) return;
    // The guide begins with the language, and the names are written in it.
    const { view, welcomed } = ui.get();
    if (state.service.data?.preferences.onboardingDone === false && !welcomed && (view === "map" || view === "welcome")) return;
    tried = true;
    const profiles = firstProfiles(state, lang(app));
    void actions
      .run(FIRST_PROFILES, async () => {
        // One after the other: each change of the service rests on the one before it.
        for (const profile of profiles) await storeFirst(app, profile);
      })
      .then((result) => {
        if (result.ok) void agent.load("profiles", "exits");
        else tried = false;
      });
  };
  const stops = [agent.store.subscribe(look), ui.subscribe(look), actions.store.subscribe(look)];
  look();
  return () => {
    for (const stop of stops) stop();
  };
}
