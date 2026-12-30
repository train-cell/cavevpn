import type { ApiError, LinkState } from "@cavevpn/contracts";
import { geoIndex } from "../atlas/assets";
import { running } from "../atlas/MapEngine";
import type { Start } from "../bridge/start";
import { setClock } from "../lib/clock";
import { DemoAgent, type DemoOptions } from "./agent";
import { DemoBanner } from "./Banner";
import { DemoClock } from "./clock";
import { SCENES, manyExits, type SceneName } from "./data";

declare global {
  interface Window {
    /** Only in a demo build. */
    caveDemo?: { agent: DemoAgent; clock: DemoClock; maps: typeof running; index: typeof geoIndex };
  }
}

/** The address of the page chooses what the demo shows. */
export function readOptions(query: URLSearchParams): DemoOptions {
  const scene = query.get("scene") ?? "OFF";
  const count = query.get("exits");
  const fail: DemoOptions["fail"] = {};
  for (const pair of query.getAll("fail")) {
    const [command, code] = pair.split(":");
    if (command && code) fail[command] = code as ApiError["reasonCode"];
  }
  const look: DemoOptions["look"] = {};
  const [lang, theme, motion] = [query.get("lang"), query.get("theme"), query.get("motion")];
  if (lang === "el" || lang === "en") look.language = lang;
  if (theme === "dark" || theme === "light" || theme === "high-contrast") look.theme = theme;
  if (motion === "on" || motion === "off") look.reducedMotion = motion;
  return {
    scene: scene in SCENES ? (scene as SceneName) : "OFF",
    link: scene === "last-known" ? "connecting" : ((query.get("link") as LinkState | null) ?? "ready"),
    // An invented command. The real one comes from the computer.
    command: query.has("nocommand") ? null : "sudo cavevpn-demo allow this-account",
    fail,
    exits: count === null ? null : manyExits(Number(count), geoIndex.countries("en")),
    gateway: (query.get("gateway") as DemoOptions["gateway"] | null) ?? "none",
    onboarding: query.has("onboarding"),
    fresh: query.has("fresh"),
    history: query.has("history"),
    stored: query.has("stored"),
    home: query.get("home") === "none" ? null : "city-gr-athens",
    names: query.get("names") === "en" ? "en" : "el",
    recovery: query.has("recovery"),
    file: (query.get("file") as DemoOptions["file"] | null) ?? "good",
    updates: (query.get("updates") as DemoOptions["updates"] | null) ?? "off",
    platform: (query.get("platform") as DemoOptions["platform"] | null) ?? "lab",
    resolver: (query.get("resolver") as DemoOptions["resolver"] | null) ?? "bundled",
    storage: (query.get("storage") as DemoOptions["storage"] | null) ?? "ok",
    moved: query.has("moved"),
    oldLists: query.has("oldlists"),
    pace: Math.max(20, Number(query.get("pace") ?? 5000)),
    managed: query.has("managed"),
    model: (query.get("model") as DemoOptions["model"] | null) ?? "off",
    speedServer: (query.get("speedserver") as DemoOptions["speedServer"] | null) ?? "none",
    speedPast: (query.get("speedpast") as DemoOptions["speedPast"] | null) ?? "none",
    speedEnd: (query.get("speedend") as DemoOptions["speedEnd"] | null) ?? "ok",
    pauseEnd: query.get("pauseend") === "away" ? "away" : "back",
    look,
  };
}

export const start = (): Start => {
  const query = new URLSearchParams(window.location.search);
  const clock = new DemoClock(query.has("freeze"));
  setClock(clock);
  const options = readOptions(query);
  const agent = new DemoAgent(clock, options);
  // The look is there with the first frame, as it is after a normal start.
  if (Object.keys(options.look).length) {
    try {
      localStorage.setItem("cavevpn.look", JSON.stringify({ language: "el", theme: "dark", reducedMotion: "system", ...options.look }));
    } catch {
      // A blocked storage changes nothing here.
    }
  }
  window.caveDemo = { agent, clock, maps: running, index: geoIndex };
  return { bridge: agent, Banner: DemoBanner };
};
