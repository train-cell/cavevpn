import { memo, useCallback, useDeferredValue, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactElement } from "react";
import { flushSync } from "react-dom";
import { Check, ChevronRight, CircleX, Gauge, Globe2, House, MapPin, Plus, Scale, Search, Server, SlidersHorizontal, Star, X } from "lucide-react";
import { placeName, type Place } from "@cavevpn/atlas";
import type { ApiError, Exit } from "@cavevpn/contracts";
import { Alert, Button, EmptyState, IconButton, Segmented, Skeleton, cx, errorText, type Lang } from "@cavevpn/ui";
import { openDialog, previewExit, previewGateway, previewPlace, setQuery, useAgent, useApp, useFailure, useLang, usePending, useReady, useText, useUi, type App } from "../app";
import { atlas, geoIndex, loadCities } from "../atlas/assets";
import { clock } from "../lib/clock";
import { formatAge, formatMs } from "../lib/format";
import { useStore } from "../lib/store";
import { texts } from "../lib/text";
import { carryingExit, carryingGateway } from "../state/connection";
import { profileThrough, viaGateway } from "../state/route";
import type { ExitNeed, PlaceTab } from "../state/ui";
import { AccessibleLocationList, type ListHandle } from "./AccessibleLocationList";
import { exitKind, noPlace, rankText, troubleText } from "./exitText";
import { buildSections, passing, rowTarget, troubleOf, type Row, type Section } from "./sections";

const T = texts({
  search: ["Αναζήτηση", "Search"],
  placeholder: ["Χώρα, πόλη ή όνομα εξόδου", "Country, city or exit name"],
  clear: ["Καθαρισμός αναζήτησης", "Clear the search"],
  filter: ["Φίλτρο λίστας", "List filter"],
  all: ["Όλες", "All"],
  available: ["Διαθέσιμες", "Available"],
  favorites: ["Αγαπημένα", "Favorites"],
  needs: ["Δυνατότητες εξόδου", "Exit abilities"],
  "need.ipv6": ["IPv6", "IPv6"],
  "need.dns": ["DNS στη σήραγγα", "DNS in the tunnel"],
  "need.address": ["Επιβεβαιωμένη IP", "Confirmed IP"],
  needsHint: ["Από τις ρυθμίσεις και τον τελευταίο έλεγχό τους.", "From their settings and their last check."],
  fitting: ["{n} {n|έξοδος ταιριάζει|έξοδοι ταιριάζουν}", "{n} {n|exit fits|exits fit}"],
  noneFits: ["Καμία έξοδος δεν τα έχει όλα αυτά", "No exit has all of these"],
  list: ["Τοποθεσίες και έξοδοι. Τα βέλη μετακινούν, το Enter δείχνει στον χάρτη.", "Places and exits. Arrow keys move, Enter shows on the map."],
  "group.recommended": ["Προτεινόμενη", "Recommended"],
  "group.home": ["Σπίτι", "Home"],
  "group.favorites": ["Αγαπημένα", "Favorites"],
  "group.recent": ["Πρόσφατες", "Recent"],
  "group.available": ["Χώρες με έξοδο", "Countries with an exit"],
  "group.unplaced": ["Έξοδοι χωρίς τοποθεσία", "Exits without a location"],
  "group.countries": ["Χώρες χωρίς έξοδο", "Countries without an exit"],
  "group.all": ["Χώρες", "Countries"],
  "group.results": ["Αποτελέσματα", "Results"],
  shown: ["{shown} από {n}", "{shown} of {n}"],
  exits: ["{n} {n|έξοδος|έξοδοι}", "{n} {n|exit|exits}"],
  noExit: ["Χωρίς έξοδο", "No exit"],
  region: ["Η περιοχή που δήλωσες", "The region you declared"],
  "gateway.pending": ["Η πύλη περιμένει έγκριση", "The gateway waits for approval"],
  "gateway.revoked": ["Η πρόσβαση ανακλήθηκε", "Access was revoked"],
  "gateway.expired": ["Η πρόσβαση έληξε", "Access has expired"],
  noProfile: ["Κανένα προφίλ δεν περνά από εδώ", "No profile goes through it yet"],
  unknown: ["Άγνωστο", "Unknown"],
  live: ["Σε χρήση τώρα", "In use now"],
  open: ["Άνοιγμα: {name}", "Open {name}"],
  close: ["Κλείσιμο: {name}", "Close {name}"],
  favorite: ["Στα αγαπημένα: {name}", "Add {name} to favorites"],
  unfavorite: ["Εκτός αγαπημένων: {name}", "Remove {name} from favorites"],
  noAvailable: ["Δεν υπάρχει διαθέσιμη έξοδος για αυτή την αναζήτηση", "No exit is available for this search"],
  noAvailableText: ["Χρειάζεται δεύτερο δίκτυο εξόδου. Πρόσθεσε έναν server ή ένα αρχείο WireGuard που έχεις.", "You need a second network to exit from. Add a server or a WireGuard file that you have."],
  noExits: ["Δεν έχεις προσθέσει έξοδο", "You have not added an exit"],
  noneNow: ["Καμία έξοδος δεν είναι διαθέσιμη τώρα", "No exit is available now"],
  noneNowText: ["Οι έξοδοί σου δεν απαντούν, έχουν λήξει ή είναι ανενεργές. Στο «Όλες» βλέπεις τι ισχύει για την καθεμία.", "Your exits do not answer, have expired or are off. “All” says which of these is true for each."],
  showAll: ["Όλες οι έξοδοι", "All exits"],
  noFavorites: ["Κανένα αγαπημένο ακόμη", "No favorites yet"],
  noFavoritesText: ["Πάτησε το αστέρι δίπλα σε μια έξοδο για να τη βρίσκεις εδώ.", "Press the star next to an exit to find it here."],
  noResults: ["Κανένα αποτέλεσμα για «{query}»", "No results for “{query}”"],
  noResultsText: ["Δοκίμασε άλλη γραφή, στα ελληνικά ή στα αγγλικά.", "Try another spelling, in Greek or in English."],
  clearFilters: ["Άρση φίλτρων", "Clear filters"],
  add: ["Προσθήκη εξόδου", "Add exit"],
  loading: ["Φόρτωση εξόδων", "Loading exits"],
  failed: ["Οι έξοδοι δεν φορτώθηκαν", "The exits did not load"],
  waiting: ["Οι έξοδοί σου δεν φαίνονται ακόμη", "Your exits are not shown yet"],
  waitingText: ["Τις κρατά η υπηρεσία. Θα εμφανιστούν μόλις απαντήσει.", "The service holds them. They appear as soon as it answers."],
  stale: ["Η λίστα δεν ανανεώθηκε", "The list was not refreshed"],
  staleText: ["Βλέπεις όσα ήξερα {age}.", "You see what was known {age}."],
  again: ["Δοκιμή ξανά", "Try again"],
  found: ["{n} {n|αποτέλεσμα|αποτελέσματα}", "{n} {n|result|results}"],
  compare: ["Σύγκριση εξόδων", "Compare exits"],
  measure: ["Μέτρηση εξόδων", "Measure exits"],
  measuring: ["Μέτρηση…", "Measuring…"],
});

