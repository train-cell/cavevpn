import { validPoint, type LonLat } from "./geo.ts";

export type Lang = "el" | "en";
export type Region = "europe" | "asia" | "africa" | "oceania" | "antarctica" | "north-america" | "south-america" | "ocean";

export interface Country {
  readonly kind: "country";
  readonly id: string;
  /** ISO 3166-1 alpha-2, or XK. */
  readonly code: string;
  readonly el: string;
  readonly en: string;
  readonly point: LonLat;
  readonly region: Region;
  /** Half of the size of the main land, in degrees. Used to choose a zoom. */
  readonly radius: number;
}

export interface City {
  readonly kind: "city";
  readonly id: string;
  readonly code: string;
  readonly countryId: string;
  readonly el: string;
  readonly en: string;
  readonly point: LonLat;
  /** 0 is the largest. */
  readonly rank: number;
  readonly capital: boolean;
}

export type Place = Country | City;

export const placeName = (place: Pick<Place, "el" | "en">, lang: Lang): string => place[lang];

/** Best kind of match a query has with one entry. Lower is better. */
export const MATCH = { exact: 0, name: 1, alias: 2, word: 3, inside: 4 } as const;
export type MatchClass = (typeof MATCH)[keyof typeof MATCH];

/**
 * A list of folded names, one line per entry and names separated by "|". The
 * pack builder writes it, so a search is a plain scan of one string and no
 * object is created for entries that do not match.
 */
export class KeyIndex {
  private readonly starts: Uint32Array;

  constructor(private readonly text: string) {
    const starts: number[] = [];
    for (let at = 0; at < text.length; ) {
      starts.push(at);
      const next = text.indexOf("\n", at);
      if (next < 0) break;
      at = next + 1;
    }
    this.starts = Uint32Array.from(starts);
  }

  get size(): number {
    return this.starts.length;
  }

  /** Calls `found` once for each matching line, with its best match class. */
  scan(query: string, found: (line: number, match: MatchClass) => void): void {
    if (!query) return;
    const { text, starts } = this;
    const minimumInside = query.length >= 3;
    let line = 0;
    let at = text.indexOf(query);
    while (at >= 0) {
      let low = line;
      let high = starts.length - 1;
      while (low < high) {
        const middle = (low + high + 1) >> 1;
        if (starts[middle]! <= at) low = middle;
        else high = middle - 1;
      }
      line = low;
      const start = starts[line]!;
      const end = line + 1 < starts.length ? starts[line + 1]! - 1 : text.length;
      let best: MatchClass | 9 = 9;
      while (at >= 0 && at < end) {
        const before = at === start ? "|" : text[at - 1];
        const after = text[at + query.length];
        let match: MatchClass | 9 = 9;
        if (before === "|") {
          if (after === "|" || after === "\n" || after === undefined) match = MATCH.exact;
          else {
            let names = 0;
            for (let i = start; i < at; i++) if (text[i] === "|") names++;
            match = names < 2 ? MATCH.name : MATCH.alias;
          }
        } else if (before === " ") match = MATCH.word;
        else if (minimumInside) match = MATCH.inside;
        if (match < best) best = match;
        if (best === MATCH.exact) break;
        at = text.indexOf(query, at + 1);
      }
      if (best !== 9) found(line, best);
      at = text.indexOf(query, end);
    }
  }
}

export interface PlaceTable<T extends Place> {
  readonly places: readonly T[];
  readonly keys: KeyIndex;
}

function parse<T extends Place>(text: string, read: (cells: string[], point: LonLat) => T): PlaceTable<T> {
  const cut = text.indexOf("\n\n");
  if (cut < 0) throw new Error("place table has no search keys");
  const places = text
    .slice(0, cut)
    .split("\n")
    .map((line) => {
      const cells = line.split("\t");
      const point = validPoint(Number(cells[3]), Number(cells[4]));
      if (!point || !cells[0] || !cells[1] || !cells[2]) throw new Error("broken place row");
      return read(cells, point);
    });
  const keys = new KeyIndex(text.slice(cut + 2).trimEnd());
  if (keys.size !== places.length) throw new Error("place table and search keys differ");
  return { places, keys };
}

export const parseCountries = (text: string): PlaceTable<Country> =>
  parse(text, (c, point) => ({
    kind: "country",
    id: c[0]!,
    code: c[0]!.slice(8).toUpperCase(),
    el: c[1]!,
    en: c[2]!,
    point,
    region: c[5] as Region,
    radius: Number(c[6]),
  }));

export const parseCities = (text: string): PlaceTable<City> =>
  parse(text, (c, point) => {
    const code = c[0]!.slice(5, 7);
    return {
      kind: "city",
      id: c[0]!,
      code: code.toUpperCase(),
      countryId: `country-${code}`,
      el: c[1]!,
      en: c[2]!,
      point,
      rank: Number(c[5]),
      capital: c[6] === "1",
    };
  });
