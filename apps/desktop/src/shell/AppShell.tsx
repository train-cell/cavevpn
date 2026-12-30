import { Component, lazy, Suspense, useEffect, useLayoutEffect, useRef, useState, type ComponentType, type ReactElement, type ReactNode } from "react";
import { List, Plus } from "lucide-react";
import { Alert, Button, Drawer, IconButton, Skeleton, ToastProvider, computeLayout } from "@cavevpn/ui";
import { go, openDialog, useAgent, useApp, useReady, useText, useUi } from "../app";
import { texts } from "../lib/text";
import { CompareButton, LocationExplorer, MeasureButton } from "../places/LocationExplorer";
import { PlaceCard } from "../places/PlaceCard";
import { watchFirstProfiles } from "../state/firstProfiles";
import { viewFromHash, type View } from "../state/ui";
import { watchLaterInstall } from "../state/updates";
import { AccessNeeded } from "../views/parts";
import { DetailsDrawer } from "./DetailsDrawer";
import { useDocumentLook, useWidth } from "./look";
import { MapView } from "./MapView";
import { NothingIsSaved, PendingChange, RecoveryNeeded } from "./PendingChange";
import { Rail } from "./Rail";
import { StatusStrip } from "./StatusStrip";
import { useTextSize } from "./textSize";
import { useTray } from "./tray";

/** A page of the rail. Once its code is here it opens in the same frame, without the grey lines. */
function page(load: () => Promise<{ default: ComponentType }>): ComponentType & { fetch: () => Promise<unknown> } {
  let ready: ComponentType | null = null;
  const fetch = async (): Promise<{ default: ComponentType }> => {
    const module = await load();
    ready = module.default;
    return module;
  };
  const Later = lazy(fetch);
  // Chosen once for each visit, so a page never starts again while somebody uses it.
  const Page = (): ReactElement => {
    const [Shown] = useState<ComponentType>(() => ready ?? Later);
    return <Shown />;
  };
  return Object.assign(Page, { fetch });
}

const Profiles = page(() => import("../views/Profiles"));
const Filters = page(() => import("../views/Filters"));
const Firewall = page(() => import("../views/Firewall"));
const Devices = page(() => import("../views/Devices"));
const Metrics = page(() => import("../views/Metrics"));
const SettingsView = page(() => import("../views/Settings"));
const Help = page(() => import("../views/Help"));
const Recovery = page(() => import("../views/Recovery"));
const Welcome = lazy(() => import("../views/Welcome"));
const ExitDialogs = lazy(() => import("../views/ExitDialogs"));

const T = texts({
  skip: ["Μετάβαση στο περιεχόμενο", "Skip to content"],
  map: ["Τοποθεσίες", "Places"],
  profiles: ["Προφίλ", "Profiles"],
  filters: ["Φίλτρα", "Filters"],
  firewall: ["Firewall", "Firewall"],
  devices: ["Συσκευές και πύλη", "Devices and gateway"],
  metrics: ["Μετρήσεις", "Metrics"],
  settings: ["Ρυθμίσεις", "Settings"],
  help: ["Βοήθεια", "Help"],
  recovery: ["Ανάκτηση δικτύου", "Network recovery"],
  welcome: ["Καλωσόρισμα", "Welcome"],
  add: ["Προσθήκη εξόδου", "Add exit"],
  places: ["Τοποθεσίες", "Places"],
  closePlaces: ["Κλείσιμο λίστας", "Close the list"],
  loading: ["Φόρτωση", "Loading"],
  broken: ["Αυτή η σελίδα δεν άνοιξε", "This page did not open"],
  brokenText: ["Η σύνδεσή σου δεν επηρεάζεται. Δοκίμασε ξανά ή άνοιξε άλλη σελίδα.", "Your connection is not affected. Try again or open another page."],
  again: ["Δοκιμή ξανά", "Try again"],
});