function Icon({ exit }: { exit: Exit }): ReactElement {
  const Shape = exit.kind === "own-server" ? Server : Globe2;
  return <Shape size={20} aria-hidden="true" />;
}

function where(place: Place | null, lang: Lang): string {
  if (!place) return noPlace(lang);
  if (place.kind === "country") return placeName(place, lang);
  const country = geoIndex.countryOf(place.id);
  return country ? `${placeName(place, lang)}, ${placeName(country, lang)}` : placeName(place, lang);
}

interface RowProps {
  app: App;
  row: Row;
  active: boolean;
  selected: boolean;
  live: boolean;
  lang: Lang;
  recommended: boolean;
  onToggle: (row: Row, open: boolean) => boolean;
}

/** One line of the list. The star and the arrow do only their own job. */
const PlaceRow = memo(function PlaceRow({ app, row, active, selected, live, lang, recommended, onToggle }: RowProps): ReactElement {
  const t = useText(T);
  const ready = useReady();
  // Without an answer from the service nobody knows which countries have an exit.
  const known = useAgent((s) => s.exits.data !== null);
  const through = useAgent((s) => row.kind === "gateway" && profileThrough(s.profiles.data, row.binding) !== null);
  const tab = active ? 0 : -1;
  if (row.kind === "exit") {
    const { exit } = row;
    const trouble = troubleOf(exit, clock().now());
    const second = recommended ? rankText(exit, lang) : where(row.place, lang);
    return (
      <div className={cx("place", row.depth === 1 && "place--inner", selected && "place--selected")}>
        <button type="button" data-row className="place__main" tabIndex={tab} aria-current={selected || undefined} onClick={() => previewExit(app, exit)}>
          <span className="place__icon" data-live={live || undefined}>
            <Icon exit={exit} />
          </span>
          <span className="place__text">
            <span className="place__name" title={exit.label}>
              {exit.label}
            </span>
            <span className="place__more">{live ? t("live") : second}</span>
          </span>
          <span className="place__side cv-num" data-trouble={trouble ?? undefined}>
            {trouble ? <CircleX size={14} aria-hidden="true" /> : null}
            {trouble ? troubleText(trouble, lang) : exit.rttMs === null ? t("unknown") : formatMs(exit.rttMs, lang)}
          </span>
        </button>
        <button
          type="button"
          className="place__star"
          tabIndex={tab}
          disabled={!ready}
          aria-pressed={exit.favorite}
          aria-label={t(exit.favorite ? "unfavorite" : "favorite", { name: exit.label })}
          onClick={() => {
            void app.actions.call(`favorite:${exit.exitId}`, "favorites.set", { exitId: exit.exitId, favorite: !exit.favorite }).then((result) => {
              if (result.ok) app.agent.patch("exits", (all) => all.map((e) => (e.exitId === exit.exitId ? { ...e, favorite: !exit.favorite } : e)));
            });
          }}
        >
          <Star size={18} aria-hidden="true" fill={exit.favorite ? "currentColor" : "none"} />
        </button>
      </div>
    );
  }
  if (row.kind === "gateway") {
    const { binding } = row;
    const second = live ? t("live") : binding.status !== "active" ? t(`gateway.${binding.status}`) : through ? exitKind({ kind: "home-gateway" }, lang) : t("noProfile");
    return (
      <div className={cx("place", selected && "place--selected")}>
        <button type="button" data-row className="place__main" tabIndex={tab} aria-current={selected || undefined} onClick={() => previewGateway(app, binding)}>
          <span className="place__icon" data-live={live || undefined}>
            <House size={20} aria-hidden="true" />
          </span>
          <span className="place__text">
            <span className="place__name" title={binding.label}>
              {binding.label}
            </span>
            <span className="place__more">{second}</span>
          </span>
        </button>
      </div>
    );
  }
  const name = placeName(row.place, lang);
  const country = row.kind === "city" && row.depth === 0 ? geoIndex.countryOf(row.place.id) : null;
  const second = row.kind === "country" ? (row.exits ? t("exits", { n: row.exits }) : known ? t("noExit") : null) : row.kind === "region" ? t("region") : country ? placeName(country, lang) : null;
  return (
    <div className={cx("place", row.depth === 1 && "place--inner", selected && "place--selected")}>
      <button
        type="button"
        data-row
        className="place__main"
        tabIndex={tab}
        aria-current={selected || undefined}
        onClick={() => previewPlace(app, row.place.id)}
      >
        <span className="place__icon">{row.kind === "country" ? <span className="place__code">{row.place.code}</span> : row.kind === "region" ? <House size={20} aria-hidden="true" /> : <MapPin size={18} aria-hidden="true" />}</span>
        <span className="place__text">
          <span className="place__name" title={name}>
            {name}
          </span>
          {second ? <span className="place__more">{second}</span> : null}
        </span>
      </button>
      {row.kind === "country" && row.expandable ? (
        <button type="button" className="place__star place__open" tabIndex={tab} aria-expanded={row.open} aria-label={t(row.open ? "close" : "open", { name })} onClick={() => onToggle(row, !row.open)}>
          <ChevronRight size={18} aria-hidden="true" />
        </button>
      ) : null}
    </div>
  );
});

