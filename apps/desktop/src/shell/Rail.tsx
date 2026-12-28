import { useLayoutEffect, useRef, useState, type ReactElement } from "react";
import { ChartLine, CircleHelp, Ellipsis, Filter, Globe2, MonitorSmartphone, Route, Settings, ShieldHalf, type LucideIcon } from "lucide-react";
import { Mark, Menu, Tooltip } from "@cavevpn/ui";
import { go, useApp, useText, useUi } from "../app";
import { texts } from "../lib/text";
import type { View } from "../state/ui";

const T = texts({
  nav: ["Κύρια πλοήγηση", "Main navigation"],
  map: ["Σύνδεση", "Connection"],
  profiles: ["Προφίλ", "Profiles"],
  filters: ["Φίλτρα", "Filters"],
  firewall: ["Firewall", "Firewall"],
  devices: ["Συσκευές", "Devices"],
  metrics: ["Μετρήσεις", "Metrics"],
  help: ["Βοήθεια", "Help"],
  settings: ["Ρυθμίσεις", "Settings"],
  more: ["Περισσότερα", "More"],
});

type Item = readonly [view: Exclude<View, "recovery" | "welcome">, icon: LucideIcon];
const MAIN: readonly Item[] = [
  ["map", Globe2],
  ["profiles", Route],
  ["filters", Filter],
  ["firewall", ShieldHalf],
  ["devices", MonitorSmartphone],
  ["metrics", ChartLine],
];
const LAST: readonly Item[] = [
  ["help", CircleHelp],
  ["settings", Settings],
];
const STEP = 52;

export function Rail(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const view = useUi((s) => s.view);
  const nav = useRef<HTMLElement>(null);
  const [room, setRoom] = useState(MAIN.length);

  // What does not fit moves into a menu, so nothing disappears at a large text size.
  useLayoutEffect(() => {
    const element = nav.current;
    if (!element) return undefined;
    const measure = (): void => {
      // On a small or enlarged window the rail lies flat and wraps.
      if (element.clientWidth > element.clientHeight) {
        setRoom(MAIN.length);
        return;
      }
      const unit = Number.parseFloat(getComputedStyle(document.documentElement).fontSize) / 16;
      const free = Math.floor((element.clientHeight / unit - 64 - LAST.length * STEP - 12) / STEP);
      setRoom(free >= MAIN.length ? MAIN.length : Math.max(1, free - 1));
    };
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const current = view === "recovery" ? "firewall" : view;
  const button = ([id, Icon]: Item): ReactElement => (
    <li key={id}>
      <Tooltip text={t(id)} side="right">
        <button type="button" className="rail__item" aria-label={t(id)} aria-current={current === id ? "page" : undefined} onClick={() => go(app, id)}>
          <Icon size={20} aria-hidden="true" />
        </button>
      </Tooltip>
    </li>
  );
  const hidden = MAIN.slice(room);
  return (
    <nav ref={nav} className="rail" aria-label={t("nav")}>
      <span className="rail__mark">
        <Mark size={32} label="Cave VPN" />
      </span>
      <ul className="rail__list">{MAIN.slice(0, room).map(button)}</ul>
      {hidden.length ? (
        <Menu
          side="right"
          items={hidden.map(([id, Icon]) => ({ id, label: t(id), icon: <Icon size={18} aria-hidden="true" />, current: current === id, onSelect: () => go(app, id) }))}
          trigger={(props) => (
            <Tooltip text={t("more")} side="right">
              <button type="button" className="rail__item" aria-label={t("more")} data-current={hidden.some(([id]) => id === current) || undefined} {...props}>
                <Ellipsis size={20} aria-hidden="true" />
              </button>
            </Tooltip>
          )}
        />
      ) : null}
      <ul className="rail__list rail__list--last">{LAST.map(button)}</ul>
    </nav>
  );
}
