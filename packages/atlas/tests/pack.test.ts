import crypto from "node:crypto";
import fs from "node:fs";
import { describe, expect, it } from "vitest";
import {
  CountryPicker, decodeGeo, GeoIndex, LAKE_SLOT, LINE, normalizeName, parseCities, parseCountries, toDegLat, toDegLon,
} from "../src/index";

const file = (name: string) => fs.readFileSync(new URL(`../pack/${name}`, import.meta.url));
const buffer = (name: string) => {
  const body = file(name);
  return body.buffer.slice(body.byteOffset, body.byteOffset + body.byteLength) as ArrayBuffer;
};
const manifest = JSON.parse(file("manifest.json").toString("utf8"));
const countries = parseCountries(file("countries.txt").toString("utf8"));
const cities = parseCities(file("cities.txt").toString("utf8"));

describe("pack", () => {
  it("matches its manifest", () => {
    for (const [name, entry] of Object.entries<{ sha256: string; bytes: number }>(manifest.files)) {
      const body = file(name);
      expect(body.length, name).toBe(entry.bytes);
      expect(crypto.createHash("sha256").update(body).digest("hex"), name).toBe(entry.sha256);
    }
  });

  it("covers every region that the Unicode data of the runtime knows", () => {
    // An index that does not come from the same source as the pack.
    const names = new Intl.DisplayNames("en", { type: "region", fallback: "none" });
    const known: string[] = [];
    for (let a = 65; a <= 90; a++)
      for (let b = 65; b <= 90; b++) {
        const code = String.fromCharCode(a, b);
        // Withdrawn codes (YU, SU, AN) are replaced or have no modern form.
        const current = Intl.getCanonicalLocales(`und-${code}`)[0]!.endsWith(code);
        if (current && names.of(code)) known.push(code);
      }
    const ours = new Set(countries.places.map((c) => c.code));
    // Not in ISO 3166-1 today: groupings, reserved, withdrawn and test codes.
    const outside = new Set(["AC", "CP", "CQ", "DG", "EA", "EU", "EZ", "IC", "QO", "TA", "UN", "XA", "XB", "ZZ", "AN", "CS", "YU"]);
    expect(known.filter((code) => !ours.has(code) && !outside.has(code))).toEqual([]);
    expect(ours.size).toBe(250);
  });

  it("has a Greek and an English name and a real position for every place", () => {
    const ids = new Set<string>();
    for (const place of [...countries.places, ...cities.places]) {
      expect(ids.has(place.id), place.id).toBe(false);
      ids.add(place.id);
      expect(place.el.length > 0 && place.en.length > 0, place.id).toBe(true);
      expect(Math.abs(place.point[0]) <= 180 && Math.abs(place.point[1]) <= 90, place.id).toBe(true);
    }
    for (const country of countries.places) expect(country.el, country.id).toMatch(/[Α-Ωα-ω]/);
    for (const city of cities.places) expect(ids.has(city.countryId), city.id).toBe(true);
  });

  it.each(["geo-110m.bin", "geo-50m.bin"])("%s holds consistent geometry", (name) => {
    const pack = decodeGeo(buffer(name));
    const points = pack.meshPoints.length / 4;
    let highest = 0;
    for (const i of pack.meshIndex) if (i > highest) highest = i;
    expect(highest).toBeLessThan(points);
    expect(pack.ringStart[pack.ringSlot.length]).toBe(pack.ringPoints.length / 2);
    // No triangle may cross the date line: it would cover the whole map.
    for (let i = 0; i < pack.meshIndex.length; i += 3) {
      const lon = [0, 1, 2].map((k) => toDegLon(pack.meshPoints[pack.meshIndex[i + k]! * 4]!));
      if (Math.max(...lon) - Math.min(...lon) > 60) {
        const lat = [0, 1, 2].map((k) => Math.abs(toDegLat(pack.meshPoints[pack.meshIndex[i + k]! * 4 + 1]!)));
        expect(Math.min(...lat), `triangle ${i}`).toBeGreaterThan(60);
      }
    }
    // Neither may a line, and the seam of the flat map is not a coast.
    for (let i = 0; i + 4 < pack.linePoints.length; i += 4) {
      if (pack.linePoints[i + 2] === LINE.end) continue;
      const [a, b] = [toDegLon(pack.linePoints[i]!), toDegLon(pack.linePoints[i + 4]!)];
      expect(Math.abs(a - b)).toBeLessThan(180);
      expect(Math.abs(a) > 179.995 && Math.abs(b) > 179.995).toBe(false);
    }
  });

  it("refuses a damaged pack", () => {
    const good = buffer("geo-110m.bin");
    expect(() => decodeGeo(good.slice(0, 20))).toThrow();
    expect(() => decodeGeo(good.slice(0, good.byteLength - 8))).toThrow();
    const wrong = good.slice(0);
    new Uint32Array(wrong)[0] = 1;
    expect(() => decodeGeo(wrong)).toThrow();
    const lying = good.slice(0);
    new Uint32Array(lying)[3] = 0x7ffffff0;
    expect(() => decodeGeo(lying)).toThrow();
    expect(() => parseCountries("country-gr\tΕλλάδα\tGreece\tx\ty\n\nελλαδα\n")).toThrow();
  });
});