const hasCities = (s: { cities: boolean }): boolean => s.cities;

export function LocationExplorer(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const exits = useAgent((s) => s.exits);
  const { tab, needs, query, exitId, placeId, profileId, recents } = useUi((s) => ({ tab: s.tab, needs: s.needs, query: s.query, exitId: s.exitId, placeId: s.placeId, profileId: s.profileId, recents: s.recents }));
  const homeLocationId = useAgent((s) => s.service.data?.preferences.homeLocationId ?? null);
  const gateway = useAgent((s) => s.gateway.data?.binding ?? null);
  const activeId = useAgent((s) => carryingExit(s) ?? carryingGateway(s));
  // The gateway is chosen through a profile, so its row follows the profile.
  const chosenGateway = useAgent((s) => s.profiles.data?.find((p) => p.profileId === profileId && viaGateway(p))?.gatewayId ?? null);
  const [opened, setOpened] = useState<ReadonlyMap<string, boolean>>(new Map());
  const cities = useStore(atlas, hasCities);
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<ListHandle>(null);
  const composing = useRef(false);

  // The map asks for the cities after the first picture. A search needs them at once.
  useEffect(() => {
    if (!cities && query) void loadCities().catch(() => undefined);
  }, [cities, query]);

  // The field keeps its own text, and only a change from elsewhere is written into it.
  // While React held the text, WebKit lost about one entry in ten that came without a
  // key press: the page had seen the letter, and then the text of before was back.
  useLayoutEffect(() => {
    if (input.current && input.current.value !== query) input.current.value = query;
  }, [query]);

  // The field shows every key at once. The list may follow a moment later.
  const wanted = useDeferredValue(query);
  const build = useCallback(
    (text: string) => {
      void cities;
      geoIndex.setExits(exits.data ?? []);
      return buildSections({ exits: exits.data ?? [], index: geoIndex, lang, tab, needs, query: text, opened, homeLocationId, gateway, recents, now: clock().now() });
    },
    [exits.data, lang, tab, needs, opened, homeLocationId, gateway, recents, cities],
  );
  const sections = useMemo(() => build(wanted), [build, wanted]);
  // Down right after a letter means the list that belongs to it, and not the one before.
  const enterSoon = useRef(false);
  useEffect(() => {
    if (!enterSoon.current || wanted !== query) return;
    enterSoon.current = false;
    list.current?.enter();
  }, [wanted, query]);

  const preview = (found: readonly Section[]): boolean => {
    const first = found[0]?.rows[0];
    if (!query.trim() || !first) return false;
    if (first.kind === "exit") previewExit(app, first.exit);
    else if (first.kind === "gateway") previewGateway(app, first.binding);
    else previewPlace(app, first.place.id);
    return true;
  };

  const toggle = useCallback((row: Row, open: boolean): boolean => {
    if (row.kind !== "country" || !row.expandable || row.open === open) return false;
    setOpened((old) => new Map(old).set(row.place.id, open));
    return true;
  }, []);

  const renderRow = useCallback(
    (row: Row, active: boolean) => {
      const id = rowTarget(row);
      const selected = row.kind === "exit" ? id === exitId : exitId === null && id === (row.kind === "gateway" && placeId === null ? chosenGateway : placeId);
      return <PlaceRow app={app} row={row} active={active} selected={selected} live={id === activeId} lang={lang} recommended={row.key.startsWith("recommended:")} onToggle={toggle} />;
    },
    [app, exitId, placeId, chosenGateway, activeId, lang, toggle],
  );

  // A choice made on the map shows in the list too, and an empty search field leads back to it,
  // or to what is in use. The card below the list has taken its room by then.
  const rows = useRef(sections);
  rows.current = sections;
  const searching = wanted.trim() !== "";
  const before = useRef<{ choice: string | null; searching: boolean }>({ choice: null, searching: false });
  useEffect(() => {
    const choice = exitId ?? placeId;
    const cleared = before.current.searching && !searching;
    const target = cleared ? (choice ?? activeId) : choice === before.current.choice ? null : choice;
    before.current = { choice, searching };
    if (target === null) return undefined;
    const frame = requestAnimationFrame(() => {
      const keysOf = (id: string): string[] => rows.current.flatMap((s) => s.rows.filter((r) => rowTarget(r) === id).map((r) => r.key));
      let keys = keysOf(target);
      const country = geoIndex.countryOf(exits.data?.find((e) => e.exitId === target)?.locationId ?? target);
      if (keys.length === 0 && country && keysOf(country.id).length > 0) {
        // Its row exists only while its country is open.
        flushSync(() => setOpened((old) => new Map(old).set(country.id, true)));
        keys = keysOf(target);
        if (keys.length === 0) keys = keysOf(country.id);
      }
      list.current?.reveal(keys);
    });
    return () => cancelAnimationFrame(frame);
  }, [exitId, placeId, searching]);

  const total = sections.reduce((sum, s) => sum + s.count, 0);
  const empty = sections.length === 0;
  const tabs = (["all", "available", "favorites"] as const).map((value) => ({ value, label: t(value) }));
  const [asking, setAsking] = useState(needs.length > 0);
  // A filter that hides something is never hidden itself.
  const asked = asking || needs.length > 0;

  return (
    <div className="places">
      <div className="places__tools" role="search">
        <div className="search">
          <Search size={18} aria-hidden="true" />
          <input
            ref={input}
            id="place-search"
            className="search__input"
            type="text"
            inputMode="search"
            aria-label={t("search")}
            placeholder={t("placeholder")}
            aria-keyshortcuts="Control+K Meta+K"
            autoComplete="off"
            spellCheck={false}
            defaultValue={query}
            onChange={(event) => {
              enterSoon.current = false;
              setQuery(app, event.target.value);
            }}
            onCompositionStart={() => {
              composing.current = true;
            }}
            onCompositionEnd={() => {
              composing.current = false;
            }}
            onKeyDown={(event) => {
              // While an input method builds a letter, its keys belong to it.
              if (composing.current || event.nativeEvent.isComposing) return;
              if (event.key === "ArrowDown") {
                if (wanted !== query) enterSoon.current = true;
                if (enterSoon.current || list.current?.enter()) event.preventDefault();
              } else if (event.key === "Enter") {
                event.preventDefault();
                // The list may still be one key behind. Enter answers what the field says now.
                if (preview(build(query)) || geoIndex.hasCities) return;
                // Right after the start the city names may still be on their way.
                void loadCities().then(() => {
                  if (app.ui.get().query === query) preview(build(query));
                }, () => undefined);
              } else if (event.key === "Escape" && query) {
                event.preventDefault();
                event.stopPropagation();
                setQuery(app, "");
              }
            }}
          />
          {query ? (
            <IconButton
              label={t("clear")}
              icon={<X size={18} aria-hidden="true" />}
              onClick={() => {
                setQuery(app, "");
                input.current?.focus();
              }}
            />
          ) : null}
        </div>
        <div className="places__filters">
          <Segmented<PlaceTab> label={t("filter")} name="places" className="places__tabs" value={tab} choices={tabs} onChange={(value) => app.ui.set({ tab: value })} />
          <IconButton label={t("needs")} aria-expanded={asked} aria-controls="place-needs" icon={<SlidersHorizontal size={18} aria-hidden="true" />} onClick={() => (asked ? (setAsking(false), app.ui.set({ needs: [] })) : setAsking(true))} />
        </div>
        <Needs id="place-needs" hidden={!asked} value={needs} onChange={(next) => app.ui.set({ needs: next })} />
        <p className="cv-hidden" role="status">
          {query ? t("found", { n: total }) : needs.length ? t("fitting", { n: passing(exits.data ?? [], { tab, needs, now: clock().now() }).length }) : ""}
        </p>
      </div>
      <ListNotice app={app} />
      {empty ? (
        <div className="places__empty">
          <NoPlaces app={app} tab={tab} asked={needs.length > 0} query={query} loading={exits.data === null && exits.error === null} />
        </div>
      ) : (
        <AccessibleLocationList<Row>
          ref={list}
          label={t("list")}
          sections={sections}
          title={(section) => t(section.id === "countries" && exits.data === null ? "group.all" : `group.${(section as Section).id}`)}
          countText={(section) => (query && section.rows.length < section.count ? t("shown", { shown: section.rows.length, n: section.count }) : String(section.count))}
          renderRow={renderRow}
          onExpand={toggle}
          onLeave={() => input.current?.focus()}
        />
      )}
    </div>
  );
}