const PAGES: Record<Exclude<View, "map" | "welcome">, () => ReactElement> = {
  profiles: () => <Profiles />,
  filters: () => <Filters />,
  firewall: () => <Firewall />,
  devices: () => <Devices />,
  metrics: () => <Metrics />,
  settings: () => <SettingsView />,
  help: () => <Help />,
  recovery: () => <Recovery />,
};

export function AppShell({ banner }: { banner: ReactNode }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const view = useUi((s) => s.view);
  const dialog = useUi((s) => s.dialog);
  const details = useUi((s) => s.details);
  // An account without access is new here as well, and the service cannot say so yet.
  const firstRun = useAgent((s) => (s.link === "ready" ? s.service.data?.preferences.onboardingDone === false : s.link === "denied" && s.service.data === null));
  const known = useAgent((s) => s.link === "ready" && s.service.data?.preferences.onboardingDone === true);
  useDocumentLook();
  useTextSize();
  useTray();
  useEffect(() => watchLaterInstall(app), [app]);
  useEffect(() => watchFirstProfiles(app), [app]);
  useShortcuts();
  useOtherPages();

  // The first run opens once, and only when the service says it is the first.
  const offered = useRef(false);
  const guessed = useRef(false);
  useEffect(() => {
    if (!firstRun || offered.current) return;
    offered.current = true;
    if (app.ui.get().view === "map") {
      go(app, "welcome");
      guessed.current = app.agent.store.get().link === "denied";
    }
  }, [app, firstRun]);
  // It was somebody who already knows the app, so the map comes back.
  useEffect(() => {
    if (!known || !guessed.current) return;
    guessed.current = false;
    if (app.ui.get().view === "welcome") go(app, "map");
  }, [app, known]);

  return (
    <ToastProvider>
      <div className="app">
        {banner}
        {view === "welcome" ? (
          <Boundary key="welcome" t={t}>
            <Suspense fallback={null}>
              <Welcome />
            </Suspense>
          </Boundary>
        ) : (
          <div className="window" data-view={view} data-details={details || undefined}>
            <a className="skip" href="#main" onClick={(event) => {
              event.preventDefault();
              document.getElementById("main")?.focus();
            }}>
              {t("skip")}
            </a>
            <Rail />
            <Frame view={view} />
            <DetailsDrawer />
          </div>
        )}
        {dialog ? (
          <Suspense fallback={null}>
            <ExitDialogs dialog={dialog} />
          </Suspense>
        ) : null}
      </div>
    </ToastProvider>
  );
}

function Frame({ view }: { view: Exclude<View, "welcome"> }): ReactElement {
  const app = useApp();
  const t = useText(T);
  const { listInDrawer } = computeLayout(useWidth());
  const places = useUi((s) => s.places);
  const ready = useReady();
  const title = useRef<HTMLHeadingElement>(null);
  const first = useRef(true);
  // A new page starts at its title, for the keyboard and for a screen reader. This
  // comes before the effects of the page, which may know a better place to start.
  useLayoutEffect(() => {
    if (first.current) first.current = false;
    else title.current?.focus({ preventScroll: true });
  }, [view]);
  const map = view === "map";
  const add = <IconButton label={t("add")} disabled={!ready} icon={<Plus size={20} aria-hidden="true" />} onClick={() => openDialog(app, { kind: "exit-add" })} />;
  const tools = (
    <>
      <CompareButton />
      <MeasureButton />
      {add}
    </>
  );
  return (
    <>
      <header className="band" data-narrow={listInDrawer || undefined}>
        <div className="band__title">
          <h1 ref={title} tabIndex={-1} className={map && listInDrawer ? "cv-hidden" : undefined}>
            {t(view)}
          </h1>
          {map && listInDrawer ? (
            <Button icon={<List size={18} aria-hidden="true" />} aria-expanded={places} onClick={() => app.ui.set((s) => ({ places: !s.places }))}>
              {t("places")}
            </Button>
          ) : null}
          {map && !listInDrawer ? (
            <span className="row row--tight">{tools}</span>
          ) : null}
        </div>
        <StatusStrip />
      </header>
      {map && !listInDrawer ? (
        <section className="column" aria-label={t("places")}>
          <LocationExplorer />
          <PlaceCard />
        </section>
      ) : null}
      <main id="main" className="stage" tabIndex={-1}>
        <PendingChange />
        <RecoveryNeeded />
        <NothingIsSaved className="notice" />
        {map ? (
          <>
            <MapView />
            {listInDrawer ? (
              <Drawer side="left" open={places} title={t("places")} closeLabel={t("closePlaces")} onClose={() => app.ui.set({ places: false })} className="column column--drawer" actions={tools}>
                <LocationExplorer />
                <PlaceCard />
              </Drawer>
            ) : null}
          </>
        ) : (
          <Boundary key={view} t={t}>
            <Suspense fallback={<div className="page"><Skeleton label={t("loading")} /></div>}>
              <div className="page">
                <AccessNeeded />
                {PAGES[view]()}
              </div>
            </Suspense>
          </Boundary>
        )}
      </main>
    </>
  );
}