describe("country under a point", () => {
  const picker = new CountryPicker(decodeGeo(buffer("geo-50m.bin")));
  it.each([
    ["Athens", [23.72, 38.1], "GR"],
    ["Nicosia", [33.3, 35.0], "CY"],
    ["north of Nicosia", [33.4, 35.3], "CY"],
    ["Paris", [2.35, 48.85], "FR"],
    ["Lesotho, inside South Africa", [28.3, -29.5], "LS"],
    ["South Africa next to Lesotho", [26.2, -28.5], "ZA"],
    ["Fiji, west of the date line", [178, -17.8], "FJ"],
    ["Chukotka, east of the date line", [-175, 66.5], "RU"],
    ["South Pole", [10, -89], "AQ"],
    ["Gulf of Guinea at 0,0", [0, 0], null],
    ["Mediterranean", [18, 35], null],
  ] as const)("%s", (_name, point, code) => {
    expect(picker.at(point)).toBe(code);
  });
  it("does not select a lake", () => {
    expect(LAKE_SLOT).toBe(255);
    expect(picker.at([33, -1])).not.toBe("KE");
  });
});

describe("search", () => {
  const index = new GeoIndex(countries);
  index.addCities(cities);
  const first = (query: string, lang: "el" | "en" = "el") => index.search(query, lang).hits[0]?.id;

  it("ignores case, accents, final sigma and punctuation", () => {
    expect(normalizeName("  ΆΪ-Γιάννης, Xi'an ")).toBe("αι γιαννησ xian");
    for (const query of ["Αθηνα", "ΑΘΗΝΑ", "Αθήνα", "αθήνα", "Athens", "athina", " athens "]) {
      expect(first(query), query).toBe("city-gr-athens");
    }
  });

  it("finds every country by its Greek name, its English name and without accents", () => {
    for (const country of countries.places) {
      for (const query of [country.el, country.en, normalizeName(country.el), country.en.toUpperCase()]) {
        const hits = index.search(query, "el").hits.map((h) => h.id);
        expect(hits.slice(0, 4), `${country.id} for ${query}`).toContain(country.id);
      }
    }
  });

  it("finds other spellings", () => {
    expect(first("USA")).toBe("country-us");
    expect(first("ΗΠΑ")).toBe("country-us");
    expect(first("Holland")).toBe("country-nl");
    expect(first("Deutschland")).toBe("country-de");
    expect(first("Κάτω Χώρες")).toBe("country-nl");
    expect(first("zurich")).toBe("city-ch-zurich");
    expect(first("Φραγκφούρτη")).toBe("city-de-frankfurt");
  });

  it("keeps the documented order and repeats it", () => {
    const a = index.search("γε", "el").hits;
    const b = index.search("γε", "el").hits;
    expect(b).toEqual(a);
    const classes = a.map((h) => h.match);
    expect(classes).toEqual([...classes].sort((x, y) => x - y));
    expect(a[0]!.match).toBe(1);
  });

  it("gives the place, then its exits, then longer names, and finds the place without any", () => {
    index.setExits([
      { exitId: "x-2", label: "Server", locationId: "city-gr-athens" },
      { exitId: "x-1", label: "Αθηναϊκός", locationId: null },
    ]);
    expect(index.search("Αθηνα", "el").hits.slice(0, 3).map((h) => h.id)).toEqual(["city-gr-athens", "x-2", "x-1"]);
    expect(first("Server")).toBe("x-2");
    expect(index.exitsIn("country-gr")).toEqual(["x-2"]);
    index.setExits([]);
    expect(first("Αθηνα")).toBe("city-gr-athens");
    expect(index.exitsIn("country-gr")).toEqual([]);
  });

  it("works with countries only, before the cities have loaded", () => {
    const early = new GeoIndex(countries);
    early.setExits([{ exitId: "x", label: "Server", locationId: "city-gr-athens" }]);
    expect(early.search("Ελλαδα", "el").hits.map((h) => h.id)).toEqual(["country-gr", "x"]);
    expect(early.exitsIn("country-gr")).toEqual(["x"]);
    expect(early.pointOf("city-gr-athens")).toBeNull();
  });

  it("answers in a few milliseconds with 1,000 exits", () => {
    index.setExits(Array.from({ length: 1000 }, (_, i) => ({ exitId: `x-${i}`, label: `Έξοδος ${i}`, locationId: cities.places[i]!.id })));
    index.search("α", "el");
    const queries = ["α", "αθ", "san", "s", "ne", "γερμ", "έξοδος 9", "xyz", "νέα", "port"];
    const times = Array.from({ length: 100 }, (_, i) => {
      const start = performance.now();
      index.search(queries[i % queries.length]!, i % 2 ? "el" : "en");
      return performance.now() - start;
    }).sort((x, y) => x - y);
    expect(times[94]!).toBeLessThan(16);
    index.setExits([]);
  });
});