const NEEDS: readonly ExitNeed[] = ["ipv6", "dns", "address"];

function Needs({ id, hidden, value, onChange }: { id: string; hidden: boolean; value: readonly ExitNeed[]; onChange: (next: ExitNeed[]) => void }): ReactElement {
  const t = useText(T);
  return (
    <fieldset id={id} className="needs" hidden={hidden} aria-describedby={`${id}-hint`}>
      <legend className="cv-hidden">{t("needs")}</legend>
      {NEEDS.map((need) => (
        <label key={need} className="needs__item">
          <input type="checkbox" checked={value.includes(need)} onChange={(event) => onChange(NEEDS.filter((one) => (one === need ? event.target.checked : value.includes(one))))} />
          <span>
            <Check size={14} aria-hidden="true" />
            {t(`need.${need}`)}
          </span>
        </label>
      ))}
      <p id={`${id}-hint`}>{t("needsHint")}</p>
    </fieldset>
  );
}

/** A refresh that failed says so. The old list stays, with its age. */
function ListNotice({ app }: { app: App }): ReactElement | null {
  const t = useText(T);
  const lang = useLang();
  const { error, at, data } = useAgent((s) => s.exits);
  const linked = useReady();
  const favorite = useFailureOf("favorite:");
  if (favorite) return <Alert className="places__notice" tone="bad" live="alert" title={errorText(favorite, lang).title}>{errorText(favorite, lang).next}</Alert>;
  if (data === null && error === null && !linked) {
    return (
      <Alert className="places__notice" tone="neutral" title={t("waiting")}>
        {t("waitingText")}
      </Alert>
    );
  }
  if (!error) return null;
  return (
    <Alert
      className="places__notice"
      tone="wait"
      title={t(data ? "stale" : "failed")}
      actions={<Button onClick={() => void app.agent.load("exits")}>{t("again")}</Button>}
    >
      {data && at ? t("staleText", { age: formatAge(new Date(at).toISOString(), clock().now(), lang) }) : errorText(error, lang).next}
    </Alert>
  );
}

