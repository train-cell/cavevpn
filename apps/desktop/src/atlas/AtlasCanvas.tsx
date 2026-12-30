import { useEffect, useRef, useState, type ReactElement, type RefObject } from "react";
import { formatCoordinates, type LonLat, type MapName } from "@cavevpn/atlas";
import type { ThemeName } from "@cavevpn/ui";
import type { Projection } from "./CameraController";
import { MapEngine, type MapEvents, type MapStatus } from "./MapEngine";
import type { MarkerScene } from "./MarkerLayer";

interface Props {
  engine: RefObject<MapEngine | null>;
  projection: Projection;
  theme: ThemeName;
  lang: "el" | "en";
  still: boolean;
  start: LonLat;
  scene: MarkerScene;
  names: readonly MapName[];
  land: ReadonlyMap<string, number>;
  label: string;
  onStatus: (status: MapStatus) => void;
  onExit: MapEvents["onExit"];
  onGroup: MapEvents["onGroup"];
  onCountry: MapEvents["onCountry"];
  onEmpty: MapEvents["onEmpty"];
}

/** The map as one element. Everything that moves happens outside React. */
export function AtlasCanvas(props: Props): ReactElement {
  const { engine, projection, theme, lang, still, scene, names, land, label } = props;
  const root = useRef<HTMLDivElement>(null);
  const readout = useRef<HTMLOutputElement>(null);
  const latest = useRef(props);
  latest.current = props;
  const [ready, setReady] = useState(false);

  useEffect(() => {
    if (!root.current) return undefined;
    let shown = "";
    const map = new MapEngine(
      root.current,
      {
        onStatus: (status) => {
          setReady(status === "globe" || status === "flat");
          latest.current.onStatus(status);
        },
        onExit: (id) => latest.current.onExit(id),
        onGroup: (group, x, y) => latest.current.onGroup(group, x, y),
        onCountry: (code) => latest.current.onCountry(code),
        onEmpty: () => latest.current.onEmpty(),
        onCentre: (point) => {
          const text = formatCoordinates(point, latest.current.lang);
          if (text !== shown && readout.current) readout.current.textContent = shown = text;
        },
      },
      latest.current.theme,
    );
    map.camera.still = latest.current.still;
    map.camera.set(latest.current.start, 1);
    engine.current = map;
    return () => {
      map.dispose();
      engine.current = null;
    };
  }, [engine]);

  useEffect(() => void engine.current?.show(projection), [engine, projection]);
  useEffect(() => engine.current?.setTheme(theme), [engine, theme]);
  useEffect(() => engine.current?.setScene(scene), [engine, scene]);
  useEffect(() => engine.current?.setNames(names), [engine, names]);
  useEffect(() => engine.current?.setLand(land), [engine, land]);
  useEffect(() => {
    if (engine.current) engine.current.camera.still = still;
  }, [engine, still]);
  useEffect(() => engine.current?.invalidate(), [engine, lang]);

  return (
    <>
      <div
        ref={root}
        className="map"
        data-ready={ready || undefined}
        role="group"
        tabIndex={0}
        aria-label={label}
        onKeyDown={(event) => {
          const map = engine.current;
          if (!map || event.metaKey || event.ctrlKey || event.altKey) return;
          const turns: Record<string, [number, number]> = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, 1], ArrowDown: [0, -1] };
          const turn = turns[event.key];
          if (turn) map.turnBy(...turn);
          else if (event.key === "+" || event.key === "=") map.zoomBy(1.6);
          else if (event.key === "-") map.zoomBy(1 / 1.6);
          else return;
          event.preventDefault();
        }}
      />
      <output ref={readout} className="map__readout cv-num" data-above-map aria-hidden="true" />
    </>
  );
}
