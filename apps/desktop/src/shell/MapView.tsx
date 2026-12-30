import { useCallback, useEffect, useMemo, useRef, useState, type ReactElement } from "react";
import { Globe2, LocateFixed, Map as MapIcon, Minus, Plus } from "lucide-react";
import { placeName, type LonLat } from "@cavevpn/atlas";
import { EmptyState, IconButton, computeLayout } from "@cavevpn/ui";
import { go, previewExit, useAgent, useApp, useLang, usePanel, useText, useUi } from "../app";
import { atlas, geoIndex , loadCities } from "../atlas/assets";
import { AtlasCanvas } from "../atlas/AtlasCanvas";
import { NEUTRAL_VIEW } from "../atlas/CameraController";
import { LAND } from "../atlas/land";
import type { MapEngine, MapStatus } from "../atlas/MapEngine";
import type { MarkerScene, Pin, Route } from "../atlas/MarkerLayer";
import { clock } from "../lib/clock";
import { useStore } from "../lib/store";
import { texts } from "../lib/text";
import { troubleText } from "../places/exitText";
import { PlaceCard } from "../places/PlaceCard";
import { troubleOf } from "../places/sections";
import { isConfirmed } from "../state/agent";
import { ConnectionPanel } from "./ConnectionPanel";
import { useStill, useTheme, useWidth } from "./look";

const T = texts({
  globe: ["Υδρόγειος", "Globe"],
  label: ["Χάρτης. Τα βέλη τον γυρίζουν, το συν και το πλην αλλάζουν την κλίμακα. Όλες οι τοποθεσίες υπάρχουν και στη λίστα.", "Map. Arrow keys turn it, plus and minus change the scale. Every place is in the list as well."],
  tools: ["Εργαλεία χάρτη", "Map tools"],
  zoomIn: ["Μεγέθυνση", "Zoom in"],
  zoomOut: ["Σμίκρυνση", "Zoom out"],
  centre: ["Κέντρο", "Centre"],
  flat: ["Επίπεδος χάρτης", "Flat map"],
  lost: ["Ο χάρτης σταμάτησε", "The map has stopped"],
  lostText: ["Η κάρτα γραφικών δεν απαντά. Η λίστα δουλεύει κανονικά και ο επίπεδος χάρτης φορτώνει.", "The graphics card does not answer. The list works as before and the flat map is loading."],
  none: ["Ο χάρτης δεν φορτώθηκε", "The map did not load"],
  noneText: ["Όλες οι τοποθεσίες και οι έξοδοι υπάρχουν στη λίστα.", "Every place and exit is in the list."],
  legend: ["Υπόμνημα", "Legend"],
  active: ["Ενεργή διαδρομή", "Active route"],
  preview: ["Προεπισκόπηση", "Preview"],
  noHome: ["Δήλωσε την περιοχή σου για να φαίνεται η διαδρομή", "Declare your region to see the route"],
  same: ["{n} έξοδοι στο ίδιο σημείο", "{n} exits in the same place"],
});

const EMPTY: readonly never[] = [];