const useFailureOf = (prefix: string): ApiError | null =>
  useStore(useApp().actions.store, (s) => Object.entries(s.failures).find(([name]) => name.startsWith(prefix))?.[1] ?? null);

function NoPlaces({ app, tab, asked, query, loading }: { app: App; tab: PlaceTab; asked: boolean; query: string; loading: boolean }): ReactElement {
  const t = useText(T);
  const some = useAgent((s) => (s.exits.data?.length ?? 0) > 0);
  if (loading) return <Skeleton label={t("loading")} rows={5} />;
  const add = (
    <Button variant="primary" icon={<Plus size={16} aria-hidden="true" />} onClick={() => openDialog(app, { kind: "exit-add" })}>
      {t("add")}
    </Button>
  );
  const clear = <Button onClick={() => app.ui.set({ tab: "all", needs: [], query: "" })}>{t("clearFilters")}</Button>;
  if (asked && some) {
    return (
      <EmptyState compact title={t("noneFits")} actions={clear}>
        {t("needsHint")}
      </EmptyState>
    );
  }
  if (tab === "favorites" && !query) {
    return (
      <EmptyState compact title={t("noFavorites")}>
        {t("noFavoritesText")}
      </EmptyState>
    );
  }
  if (tab === "available" && !query && some) {
    return (
      <EmptyState compact title={t("noneNow")} actions={<Button onClick={() => app.ui.set({ tab: "all" })}>{t("showAll")}</Button>}>
        {t("noneNowText")}
      </EmptyState>
    );
  }
  if (tab === "available") {
    return (
      <EmptyState
        compact
        title={t(query ? "noAvailable" : "noExits")}
        actions={
          <>
            {add}
            {query ? clear : null}
          </>
        }
      >
        {t("noAvailableText")}
      </EmptyState>
    );
  }
  return (
    <EmptyState compact title={t("noResults", { query })} actions={clear}>
      {t("noResultsText")}
    </EmptyState>
  );
}

/** Opens the exits compared in words. */
export function CompareButton(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const ready = useReady();
  const some = useAgent((s) => (s.exits.data?.length ?? 0) > 0);
  return <IconButton label={t("compare")} icon={<Scale size={20} aria-hidden="true" />} disabled={!ready || !some} onClick={() => openDialog(app, { kind: "exit-compare" })} />;
}

/** Asks the service to time every exit. Nothing is measured without this press. */
export function MeasureButton(): ReactElement {
  const app = useApp();
  const t = useText(T);
  const lang = useLang();
  const ready = useReady();
  const pending = usePending("measure");
  const failure = useFailure("measure");
  const running = useAgent((s) => Object.values(s.operations).some((o) => o.type === "exit-measure" && o.result === "pending"));
  return (
    <IconButton
      label={failure ? errorText(failure, lang).title : t(pending || running ? "measuring" : "measure")}
      icon={<Gauge size={20} aria-hidden="true" />}
      disabled={!ready || pending || running}
      onClick={() => void app.actions.call("measure", "exits.measure", {})}
    />
  );
}
