import { createContext, useContext } from "react";
import type { ApiError, Exit, GatewayBinding, Profile } from "@cavevpn/contracts";
import { useZone, type Lang } from "@cavevpn/ui";
import { geoIndex } from "./atlas/assets";
import { clock } from "./lib/clock";
import { isString, keep, kept } from "./lib/keep";
import { useStore, type Store } from "./lib/store";
import { say, type Say, type Texts } from "./lib/text";
import type { Actions, Outcome } from "./state/actions";
import { isConfirmed, type Agent, type AgentState, type ListName } from "./state/agent";
import { defaultProfile, usesTunnel } from "./state/connection";
import { panelOf, type ActionId, type Panel, type PanelInput } from "./state/panel";
import { profileThrough, takesExit } from "./state/route";
import { languageOf, type Dialog, type UiState, type View } from "./state/ui";

/** The parts of the running app. Made once, outside React. */
export interface App {
  agent: Agent;
  ui: Store<UiState>;
  actions: Actions;
}

export const AppContext = createContext<App | null>(null);

export function useApp(): App {
  const app = useContext(AppContext);
  if (!app) throw new Error("useApp outside of the app");
  return app;
}

export const useAgent = <S>(select: (state: AgentState) => S): S => useStore(useApp().agent.store, select);
export const useUi = <S>(select: (state: UiState) => S): S => useStore(useApp().ui, select);
export const usePending = (name: string): boolean => useStore(useApp().actions.store, (s) => s.pending[name] === true);
export const useFailure = (name: string): ApiError | null => useStore(useApp().actions.store, (s) => s.failures[name] ?? null);

export const lang = (app: App): Lang => languageOf(app.agent.store.get().service.data?.preferences ?? app.ui.get().look);
export function useLang(): Lang {
  // What is written in a language can hold a time, and that follows the zone.
  useZone();
  const remembered = useUi((s) => languageOf(s.look));
  const saved = useAgent((s) => (s.service.data ? languageOf(s.service.data.preferences) : null));
  return saved ?? remembered;
}
export function useText<K extends string>(table: Texts<K>): Say<K> {
  return say(table, useLang());
}

/** The agent may be asked to change something only on a link that is up. */
export const useReady = (): boolean => useAgent(isConfirmed);

export function go(app: App, view: View): void {
  app.ui.set({ view, details: false, places: false });
  const hash = `#/${view}`;
  if (window.location.hash !== hash) window.history.replaceState(null, "", hash);
}

export const openDialog = (app: App, dialog: Dialog | null): void => app.ui.set({ dialog });

export function setQuery(app: App, query: string): void {
  app.ui.set({ query });
}

/** Moves the camera and marks the place. No command leaves the window. */
export function previewPlace(app: App, placeId: string): void {
  app.ui.set((s) => ({ placeId, exitId: null, focus: { id: placeId, seq: (s.focus?.seq ?? 0) + 1 } }));
}

/** The same for an exit. It becomes the choice of the main button, by ID. */
export function previewExit(app: App, exit: Exit): void {
  app.ui.set((s) => ({
    exitId: exit.exitId,
    placeId: exit.locationId,
    focus: exit.locationId ? { id: exit.locationId, seq: (s.focus?.seq ?? 0) + 1 } : s.focus,
    recents: [exit.exitId, ...s.recents.filter((id) => id !== exit.exitId)].slice(0, 5),
  }));
}

/**
 * The gateway at home becomes the choice of the main button. What is chosen is
 * a profile that goes through it, because it is no exit. What is still missing
 * for that is on the page that opens.
 */
export function previewGateway(app: App, binding: GatewayBinding): void {
  const profile = profileThrough(app.agent.store.get().profiles.data, binding);
  if (binding.status !== "active" || !profile) go(app, "devices");
  else app.ui.set({ profileId: profile.profileId, exitId: null, placeId: null });
}

export const LAST_PROFILE = "profile";

export function chosenProfile(app: App): Profile | null {
  return pickProfile(app.agent.store.get(), app.ui.get().profileId);
}
function pickProfile(state: Pick<AgentState, "profiles" | "exits" | "gateway" | "snapshot">, picked: string | null): Profile | null {
  const own = picked === null ? null : (state.profiles.data?.find((p) => p.profileId === picked) ?? null);
  return own ?? defaultProfile(state, kept(LAST_PROFILE, isString), clock().now());
}

/** The exits of a place that was picked. A country has those of its cities, a city only its own. */
function pickedPlace(exits: readonly Exit[] | null, id: string | null): PanelInput["place"] {
  if (id === null || !exits) return null;
  const inside = (exit: Exit): boolean => exit.locationId === id || geoIndex.countryOf(exit.locationId)?.id === id;
  return { id, exitIds: exits.filter(inside).map((exit) => exit.exitId) };
}

export function currentPanel(app: App): Panel {
  const ui = app.ui.get();
  const agent = app.agent.store.get();
  return panelOf({ agent, profile: pickProfile(agent, ui.profileId), exitId: ui.exitId, place: pickedPlace(agent.exits.data, ui.placeId), now: clock().now() });
}

