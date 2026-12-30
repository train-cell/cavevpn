import { Badge, Button, IconButton, Mark, Skeleton, ToastProvider, cx, useToast, type Lang } from "@cavevpn/ui";
import { Contrast, Filter, HousePlug, LineChart, LogOut, MonitorSmartphone, Moon, Route, Settings2, Sun, SunMoon, Waypoints, type LucideIcon } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactElement } from "react";
import { Refusal, UNREACHABLE, type Transport } from "../api/client";
import { Changes } from "../state/change";
import { Live } from "../state/live";
import type { Look, Theme } from "../state/look";
import { useStore, type Store } from "../state/store";
import { explain } from "../text/reasons";
import { LangContext, useLang, useText, type Pair } from "../text/text";
import { ChangeBand, ChangeDialogs } from "./ChangeFlow";
import { Problem, ToolsContext, useThing, useTools, type OwnKey } from "./context";
import { Gate } from "./Gate";

interface View {
  id: string;
  name: Pair;
  icon: LucideIcon;
  load: () => Promise<{ default: () => ReactElement }>;
}

const VIEWS: readonly View[] = [
  { id: "overview", name: ["Επισκόπηση", "Overview"], icon: Waypoints, load: () => import("../views/Overview") },
  { id: "devices", name: ["Συσκευές", "Devices"], icon: MonitorSmartphone, load: () => import("../views/Devices") },
  { id: "paths", name: ["Διαδρομές", "Paths"], icon: Route, load: () => import("../views/Paths") },
  { id: "filters", name: ["Φίλτρα", "Filters"], icon: Filter, load: () => import("../views/Filters") },
  { id: "access", name: ["Τοπική πρόσβαση", "Local access"], icon: HousePlug, load: () => import("../views/Access") },
  { id: "activity", name: ["Δραστηριότητα", "Activity"], icon: LineChart, load: () => import("../views/Activity") },
  { id: "settings", name: ["Ρυθμίσεις", "Settings"], icon: Settings2, load: () => import("../views/Settings") },
];

const text = {
  skip: ["Μετάβαση στο περιεχόμενο", "Skip to content"],
  menu: ["Σελίδες", "Pages"],
  out: ["Αποσύνδεση", "Sign out"],
  theme: ["Χρώματα: {now}", "Colours: {now}"],
  system: ["όπως το σύστημα", "as the system"],
  light: ["ανοιχτά", "light"],
  dark: ["σκούρα", "dark"],
  "high-contrast": ["υψηλή αντίθεση", "high contrast"],
  lang: ["English", "Ελληνικά"],
  opening: ["Σύνδεση με την πύλη", "Connecting to the gateway"],
  live: ["Ζωντανή ενημέρωση", "Live"],
  notLive: ["Χωρίς ζωντανή ενημέρωση", "Not live"],
  again: ["Φόρτωσε ξανά τον πίνακα", "Load the panel again"],
  waiting: ["{n} {n|συσκευή περιμένει|συσκευές περιμένουν}", "{n} {n|device is|devices are} waiting"],
} as const;

const THEMES: readonly Theme[] = ["system", "light", "dark", "high-contrast"];
const THEME_ICONS: Record<Theme, LucideIcon> = { system: SunMoon, light: Sun, dark: Moon, "high-contrast": Contrast };

/**
 * The open page is part of the address, so loading again stays where it was.
 * The slash tells a page from a place inside the page.
 */