/** When the first page stands, the others are fetched one by one from the app itself. */
function useOtherPages(): void {
  useEffect(() => {
    let gone = false;
    const timer = setTimeout(async () => {
      for (const other of [Profiles, Filters, Firewall, Devices, Metrics, SettingsView, Help, Recovery]) {
        if (gone) return;
        // A page that cannot be fetched says so when somebody opens it.
        await other.fetch().catch(() => undefined);
      }
    }, 1000);
    return () => {
      gone = true;
      clearTimeout(timer);
    };
  }, []);
}

function useShortcuts(): void {
  const app = useApp();
  useEffect(() => {
    const order: readonly View[] = ["map", "profiles", "filters", "firewall", "devices", "metrics"];
    const onKey = (event: KeyboardEvent): void => {
      if (event.defaultPrevented || event.isComposing) return;
      const command = event.metaKey || event.ctrlKey;
      if (command && !event.altKey && !event.shiftKey) {
        const { view } = app.ui.get();
        if (event.code === "KeyK") {
          event.preventDefault();
          if (view === "welcome") return;
          app.ui.set({ view: "map", places: true });
          // The field may appear with this very change.
          requestAnimationFrame(() => {
            const field = document.getElementById("place-search");
            if (field instanceof HTMLInputElement) {
              field.focus();
              field.select();
            }
          });
          return;
        }
        const page = event.code === "Comma" ? "settings" : /^Digit[1-6]$/.test(event.code) ? order[Number(event.code[5]) - 1] : undefined;
        if (page && view !== "welcome") {
          event.preventDefault();
          go(app, page);
        }
        return;
      }
      // Escape closes the top layer only.
      if (event.key === "Escape" && !app.ui.get().dialog) {
        const { details, places } = app.ui.get();
        if (details) app.ui.set({ details: false });
        else if (places) app.ui.set({ places: false });
      }
    };
    const onHash = (): void => {
      const view = viewFromHash(window.location.hash);
      if (view !== app.ui.get().view) app.ui.set({ view, details: false, places: false });
    };
    window.addEventListener("keydown", onKey);
    window.addEventListener("hashchange", onHash);
    return () => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("hashchange", onHash);
    };
  }, [app]);
}

/** A page that breaks leaves the state of the connection and the rail in place. */
class Boundary extends Component<{ t: (key: "broken" | "brokenText" | "again") => string; children: ReactNode }, { failed: boolean }> {
  override state = { failed: false };
  static getDerivedStateFromError(): { failed: boolean } {
    return { failed: true };
  }
  override render(): ReactNode {
    const { t, children } = this.props;
    if (!this.state.failed) return children;
    return (
      <div className="page">
        <Alert tone="bad" live="alert" title={t("broken")} actions={<Button onClick={() => window.location.reload()}>{t("again")}</Button>}>
          {t("brokenText")}
        </Alert>
      </div>
    );
  }
}