export function usePanel(): Panel {
  const agent = useAgent((s) => ({ link: s.link, snapshot: s.snapshot, operations: s.operations, exits: s.exits, profiles: s.profiles, gateway: s.gateway, capabilities: s.capabilities, service: s.service, last: s.last }));
  const ui = useUi((s) => ({ profileId: s.profileId, exitId: s.exitId, placeId: s.placeId }));
  return panelOf({ agent, profile: pickProfile(agent, ui.profileId), exitId: ui.exitId, place: pickedPlace(agent.exits.data, ui.placeId), now: clock().now() });
}

/** One name for every change of the connection, so two can never start together. */
export const CONNECTION = "connection";

/** Runs an action of the panel. The tray uses the same function. */
export async function perform(app: App, action: ActionId, panel: Panel = currentPanel(app)): Promise<Outcome<unknown>> {
  const { agent, ui, actions } = app;
  const { snapshot } = agent.store.get();
  const done = { ok: true, value: undefined } as const;
  // Choosing a country and taking the exit there is a choice too.
  const picked = ui.get().exitId !== null || panel.place !== null;
  // An exit goes with the one route that takes one, and with no other. Everything else the service refuses.
  const whole = panel.profile !== null && takesExit(panel.profile) === (panel.chosen !== null);
  const start = async <T>(run: Promise<Outcome<T>>, exitId: string | null = null): Promise<Outcome<T>> => {
    const result = await run;
    if (result.ok && exitId !== null) agent.store.set(({ last }) => ({ last: { exitId, picked: picked || (last?.exitId === exitId && last.picked) } }));
    // The person now follows the agent again, and the place came only with the exit. A selection that failed stays.
    if (result.ok) ui.set((s) => (s.exitId === null ? {} : { exitId: null, placeId: null }));
    return result;
  };
  switch (action) {
    case "connect":
    case "connect-unverified": {
      if (!panel.profile || !whole) return { ok: false, error: null };
      const exitId = panel.chosen?.exitId ?? null;
      keep(LAST_PROFILE, panel.profile.profileId);
      return start(
        actions.call(CONNECTION, "connection.connect", {
          profileId: panel.profile.profileId,
          exitId,
          ...(action === "connect-unverified" ? { allowUnverifiedExitIp: true } : {}),
        }),
        exitId,
      );
    }
    case "enable-filters": {
      const profiles = agent.store.get().profiles.data ?? [];
      const local = panel.profile && !usesTunnel(panel.profile) ? panel.profile : profiles.find((p) => !usesTunnel(p));
      if (!local) {
        go(app, "profiles");
        return done;
      }
      ui.set({ profileId: local.profileId });
      keep(LAST_PROFILE, local.profileId);
      return start(actions.call(CONNECTION, "connection.connect", { profileId: local.profileId, exitId: null }));
    }
    case "apply-profile": {
      if (!panel.profile || !whole) return { ok: false, error: null };
      const profileId = panel.profile.profileId;
      keep(LAST_PROFILE, profileId);
      return start(
        panel.chosen
          ? actions.call(CONNECTION, "connection.switch", { exitId: panel.chosen.exitId, profileId })
          : actions.call(CONNECTION, "connection.connect", { profileId, exitId: null }),
        panel.chosen?.exitId,
      );
    }
    case "switch":
      if (!panel.chosen || !whole) return { ok: false, error: null };
      return start(actions.call(CONNECTION, "connection.switch", { exitId: panel.chosen.exitId }), panel.chosen.exitId);
    case "retry": {
      const profileId = snapshot?.requestedProfileId ?? snapshot?.activeProfileId ?? panel.profile?.profileId;
      if (!profileId) return { ok: false, error: null };
      const profile = agent.store.get().profiles.data?.find((p) => p.profileId === profileId);
      const exitId = profile && !takesExit(profile) ? null : (snapshot?.requestedExitId ?? snapshot?.activeExitId ?? panel.chosen?.exitId ?? null);
      return start(actions.call(CONNECTION, "connection.connect", { profileId, exitId }));
    }
    case "cancel":
      if (!panel.operation) return { ok: false, error: null };
      return actions.call("cancel", "connection.cancel", { operationId: panel.operation.operationId });
    case "disconnect":
      return start(actions.call(CONNECTION, "connection.disconnect", {}));
    case "disable-filters":
      return start(actions.call(CONNECTION, "connection.disconnect", { keepFilters: false }));
    case "resume":
      return start(actions.call(CONNECTION, "connection.resume", {}));
    case "retry-link":
      return actions.run("link", () => agent.resync());
    case "clear-selection":
      ui.set({ exitId: null, placeId: null, profileId: null });
      actions.forget(CONNECTION);
      return done;
    case "add-exit":
      openDialog(app, { kind: "exit-add" });
      return done;
    case "choose-exit":
      ui.set({ view: "map", tab: "available", query: "", places: true });
      return done;
    case "open-devices":
      go(app, "devices");
      return done;
    case "open-profile":
      ui.set({ profileId: panel.profile?.profileId ?? null });
      go(app, "profiles");
      return done;
    case "recovery":
      go(app, "recovery");
      return done;
    case "wait":
      return { ok: false, error: null };
  }
}

export const pause = (app: App, minutes: 5 | 15 | 30): Promise<Outcome<unknown>> => app.actions.call(CONNECTION, "connection.pause", { minutes });

/** Loads lists again. Used by the "try again" of each page. */
export const reload = (app: App, ...names: ListName[]): void => void app.agent.load(...names);