function useView(own: boolean): [string, (id: string) => void] {
  const [inner, setInner] = useState("overview");
  const hash = useSyncExternalStore(
    useCallback((changed) => {
      addEventListener("hashchange", changed);
      return () => removeEventListener("hashchange", changed);
    }, []),
    () => location.hash.replace(/^#\/?/, ""),
  );
  const id = own ? hash : inner;
  return [VIEWS.some((v) => v.id === id) ? id : "overview", useCallback((next) => (own ? void (location.hash = `/${next}`) : setInner(next)), [own])];
}

function Tail({ look }: { look: Store<Look> | undefined }): ReactElement {
  const { live } = useTools();
  const say = useText(text);
  const on = useStore(live.store, (s) => s.live);
  const toast = useToast();
  const lang = useLang();
  const signOut = async (): Promise<void> => {
    live.stop(); // the gateway tells every window, and this one knows already
    try {
      await live.client.write("DELETE", "/v1/session");
    } catch (error) {
      if (!live.over(error)) {
        // Still signed in over there, so this window must not say otherwise.
        toast(explain(error as Refusal, lang).title);
        return live.enter();
      }
    }
    live.leave("left");
  };
  return (
    <div className="gw-nav__tail">
      <Badge tone={on ? "ok" : "wait"}>
        <span className={cx("gw-pulse", on && "gw-pulse--on")} aria-hidden="true" />
        {say(on ? "live" : "notLive")}
      </Badge>
      <div className="gw-row gw-row--tight">
        {look ? <LookButtons look={look} /> : null}
        <IconButton side="top" label={say("out")} icon={<LogOut size={18} aria-hidden="true" />} onClick={() => void signOut()} />
      </div>
    </div>
  );
}

function LookButtons({ look }: { look: Store<Look> }): ReactElement {
  const say = useText(text);
  const { lang, theme } = useStore(look, (s) => s);
  const Icon = THEME_ICONS[theme];
  return (
    <>
      <IconButton side="top" label={say("theme", { now: say(theme) })} icon={<Icon size={18} aria-hidden="true" />} onClick={() => look.set({ theme: THEMES[(THEMES.indexOf(theme) + 1) % THEMES.length]! })} />
      <Button variant="quiet" className="gw-lang" lang={lang === "el" ? "en" : "el"} onClick={() => look.set({ lang: lang === "el" ? "en" : "el" })}>
        {say("lang")}
      </Button>
    </>
  );
}

function Inside({ look, own }: { look: Store<Look> | undefined; own: boolean }): ReactElement {
  const say = useText(text);
  const { live, changes, self, own: ownKey } = useTools();
  const [view, go] = useView(own);
  const { data: status } = useThing("status");
  const main = useRef<HTMLElement>(null);
  // Inside the app there is a main part already, and this is a region of its window.
  const Main = own ? "main" : "section";
  const first = useRef(true);
  const current = VIEWS.find((v) => v.id === view)!;
  const name = status?.label && status.label !== "home" ? status.label : "";

  const title = useText({ page: current.name })("page");
  useEffect(() => {
    if (own) document.title = `${title} · Cave VPN`;
  }, [own, title]);
  // Another page is like another document: reading starts at its top.
  useEffect(() => {
    if (first.current) {
      first.current = false;
      return;
    }
    main.current?.scrollTo(0, 0);
    main.current?.focus({ preventScroll: true });
  }, [view]);

  return (
    <ToolsContext value={useMemo(() => ({ live, changes, go, self, own: ownKey }), [live, changes, go, self, ownKey])}>
      <a className="gw-skip" href="#gw-main" onClick={(event) => (event.preventDefault(), main.current?.focus())}>
        {say("skip")}
      </a>
      <div className="gw-frame">
        <header className="gw-nav">
          <p className="gw-nav__brand">
            <Mark size={26} />
            <span>
              Cave VPN
              {name ? <small>{name}</small> : null}
            </span>
          </p>
          <nav aria-label={say("menu")}>
            <ul>
              {VIEWS.map(({ id, name: label, icon: Icon }) => (
                <li key={id}>
                  <NavLink id={id} label={label} current={id === view} own={own} go={go} icon={<Icon size={18} aria-hidden="true" />} count={id === "devices" ? (status?.devices.waiting ?? 0) : 0} />
                </li>
              ))}
            </ul>
          </nav>
          <Tail look={look} />
        </header>
        {/* A page without any control still has to scroll with the keyboard. */}
        <Main id="gw-main" ref={main} className="gw-main" tabIndex={0} aria-label={own ? undefined : title}>
          <div className="gw-main__band">
            <ChangeBand />
          </div>
          <Page key={view} view={current} own={own} />
        </Main>
      </div>
      <ChangeDialogs />
    </ToolsContext>
  );
}

const loaded = new Map<string, () => ReactElement>();

/**
 * The code of a page comes when it is opened first. The gateway may be away
 * just then, or have a newer panel with other files, and that must not take the
 * rest of the panel with it.
 */
function Page({ view: { id, name, load }, own }: { view: View; own: boolean }): ReactElement {
  const say = useText({ name, ...text });
  const [failed, setFailed] = useState(false);
  const [Shown, setShown] = useState<(() => ReactElement) | undefined>(() => loaded.get(id));
  useEffect(() => {
    if (Shown) return;
    let timer = 0;
    let over = false;
    const get = async (): Promise<void> => {
      try {
        const { default: page } = await load();
        loaded.set(id, page);
        if (!over) setShown(() => page);
      } catch {
        if (over) return;
        setFailed(true);
        timer = window.setTimeout(() => void get(), 3000);
      }
    };
    void get();
    return () => {
      over = true;
      clearTimeout(timer);
    };
  }, [Shown, id, load]);
  if (Shown) return <Shown />;
  if (!failed) return <Skeleton rows={5} label={say("opening")} />;
  return (
    <div className="gw-stack">
      <h1>{say("name")}</h1>
      <Problem error={new Refusal(UNREACHABLE, "", 0)} />
      {own ? (
        <p>
          <Button onClick={() => location.reload()}>{say("again")}</Button>
        </p>
      ) : null}
    </div>
  );
}

function NavLink({ id, label, icon, current, own, go, count }: { id: string; label: Pair; icon: ReactElement; current: boolean; own: boolean; go: (id: string) => void; count: number }): ReactElement {
  const say = useText({ label, ...text });
  const link = useRef<HTMLAnchorElement>(null);
  // On a narrow screen the pages are one row that scrolls sideways.
  useEffect(() => {
    if (current) link.current?.scrollIntoView({ block: "nearest", inline: "center" });
  }, [current]);
  return (
    <a
      ref={link}
      href={`#/${id}`}
      className="gw-nav__link"
      aria-current={current ? "page" : undefined}
      onClick={(event) => {
        if (own) return;
        event.preventDefault();
        go(id);
      }}
    >
      {icon}
      <span>{say("label")}</span>
      {count > 0 ? (
        <span className="gw-nav__count">
          <span aria-hidden="true">{count}</span>
          <span className="cv-hidden">{say("waiting", { n: count })}</span>
        </span>
      ) : null}
    </a>
  );
}

export interface AdminPanelProps {
  transport: Transport;
  /** The browser's own settings. The desktop app gives its language instead. */
  look?: Store<Look>;
  lang?: Lang;
  /** The clock of the app, when it has one of its own. */
  now?: () => number;
  /** The code of this computer, when it is a device of this gateway itself. */
  self?: string;
  /** How the app gives this computer a new key. */
  own?: OwnKey;
  /** The session is over. The app asks for the password itself, so the panel shows no page for it. */
  onEnd?: (how: "ended" | "left") => void;
}

export function AdminPanel({ transport, look, lang, now, self, own, onEnd }: AdminPanelProps): ReactElement {
  const [tools] = useState(() => {
    const live = new Live(transport, now);
    return { live, changes: new Changes(live), go: () => undefined };
  });
  const context = useMemo(() => ({ ...tools, self, own }), [tools, self, own]);
  const state = useStore(tools.live.store, (s) => s);
  const chosen = useSyncExternalStore(look?.subscribe ?? nothing, () => look?.get().lang ?? lang ?? "el");
  useEffect(() => {
    void tools.live.open();
    return () => tools.live.stop();
  }, [tools]);
  const gone = onEnd !== undefined && (state.phase === "signed-out" || state.phase === "setup");
  const how = state.farewell === "left" ? "left" : "ended";
  useEffect(() => {
    if (gone) onEnd(how);
  }, [gone, how, onEnd]);
  return (
    <LangContext value={chosen}>
      <ToolsContext value={context}>
        <ToastProvider>
          <div className="gw-panel">{state.phase === "signed-in" ? <Inside look={look} own={Boolean(look)} /> : gone ? null : <Outside look={look} state={state} />}</div>
        </ToastProvider>
      </ToolsContext>
    </LangContext>
  );
}
const nothing = (): (() => void) => () => undefined;

function Outside({ look, state }: { look: Store<Look> | undefined; state: Parameters<typeof Gate>[0]["state"] }): ReactElement {
  return (
    <>
      <Gate state={state} />
      {look ? (
        <div className="gw-gate__look">
          <LookButtons look={look} />
        </div>
      ) : null}
    </>
  );
}
