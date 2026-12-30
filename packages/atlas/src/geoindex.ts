import { KeyIndex, MATCH, type City, type Country, type Lang, type MatchClass, type Place, type PlaceTable } from "./catalog";
import type { LonLat } from "./geo";
import { mapNames, type MapName } from "./names";
import { normalizeName } from "./normalize";

/** What the index needs to know about an exit. It never sees addresses or keys. */
export interface IndexedExit {
  readonly exitId: string;
  readonly label: string;
  readonly locationId: string | null;
}

export type SearchHit =
  | { readonly kind: "exit"; readonly id: string; readonly match: MatchClass }
  | { readonly kind: "country"; readonly id: string; readonly match: MatchClass; readonly place: Country }
  | { readonly kind: "city"; readonly id: string; readonly match: MatchClass; readonly place: City };

const KIND_ORDER = { exit: 0, country: 1, city: 2, exitOfPlace: 3 } as const;

/**
 * Places and the exits of this installation, kept apart: an exit points to a
 * place by ID, and a place exists whether or not an exit is there.
 */
export class GeoIndex {
  private readonly byId = new Map<string, Place>();
  private readonly cities = new Map<string, City[]>();
  private cityTable: PlaceTable<City> | null = null;
  private exits: readonly IndexedExit[] = [];
  private exitKeys: KeyIndex | null = null;
  private exitsAt = new Map<string, string[]>();
  private readonly sorted = new Map<Lang, readonly Country[]>();
  private readonly collators = new Map<Lang, Intl.Collator>();
  private readonly written = new Map<Lang, readonly MapName[]>();

  constructor(private readonly countryTable: PlaceTable<Country>) {
    for (const country of countryTable.places) this.byId.set(country.id, country);
  }

  get hasCities(): boolean {
    return this.cityTable !== null;
  }

  /** Cities arrive after the first screen. Everything works without them. */
  addCities(table: PlaceTable<City>): void {
    this.cityTable = table;
    this.written.clear();
    for (const city of table.places) {
      this.byId.set(city.id, city);
      const list = this.cities.get(city.countryId);
      if (list) list.push(city);
      else this.cities.set(city.countryId, [city]);
    }
    this.setExits(this.exits);
  }

  setExits(exits: readonly IndexedExit[]): void {
    this.exits = exits;
    this.exitKeys = null;
    this.exitsAt = new Map();
    for (const exit of exits) {
      const country = this.countryOf(exit.locationId);
      if (!country) continue;
      const list = this.exitsAt.get(country.id);
      if (list) list.push(exit.exitId);
      else this.exitsAt.set(country.id, [exit.exitId]);
    }
  }

  place(id: string | null | undefined): Place | null {
    return (id && this.byId.get(id)) || null;
  }

  countryOf(id: string | null | undefined): Country | null {
    const place = this.place(id);
    if (!place) {
      // A city that has not loaded yet still names its country.
      const code = id?.match(/^city-([a-z]{2})-/)?.[1];
      const country = code ? this.byId.get(`country-${code}`) : undefined;
      return country?.kind === "country" ? country : null;
    }
    return place.kind === "country" ? place : ((this.byId.get(place.countryId) as Country | undefined) ?? null);
  }

  countryByCode(code: string): Country | null {
    return this.countryOf(`country-${code.toLowerCase()}`);
  }

  citiesOf(countryId: string): readonly City[] {
    return this.cities.get(countryId) ?? [];
  }

  exitsIn(countryId: string): readonly string[] {
    return this.exitsAt.get(countryId) ?? [];
  }

  collator(lang: Lang): Intl.Collator {
    let collator = this.collators.get(lang);
    if (!collator) this.collators.set(lang, (collator = new Intl.Collator(lang, { sensitivity: "base", numeric: true })));
    return collator;
  }

  countries(lang: Lang): readonly Country[] {
    let list = this.sorted.get(lang);
    if (!list) {
      const collator = this.collator(lang);
      list = [...this.countryTable.places].sort((a, b) => collator.compare(a[lang], b[lang]));
      this.sorted.set(lang, list);
    }
    return list;
  }

  /** What the map can write, countries alone until the cities are there. */
  names(lang: Lang): readonly MapName[] {
    let names = this.written.get(lang);
    if (!names) this.written.set(lang, (names = mapNames(this.countryTable.places, this.cityTable?.places ?? [], lang)));
    return names;
  }

  private keysOfExits(): KeyIndex {
    if (!this.exitKeys) {
      const lines = this.exits.map((exit) => {
        const place = this.place(exit.locationId);
        const country = this.countryOf(exit.locationId);
        const names = [exit.label, exit.label];
        if (place) names.push(place.el, place.en);
        if (country && country !== place) names.push(country.el, country.en);
        return names.map((name) => normalizeName(name)).join("|") || " ";
      });
      this.exitKeys = new KeyIndex(lines.join("\n"));
    }
    return this.exitKeys;
  }

  /**
   * Order: exact name, start of the name, start of another spelling, start of a
   * later word, inside a word. The exact name of a place gives the place and then
   * its exits. Other equal matches put exits first, then countries,
   * then larger cities, then the alphabet of the language, then the ID. The
   * same query therefore always gives the same order.
   */
  search(text: string, lang: Lang, limit = 200): { hits: SearchHit[]; total: number } {
    const query = normalizeName(text);
    if (!query) return { hits: [], total: 0 };
    const found: { score: number; hit: SearchHit; name: string }[] = [];
    if (this.exits.length) {
      this.keysOfExits().scan(query, (line, match) => {
        const exit = this.exits[line]!;
        // "Japan" is the exact name of the country and not of an exit in it, so
        // the country comes first and its exits right after it.
        const throughPlace = match === MATCH.exact && normalizeName(exit.label) !== query;
        found.push({ score: match * 100 + (throughPlace ? KIND_ORDER.exitOfPlace * 20 : 0), hit: { kind: "exit", id: exit.exitId, match }, name: exit.label });
      });
    }
    this.countryTable.keys.scan(query, (line, match) => {
      const place = this.countryTable.places[line]!;
      found.push({ score: match * 100 + KIND_ORDER.country * 20, hit: { kind: "country", id: place.id, match, place }, name: place[lang] });
    });
    this.cityTable?.keys.scan(query, (line, match) => {
      const place = this.cityTable!.places[line]!;
      found.push({ score: match * 100 + KIND_ORDER.city * 20 + place.rank, hit: { kind: "city", id: place.id, match, place }, name: place[lang] });
    });
    const total = found.length;
    const collator = this.collator(lang);
    // Comparing names is the slow part, so the numeric score cuts the list first.
    let kept = found;
    if (total > limit) {
      const count = new Uint32Array(700);
      for (const f of found) count[f.score]!++;
      let sum = 0;
      let edge = 0;
      while (sum < limit) sum += count[edge++]!;
      kept = found.filter((f) => f.score < edge);
    }
    kept.sort((a, b) => a.score - b.score || collator.compare(a.name, b.name) || (a.hit.id < b.hit.id ? -1 : 1));
    return { hits: kept.slice(0, limit).map((f) => f.hit), total };
  }

  /** Middle of a place, or null when it is unknown. Unknown never becomes 0,0. */
  pointOf(id: string | null | undefined): LonLat | null {
    return this.place(id)?.point ?? null;
  }
}
