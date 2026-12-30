import type { Comparison } from "./comparison";
import type { LaterInstall } from "./updates";
import type { Preferences } from "@cavevpn/contracts";
import type { Lang, ThemeName } from "@cavevpn/ui";
import { isRecord, keep, kept } from "../lib/keep";
import { createStore, type Store } from "../lib/store";

export const VIEWS = ["map", "profiles", "filters", "firewall", "devices", "metrics", "settings", "help", "recovery", "welcome"] as const;
export type View = (typeof VIEWS)[number];
export type PlaceTab = "all" | "available" | "favorites";
/** What somebody can ask of an exit, as far as the service has told of it: a family, names inside the tunnel, a confirmed address. */
export type ExitNeed = "ipv6" | "dns" | "address";

export type Dialog =
  | { kind: "exit-add"; source?: "wireguard" | "server" | "gateway"; locationId?: string | null }
  | { kind: "exit-edit"; exitId: string }
  | { kind: "exit-remove"; exitId: string }
  | { kind: "exit-compare" };

/** Everything the person chose on the screen. Nothing here says what the network does. */
export interface UiState {
  view: View;
  /** A place on the map or in the list. Choosing one never touches the network. */
  placeId: string | null;
  /** Set only when the person picks an exit. */
  exitId: string | null;
  profileId: string | null;
  tab: PlaceTab;
  needs: readonly ExitNeed[];
  query: string;
  details: boolean;
  /** The details were opened to read an explanation, so it is asked for at once. */
  explain: boolean;
  /** The topic of the help that another page sends to. It opens once. */
  topic: string | null;
  /** The list as a surface that slides in, on narrow windows. */
  places: boolean;
  dialog: Dialog | null;
  /** Asks the camera to turn. The number makes a repeated wish a new one. */
  focus: { id: string; seq: number } | null;
  mapMode: "globe" | "flat";
  /** Last known preferences, so the window looks right before the agent answers. */
  look: Look;
  /** How large the window draws everything, in per cent. It belongs to this screen, so the service does not know it. */
  textSize: TextSize;
  /** Exits that were looked at last. A history, so it stays in memory and ends with the window. */
  recents: readonly string[];
  /** The person is past the first step of the guide, where the language is chosen. */
  welcomed: boolean;
  /** An installation that waits until the person disconnects. It lasts as long as the window. */
  later: LaterInstall | null;
  /** The guided speed test, running or just over. It lasts as long as the window. */
  compare: Comparison | null;
}

export interface Look {
  language: Preferences["language"];
  theme: Preferences["theme"];
  reducedMotion: Preferences["reducedMotion"];
}

export const TEXT_SIZES = [100, 125, 150, 175, 200] as const;
export type TextSize = (typeof TEXT_SIZES)[number];
const isTextSize = (v: unknown): v is TextSize => (TEXT_SIZES as readonly unknown[]).includes(v);

const LANGUAGES: readonly string[] = ["el", "en", "system"];
const THEMES: readonly string[] = ["dark", "light", "system", "high-contrast"];
const MOTIONS: readonly string[] = ["system", "on", "off"];
const isLook = (v: unknown): v is Look => isRecord(v) && LANGUAGES.includes(v["language"] as string) && THEMES.includes(v["theme"] as string) && MOTIONS.includes(v["reducedMotion"] as string);

export function viewFromHash(hash: string): View {
  const name = hash.replace(/^#\/?/, "");
  return (VIEWS as readonly string[]).includes(name) ? (name as View) : "map";
}

/**
 * The globe takes some 110 MB more than the flat map, in Chromium on a sharp
 * screen. Only Chromium, and so the window on Windows, tells how much memory the
 * computer has, in steps. On other systems there is no such number, and the flat
 * map comes when the graphics card gives up.
 */
const littleMemory = (): boolean => ((navigator as { deviceMemory?: number }).deviceMemory ?? Infinity) <= 2;

export function createUi(): Store<UiState> {
  // Earlier versions stored them.
  keep("recents", null);
  const store = createStore<UiState>({
    view: viewFromHash(window.location.hash),
    placeId: null,
    exitId: null,
    profileId: null,
    tab: "all",
    needs: [],
    query: "",
    details: false,
    explain: false,
    topic: null,
    places: false,
    dialog: null,
    focus: null,
    mapMode: kept("map", (v): v is "globe" | "flat" => v === "globe" || v === "flat") ?? (littleMemory() ? "flat" : "globe"),
    look: kept("look", isLook) ?? { language: "system", theme: "system", reducedMotion: "system" },
    textSize: kept("size", isTextSize) ?? 100,
    recents: [],
    welcomed: false,
    later: null,
    compare: null,
  });
  let before = store.get();
  store.subscribe(() => {
    const now = store.get();
    if (now.look !== before.look) keep("look", now.look);
    if (now.textSize !== before.textSize) keep("size", now.textSize);
    if (now.mapMode !== before.mapMode) keep("map", now.mapMode);
    before = now;
  });
  return store;
}

export function languageOf(look: Look): Lang {
  if (look.language !== "system") return look.language;
  return navigator.languages.some((l) => l.toLowerCase().startsWith("el")) ? "el" : "en";
}

export function themeOf(look: Look, system: { light: boolean; contrast: boolean }): ThemeName {
  if (look.theme !== "system") return look.theme;
  if (system.contrast) return "high-contrast";
  return system.light ? "light" : "dark";
}
