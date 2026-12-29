import type { City, Country, GeoIndex, Place } from "@cavevpn/atlas";
import type { Exit } from "@cavevpn/contracts";
import type { Lang } from "@cavevpn/ui";
import { recommended } from "../state/connection";
import type { PlaceTab } from "../state/ui";

export type SectionId = "recommended" | "home" | "favorites" | "recent" | "available" | "unplaced" | "countries" | "results";

export type Row =
  | { key: string; kind: "exit"; exit: Exit; place: Place | null; depth: 0 | 1 }
  | { key: string; kind: "country"; place: Country; exits: number; open: boolean; expandable: boolean; depth: 0 }
  | { key: string; kind: "city"; place: City; depth: 0 | 1 }
  | { key: string; kind: "region"; place: Place; depth: 0 };

export interface Section {
  id: SectionId;
  /** How many entries the group has, without the rows that a country opened. */
  count: number;
  rows: Row[];
}

export interface SectionInput {
  exits: readonly Exit[];
  index: GeoIndex;
  lang: Lang;
  tab: PlaceTab;
  query: string;
  /** Countries that the person opened or closed. The rest follow the default. */
  opened: ReadonlyMap<string, boolean>;
  homeLocationId: string | null;
  recents: readonly string[];
  now: number;
}

export const isUsable = (exit: Exit, now: number): boolean => exit.enabled && !(exit.validUntil && Date.parse(exit.validUntil) <= now);

/** Few exits need no extra click to be seen. */
const OPEN_BY_DEFAULT = 12;

/**
 * The whole list as data. Rows are found by ID in every step, so a refresh or
 * another order never moves the selection to a neighbour.
 */
export function buildSections(input: SectionInput): Section[] {
  const { index, lang, tab, query, opened, now } = input;
  const collator = index.collator(lang);
  const exits = input.exits
    .filter((exit) => (tab === "available" ? isUsable(exit, now) : tab === "favorites" ? exit.favorite : true))
    .sort((a, b) => collator.compare(a.label, b.label) || (a.exitId < b.exitId ? -1 : 1));
  const row = (section: SectionId, exit: Exit, depth: 0 | 1 = 0): Row => ({ key: `${section}:${exit.exitId}`, kind: "exit", exit, place: index.place(exit.locationId) ?? index.countryOf(exit.locationId), depth });

  if (query.trim()) {
    const byId = new Map(exits.map((exit) => [exit.exitId, exit]));
    const { hits, total } = index.search(query, lang, 300);
    const rows: Row[] = [];
    let hidden = 0;
    for (const hit of hits) {
      if (hit.kind === "exit") {
        const exit = byId.get(hit.id);
        if (exit) rows.push(row("results", exit));
        else hidden++;
      } else if (tab !== "all") hidden++;
      else if (hit.kind === "country") rows.push(country("results", hit.place, index.exitsIn(hit.place.id).length));
      else rows.push({ key: `results:${hit.id}`, kind: "city", place: hit.place, depth: 0 });
    }
    // Outside of "all" only exits count, and every one of them is in the list.
    if (rows.length === 0) return [];
    return [{ id: "results", count: tab === "all" ? total - hidden : rows.length, rows }];
  }

  function country(section: SectionId, place: Country, count: number, open = false, expandable = false): Extract<Row, { kind: "country" }> {
    return { key: `${section}:${place.id}`, kind: "country", place, exits: count, open, expandable, depth: 0 };
  }

  const sections: Section[] = [];
  const push = (id: SectionId, rows: Row[], count = rows.length): void => {
    if (rows.length) sections.push({ id, rows, count });
  };

  if (tab === "favorites") {
    push("favorites", exits.map((exit) => row("favorites", exit)));
    return sections;
  }

  const best = recommended(exits);
  if (best) push("recommended", [row("recommended", best)]);

  const home: Row[] = exits.filter((exit) => exit.kind === "home-gateway").map((exit) => row("home", exit));
  const region = tab === "all" ? index.place(input.homeLocationId) : null;
  if (region) home.push({ key: `home:${region.id}`, kind: "region", place: region, depth: 0 });
  push("home", home);

  const favorites = exits.filter((exit) => exit.favorite);
  push("favorites", favorites.map((exit) => row("favorites", exit)));

  if (exits.length > OPEN_BY_DEFAULT) {
    const seen = new Set([best?.exitId, ...favorites.map((exit) => exit.exitId)]);
    const recent = input.recents.filter((id) => !seen.has(id)).flatMap((id) => exits.find((exit) => exit.exitId === id) ?? []);
    push("recent", recent.map((exit) => row("recent", exit)));
  }

  const inCountry = new Map<string, Exit[]>();
  const unplaced: Exit[] = [];
  for (const exit of exits) {
    const place = index.countryOf(exit.locationId);
    // The gateway at home stands under "home", with or without a place.
    if (!place) {
      if (exit.kind !== "home-gateway") unplaced.push(exit);
    } else inCountry.set(place.id, [...(inCountry.get(place.id) ?? []), exit]);
  }
  const available: Row[] = [];
  const openAll = exits.length <= OPEN_BY_DEFAULT;
  const others: Row[] = [];
  let otherCount = 0;
  for (const place of index.countries(lang)) {
    const own = inCountry.get(place.id);
    if (own) {
      const open = opened.get(place.id) ?? openAll;
      available.push(country("available", place, own.length, open, true));
      if (open) available.push(...own.map((exit) => row("available", exit, 1)));
    } else if (tab === "all") {
      otherCount++;
      const cities = index.citiesOf(place.id);
      const open = cities.length > 0 && opened.get(place.id) === true;
      others.push(country("countries", place, 0, open, cities.length > 0));
      if (open) others.push(...cities.map((city): Row => ({ key: `countries:${city.id}`, kind: "city", place: city, depth: 1 })));
    }
  }
  push("available", available, inCountry.size);
  push("unplaced", unplaced.map((exit) => row("unplaced", exit)));
  push("countries", others, otherCount);
  return sections;
}

/** The place or the exit that a row stands for. */
export const rowTarget = (row: Row): string => (row.kind === "exit" ? row.exit.exitId : row.place.id);