export function MapView(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const theme = useTheme();
  const still = useStill();
  const engine = useRef<MapEngine | null>(null);
  const [status, setStatus] = useState<MapStatus>("loading");
  const [group, setGroup] = useState<{ ids: string[]; x: number; y: number } | null>(null);
  const cities = useStore(atlas, (s) => s.cities);
  const exits = useAgent((s) => s.exits.data) ?? EMPTY;
  const activeId = useAgent((s) => (isConfirmed(s) && (s.snapshot.state === "EXIT_ACTIVE" || s.snapshot.state === "DEGRADED") ? s.snapshot.activeExitId : null));
  const homeId = useAgent((s) => s.service.data?.preferences.homeLocationId ?? null);
  const { picked, placeId, focus, mode, places } = useUi((s) => ({ picked: s.exitId, placeId: s.placeId, focus: s.focus, mode: s.mapMode, places: s.places }));
  // The list is in a drawer then, and its card with it. Somebody who taps the map would not see it.
  const alone = computeLayout(useWidth()).listInDrawer && !places;
  const { chosen, kind, target } = usePanel();
  const chosenId = chosen?.exitId ?? null;
  // While a connection opens, the map marks where it goes. The line stays dashed until it is confirmed.
  const exitId = picked ?? (kind === "moving" || kind === "permission" ? (target?.exitId ?? null) : null);

  // Pins and names need the cities, but the first picture does not wait for them.
  useEffect(() => {
    if (cities) return undefined;
    const timer = window.setTimeout(() => void loadCities().catch(() => undefined), status === "loading" ? 250 : 0);
    return () => window.clearTimeout(timer);
  }, [cities, status]);

  const pins = useMemo<readonly Pin[]>(() => {
    void cities;
    const now = clock().now();
    return exits.flatMap((exit): Pin[] => {
      const point = geoIndex.pointOf(exit.locationId);
      if (!point) return [];
      const state = exit.exitId === activeId ? "active" : exit.exitId === exitId ? "selected" : "plain";
      const trouble = troubleOf(exit, now);
      return [{ id: exit.exitId, point, label: exit.label, state, trouble: trouble && troubleText(trouble, lang) }];
    });
  }, [exits, activeId, exitId, lang, cities]);

  const scene = useMemo<MarkerScene>(() => {
    void cities;
    const pointOf = (id: string | null): LonLat | null => geoIndex.pointOf(exits.find((e) => e.exitId === id)?.locationId);
    const home = geoIndex.place(homeId);
    const routes: Route[] = [];
    const [active, preview] = [pointOf(activeId), pointOf(exitId)];
    if (home && active) routes.push({ from: home.point, to: active, kind: "active" });
    if (home && preview && exitId !== activeId) routes.push({ from: home.point, to: preview, kind: "preview" });
    const place = exitId === null ? geoIndex.place(placeId) : null;
    return {
      pins,
      routes,
      home: home ? { point: home.point, label: placeName(home, lang) } : null,
      place: place && place.id !== homeId ? { point: place.point, label: placeName(place, lang) } : null,
    };
  }, [pins, exits, activeId, exitId, placeId, homeId, lang, cities]);

  const names = useMemo(() => (void cities, geoIndex.names(lang)), [lang, cities]);

  const land = useMemo(() => {
    void cities;
    const paint = new Map<string, number>();
    for (const exit of exits) {
      const country = geoIndex.countryOf(exit.locationId);
      if (country) paint.set(country.code, LAND.exit);
    }
    const country = geoIndex.countryOf(exits.find((e) => e.exitId === (exitId ?? activeId))?.locationId ?? placeId);
    if (country) paint.set(country.code, LAND.selected);
    return paint;
  }, [exits, exitId, activeId, placeId, cities]);

  // First the exit in use or the one that would be used, then the declared region.
  const middle = useMemo<LonLat | null>(() => {
    void cities;
    const at = (id: string | null): LonLat | null => geoIndex.pointOf(exits.find((e) => e.exitId === id)?.locationId);
    return at(activeId) ?? at(chosenId) ?? geoIndex.pointOf(homeId);
  }, [exits, activeId, chosenId, homeId, cities]);
  useEffect(() => {
    if (middle && engine.current && !engine.current.touched) engine.current.centre(middle);
  }, [middle]);

  // A connection that has just been confirmed is shown from end to end.
  const connected = useRef(activeId);
  useEffect(() => {
    if (activeId === connected.current) return;
    connected.current = activeId;
    const route = scene.routes.find((r) => r.kind === "active");
    if (route) engine.current?.reveal(route.from, route.to);
  }, [activeId, scene]);

  // The card that stands on the map must not hide the very place that it is about.
  const carded = alone && (picked !== null || placeId !== null);
  useEffect(() => {
    if (!carded) return;
    const point = geoIndex.pointOf(exits.find((e) => e.exitId === picked)?.locationId ?? placeId);
    if (point) engine.current?.uncover(point);
    // Only a choice turns the map. A new measurement of the same exit does not.
  }, [carded, picked, placeId]);

  const seen = useRef(focus?.seq ?? 0);
  useEffect(() => {
    if (!focus || focus.seq === seen.current) return;
    seen.current = focus.seq;
    const place = geoIndex.place(focus.id) ?? geoIndex.countryOf(focus.id);
    if (place) engine.current?.focus(place.point, place.kind === "country" ? place.radius : 7);
  }, [focus]);

  const pick = useCallback((id: string) => app.ui.set((s) => ({ exitId: id, placeId: exits.find((e) => e.exitId === id)?.locationId ?? null, recents: [id, ...s.recents.filter((r) => r !== id)].slice(0, 5) })), [app, exits]);
  const noMap = status === "lost" || status === "none";
  const flat = status === "flat";

  return (
    <div className="scene">
      <div className="scene__map" data-status={status} data-testid="map">
        {status === "loading" ? <span className="map__shade" aria-hidden="true" /> : null}
        <AtlasCanvas
          engine={engine}
          projection={mode}
          theme={theme}
          lang={lang}
          still={still}
          start={middle ?? NEUTRAL_VIEW}
          scene={scene}
          names={names}
          land={land}
          label={t("label")}
          onStatus={setStatus}
          onExit={(id) => {
            setGroup(null);
            pick(id);
          }}
          onGroup={(hit, x, y) => setGroup({ ids: hit.ids, x, y })}
          onCountry={(code) => {
            setGroup(null);
            const country = geoIndex.countryByCode(code);
            if (country) app.ui.set({ placeId: country.id, exitId: null });
          }}
          onEmpty={() => setGroup(null)}
        />
        {noMap ? (
          <div className="map__message" role="status">
            <EmptyState compact scene={null} title={t(status === "lost" ? "lost" : "none")}>
              {t(status === "lost" ? "lostText" : "noneText")}
            </EmptyState>
          </div>
        ) : null}
        <div className="map__tools" data-above-map role="group" aria-label={t("tools")}>
          <IconButton side="left" label={t("zoomIn")} disabled={noMap} icon={<Plus size={20} aria-hidden="true" />} onClick={() => engine.current?.zoomBy(1.7)} />
          <IconButton side="left" label={t("zoomOut")} disabled={noMap} icon={<Minus size={20} aria-hidden="true" />} onClick={() => engine.current?.zoomBy(1 / 1.7)} />
          <IconButton side="left" label={t("centre")} disabled={noMap} icon={<LocateFixed size={20} aria-hidden="true" />} onClick={() => engine.current?.centre(middle ?? NEUTRAL_VIEW)} />
          <IconButton
            side="left"
            label={t(flat ? "globe" : "flat")}
            icon={flat ? <Globe2 size={20} aria-hidden="true" /> : <MapIcon size={20} aria-hidden="true" />}
            onClick={() => {
              const next = flat ? "globe" : "flat";
              app.ui.set({ mapMode: next });
              void engine.current?.show(next);
            }}
          />
        </div>
        <div className="map__side">
          {scene.routes.length ? (
            <ul className="legend" data-above-map aria-label={t("legend")}>
              {scene.routes.map((route) => (
                <li key={route.kind} data-kind={route.kind}>
                  <svg width="28" height="6" aria-hidden="true">
                    <line x1="2" y1="3" x2="26" y2="3" strokeWidth="2.5" strokeLinecap="round" strokeDasharray={route.kind === "preview" ? "1 6" : undefined} />
                  </svg>
                  {t(route.kind)}
                </li>
              ))}
            </ul>
          ) : homeId === null && (exitId || activeId) ? (
            <button type="button" className="legend legend--hint" data-above-map onClick={() => go(app, "settings")}>
              {t("noHome")}
            </button>
          ) : null}
          {carded ? (
            <div className="map__card" data-above-map>
              <PlaceCard />
            </div>
          ) : null}
        </div>
        {group ? <Group ids={group.ids} x={group.x} y={group.y} title={t("same", { n: group.ids.length })} onClose={() => setGroup(null)} /> : null}
      </div>
      <div className="scene__dock">
        <ConnectionPanel />
      </div>
    </div>
  );
}

