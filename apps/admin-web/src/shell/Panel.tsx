import { Badge, Button, IconButton, Mark, Skeleton, ToastProvider, cx, useToast, type Lang } from "@cavevpn/ui";
import { Contrast, Filter, HousePlug, LineChart, LogOut, MonitorSmartphone, Moon, Route, Settings2, Sun, SunMoon, Waypoints, type LucideIcon } from "lucide-react";
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactElement } from "react";
import type { Refusal, Transport } from "../api/client";
import { Changes } from "../state/change";
import { Live } from "../state/live";
import type { Look, Theme } from "../state/look";
import { useStore, type Store } from "../state/store";
import { explain } from "../text/reasons";
import { LangContext, useLang, useText, type Pair } from "../text/text";
import { ChangeBand, ChangeDialogs } from "./ChangeFlow";
import { ToolsContext, useThing, useTools } from "./context";
import { Gate } from "./Gate";

interface View {
  id: string;
  name: Pair;
  icon: LucideIcon;
  page: ReturnType<typeof lazy<() => ReactElement>>;
}

const VIEWS: readonly View[] = [
  { id: "overview", name: ["Επισκόπηση", "Overview"], icon: Waypoints, page: lazy(() => import("../views/Overview")) },
  { id: "devices", name: ["Συσκευές", "Devices"], icon: MonitorSmartphone, page: lazy(() => import("../views/Devices")) },
  { id: "paths", name: ["Διαδρομές", "Paths"], icon: Route, page: lazy(() => import("../views/Paths")) },
  { id: "filters", name: ["Φίλτρα", "Filters"], icon: Filter, page: lazy(() => import("../views/Filters")) },
  { id: "access", name: ["Τοπική πρόσβαση", "Local access"], icon: HousePlug, page: lazy(() => import("../views/Access")) },
  { id: "activity", name: ["Δραστηριότητα", "Activity"], icon: LineChart, page: lazy(() => import("../views/Activity")) },
  { id: "settings", name: ["Ρυθμίσεις", "Settings"], icon: Settings2, page: lazy(() => import("../views/Settings")) },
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
    <div className="nav__tail">
      <Badge tone={on ? "ok" : "wait"}>
        <span className={cx("pulse", on && "pulse--on")} aria-hidden="true" />
        {say(on ? "live" : "notLive")}
      </Badge>
      <div className="row row--tight">
        {look ? <LookButtons look={look} /> : null}
        {live.transport.kind === "browser" ? <IconButton side="top" label={say("out")} icon={<LogOut size={18} aria-hidden="true" />} onClick={() => void signOut()} /> : null}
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
      <Button variant="quiet" className="lang" lang={lang === "el" ? "en" : "el"} onClick={() => look.set({ lang: lang === "el" ? "en" : "el" })}>
        {say("lang")}
      </Button>
    </>
  );
}

function Inside({ look, own }: { look: Store<Look> | undefined; own: boolean }): ReactElement {
  const say = useText(text);
  const { live, changes } = useTools();
  const [view, go] = useView(own);
  const { data: status } = useThing("status");
  const main = useRef<HTMLElement>(null);
  const first = useRef(true);
  const current = VIEWS.find((v) => v.id === view)!;
  const Page = current.page;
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
    <ToolsContext value={useMemo(() => ({ live, changes, go }), [live, changes, go])}>
      <a className="skip" href="#main" onClick={(event) => (event.preventDefault(), main.current?.focus())}>
        {say("skip")}
      </a>
      <div className="frame">
        <header className="nav">
          <p className="nav__brand">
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
        <main id="main" ref={main} className="main" tabIndex={-1}>
          <div className="main__band">
            <ChangeBand />
          </div>
          <Suspense fallback={<Skeleton rows={5} label={say("opening")} />}>
            <Page key={view} />
          </Suspense>
        </main>
      </div>
      <ChangeDialogs />
    </ToolsContext>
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
      className="nav__link"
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
        <span className="nav__count">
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
}

export function AdminPanel({ transport, look, lang }: AdminPanelProps): ReactElement {
  const [tools] = useState(() => {
    const live = new Live(transport);
    return { live, changes: new Changes(live), go: () => undefined };
  });
  const state = useStore(tools.live.store, (s) => s);
  const chosen = useSyncExternalStore(look?.subscribe ?? nothing, () => look?.get().lang ?? lang ?? "el");
  useEffect(() => {
    void tools.live.open();
    return () => tools.live.stop();
  }, [tools]);
  return (
    <LangContext value={chosen}>
      <ToolsContext value={tools}>
        <ToastProvider>
          <div className="panel">{state.phase === "signed-in" ? <Inside look={look} own={Boolean(look)} /> : <Outside look={look} state={state} />}</div>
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
        <div className="gate__look">
          <LookButtons look={look} />
        </div>
      ) : null}
    </>
  );
}
