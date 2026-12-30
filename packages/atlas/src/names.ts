import type { City, Country, Lang } from "./catalog";
import { toVec, type LonLat, type Vec3 } from "./geo";

/** A name written on the map itself. */
export interface MapName {
  readonly kind: Country["kind"] | City["kind"];
  readonly text: string;
  readonly point: LonLat;
  readonly vector: Vec3;
  /** Pixels for one degree of the map. The name is there from this scale on. */
  readonly from: number;
}

/** Half of a country has to be this long on the screen before the country gets its name. */
const ROOM = 44;
/** About half of a letter of a country, with some land left around the name. */
const LETTER = 3.6;
/** From here on a small country has its name too. */
const SMALL = 20;
/** One that is hardly more than a town, in degrees, and when its name comes. Rome is more use on a map than the Vatican. */
const [TINY, TINY_FROM] = [0.55, 28];
/** The same for cities, by their rank. A smaller city waits until the map is closer. */
const CITIES = [11, 13, 16, 20, 27, 32, 38, 46] as const;

/**
 * Every name that the map can show, the most important first: countries, then
 * cities and tiny countries, and each time the ones for a view from far away
 * before the others. Two names that want the same room get it in this order, so
 * the winner stays the same while the Earth turns. The words are those of the
 * list.
 */
export function mapNames(countries: readonly Country[], cities: readonly City[], lang: Lang): MapName[] {
  const name = (place: Country | City, from: number): MapName => ({ kind: place.kind, text: place[lang], point: place.point, vector: toVec(place.point), from });
  const large = countries.filter((country) => country.radius >= TINY);
  const tiny = countries.filter((country) => country.radius < TINY);
  const order = (names: MapName[]): MapName[] => names.sort((a, b) => a.from - b.from);
  return [
    ...order(large.map((country) => name(country, Math.min(SMALL, Math.max(ROOM, country[lang].length * LETTER) / country.radius)))),
    ...order([...cities.map((city) => name(city, CITIES[Math.min(city.rank, CITIES.length - 1)]!)), ...tiny.map((country) => name(country, TINY_FROM))]),
  ];
}