/** Servers in the same town. Zooming could never separate them, so they are a list. */
function Group({ ids, x, y, title, onClose }: { ids: readonly string[]; x: number; y: number; title: string; onClose: () => void }): ReactElement {
  const app = useApp();
  const lang = useLang();
  const exits = useAgent((s) => s.exits.data) ?? EMPTY;
  const root = useRef<HTMLDivElement>(null);
  const [place, setPlace] = useState({ left: x, top: y });
  useEffect(() => {
    const own = root.current;
    const parent = own?.parentElement;
    if (!own || !parent) return;
    setPlace({ left: Math.max(8, Math.min(x + 12, parent.clientWidth - own.offsetWidth - 72)), top: Math.max(8, Math.min(y - 20, parent.clientHeight - own.offsetHeight - 8)) });
    own.querySelector("button")?.focus();
  }, [x, y]);
  return (
    <div
      ref={root}
      className="group-list"
      role="dialog"
      aria-label={title}
      style={place}
      onKeyDown={(event) => {
        if (event.key !== "Escape") return;
        event.stopPropagation();
        onClose();
      }}
    >
      <p>{title}</p>
      <ul>
        {ids.map((id) => {
          const exit = exits.find((e) => e.exitId === id);
          const trouble = exit ? troubleOf(exit, clock().now()) : null;
          return exit ? (
            <li key={id}>
              <button
                type="button"
                onClick={() => {
                  previewExit(app, exit);
                  onClose();
                }}
              >
                {exit.label}
                {trouble ? <span className="group-list__more">{troubleText(trouble, lang)}</span> : null}
              </button>
            </li>
          ) : null;
        })}
      </ul>
    </div>
  );
}
