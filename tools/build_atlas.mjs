#!/usr/bin/env node
/**
 * Builds the offline atlas in packages/atlas/pack from Natural Earth.
 *
 *   node tools/build_atlas.mjs --fetch   download the sources first (about 60 MB)
 *   node tools/build_atlas.mjs           build from the local copy
 *   node tools/build_atlas.mjs --check   build in memory and compare with the pack
 *
 * Every source is pinned by SHA-256, so the same sources always give the same
 * pack. The app never downloads map data.
 */
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import { normalizeName, slugify } from "../packages/atlas/src/normalize.ts";
import { angularDistance } from "../packages/atlas/src/geo.ts";
import { GEO_MAGIC, GEO_SCALE, LAKE_SLOT, LINE, NEUTRAL_SLOT } from "../packages/atlas/src/pack.ts";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const ATLAS = path.join(ROOT, "packages", "atlas");
const PACK = path.join(ATLAS, "pack");
const SOURCES = path.join(ATLAS, "node_modules", ".cache", "natural-earth");
const earcut = createRequire(path.join(ATLAS, "package.json"))("earcut").default;

const VERSION = "2026.12.29";
const VECTOR = "https://raw.githubusercontent.com/nvkelso/natural-earth-vector/v5.1.2/geojson/";
const RASTER = "https://naciscdn.org/naturalearth/50m/raster/";
const INPUTS = {
  "ne_50m_admin_0_countries.geojson": [VECTOR, "3e458fc036ad0a66411f2c1e6cac49c5d7bfb81cb1123bc513b22511a2b7fdeb"],
  "ne_110m_admin_0_countries.geojson": [VECTOR, "6866c877d39cba9c357620878839b336d569f8c662d3cfab4cb1dbe2d39c977f"],
  "ne_10m_admin_0_countries.geojson": [VECTOR, "239eec57ac17f100a11e2536cffc56752c318b50ae765b0918ff7aab4ce8f255"],
  "ne_10m_admin_0_map_subunits.geojson": [VECTOR, "76896018b9265072d8063e118e46df765be0ceb54a803b1a2571ebe25b36a071"],
  "ne_10m_populated_places.geojson": [VECTOR, "9b8e3de09048ef00dfc70357dbb9fa324493f214b5e0ae4daf1aa79a8d10116b"],
  "ne_50m_lakes.geojson": [VECTOR, "d350b75978b26fe839b797c2c529b2fb8f47fb3983c03f4964e36d5df9378a52"],
  "ne_110m_lakes.geojson": [VECTOR, "eb02ecc86c82004fccbf979058bfabbbd6c2d07968c7844d38eb1c9152d2ffc9"],
  "ne_50m_admin_0_boundary_lines_land.geojson": [VECTOR, "2faac4f6b34386f3d21b6e018cf151f241f00e5c936d44dd17d7d9bfb147fa48"],
  "ne_110m_admin_0_boundary_lines_land.geojson": [VECTOR, "d42479fd79552cca4eec7f85fcdca717a790d29ff06be7676f1af0568c6d3f7c"],
  "SR_50M.zip": [RASTER, "ff810f5f2747463fd8ffa612b23e5f5e5d593a345218976872b6749610976ab7"],
};

const sha256 = (data) => crypto.createHash("sha256").update(data).digest("hex");

async function fetchSources() {
  fs.mkdirSync(SOURCES, { recursive: true });
  for (const [name, [base, expected]] of Object.entries(INPUTS)) {
    const file = path.join(SOURCES, name);
    if (fs.existsSync(file) && sha256(fs.readFileSync(file)) === expected) continue;
    const res = await fetch(base + name);
    if (!res.ok) throw new Error(`${name}: HTTP ${res.status}`);
    const body = Buffer.from(await res.arrayBuffer());
    if (sha256(body) !== expected) throw new Error(`${name}: checksum does not match`);
    fs.writeFileSync(file, body);
    console.log(`fetched ${name}`);
  }
}

function source(name) {
  const file = path.join(SOURCES, name);
  if (!fs.existsSync(file)) throw new Error(`${name} is missing. Run: node tools/build_atlas.mjs --fetch`);
  const body = fs.readFileSync(file);
  if (sha256(body) !== INPUTS[name][1]) throw new Error(`${name}: checksum does not match`);
  return body;
}
const features = (name) => JSON.parse(source(name).toString("utf8")).features;

function table(name) {
  return fs
    .readFileSync(path.join(ATLAS, "data", name), "utf8")
    .split("\n")
    .filter((line) => line && !line.startsWith("#"))
    .map((line) => line.split("\t"));
}

// Areas without an ISO code belong, for the index only, to the ISO entry that
// covers them. Their boundaries stay marked as disputed on the map.
const COVERED_BY = { CYN: "CY", CNM: "CY", ESB: "CY", WSB: "CY", SOL: "SO", KOS: "XK", USG: "CU", KAB: "KZ", BRI: "BR" };
const codeOf = (p) => {
  const direct = COVERED_BY[p.ADM0_A3];
  if (direct) return direct;
  const iso = p.ISO_A2_EH && p.ISO_A2_EH !== "-99" ? p.ISO_A2_EH : p.ISO_A2;
  // Natural Earth invents some codes that start with X. Only XK is in common use.
  return /^[A-Z]{2}$/.test(iso ?? "") && (iso[0] !== "X" || iso === "XK") ? iso : null;
};
const polygonsOf = (g) => (!g ? [] : g.type === "Polygon" ? [g.coordinates] : g.type === "MultiPolygon" ? g.coordinates : []);
const linesOf = (g) => (!g ? [] : g.type === "LineString" ? [g.coordinates] : g.type === "MultiLineString" ? g.coordinates : []);

function checkRing(ring, where) {
  if (ring.length < 4) throw new Error(`${where}: ring with ${ring.length} points`);
  const [a, b] = [ring[0], ring[ring.length - 1]];
  if (a[0] !== b[0] || a[1] !== b[1]) throw new Error(`${where}: ring is not closed`);
  for (const [lon, lat] of ring) {
    if (!Number.isFinite(lon) || !Number.isFinite(lat) || Math.abs(lon) > 180.0001 || Math.abs(lat) > 90.0001) {
      throw new Error(`${where}: position out of range (${lon}, ${lat})`);
    }
  }
}

/* ---------------------------------------------------------------- places -- */

const REGIONS = {
  Europe: "europe", Asia: "asia", Africa: "africa", Oceania: "oceania", Antarctica: "antarctica",
  "North America": "north-america", "South America": "south-america", "Seven seas (open ocean)": "ocean",
};

function buildCountries() {
  const byCode = new Map();
  const note = (p, geometry, main) => {
    const code = codeOf(p);
    if (!code) return;
    const known = byCode.get(code);
    if (known && !main) return;
    let radius = 0;
    let size = 0;
    for (const [outer] of polygonsOf(geometry)) {
      const lons = outer.map((c) => c[0]);
      const lats = outer.map((c) => c[1]);
      const width = Math.max(...lons) - Math.min(...lons);
      const height = Math.max(...lats) - Math.min(...lats);
      // The largest part decides how far to zoom, so islands do not push Portugal away.
      if (width * height > size) {
        size = width * height;
        const middle = [(Math.max(...lons) + Math.min(...lons)) / 2, (Math.max(...lats) + Math.min(...lats)) / 2];
        radius = angularDistance(middle, [middle[0], Math.max(...lats)]);
        radius = Math.max(radius, angularDistance(middle, [Math.min(...lons), middle[1]]));
      }
    }
    byCode.set(code, { lon: p.LABEL_X, lat: p.LABEL_Y, radius, region: REGIONS[p.CONTINENT] ?? "ocean" });
  };
  const subunits = features("ne_10m_admin_0_map_subunits.geojson");
  for (const f of subunits) note(f.properties, f.geometry, false);
  for (const f of features("ne_10m_admin_0_countries.geojson")) {
    const p = f.properties;
    // One country can hold several features. The one named by its own code is the main one.
    const main = p.ISO_A2 === codeOf(p) || ["FRA", "NOR", "KOS"].includes(p.ADM0_A3);
    if (main && COVERED_BY[p.ADM0_A3] && p.ADM0_A3 !== "KOS") continue;
    note(p, f.geometry, main);
  }

  const rows = table("countries.tsv").map(([code, el, en, other = ""]) => {
    const place = byCode.get(code);
    if (!place) throw new Error(`no position for ${code}`);
    if (!el || !en) throw new Error(`no name for ${code}`);
    return { id: `country-${code.toLowerCase()}`, code, el, en, other: other.split(",").filter(Boolean), ...place };
  });
  const codes = new Set(rows.map((r) => r.code));
  const unknown = [...byCode.keys()].filter((code) => !codes.has(code));
  if (unknown.length) throw new Error(`places without a name: ${unknown.join(" ")}`);
  return rows.sort((a, b) => (a.code < b.code ? -1 : 1));
}

function buildCities(countries) {
  const known = new Set(countries.map((c) => c.code));
  const better = new Map(table("city-names.tsv").map(([code, from, el, en, other = ""]) => [`${code}|${from}`, { el, en, other: other.split(",").filter(Boolean) }]));
  const used = new Set();
  const rows = [];
  for (const { properties: p } of features("ne_10m_populated_places.geojson")) {
    const code = COVERED_BY[p.ADM0_A3] ?? (p.ISO_A2 === "-99" ? null : p.ISO_A2);
    if (!code || !known.has(code)) continue;
    const capital = p.ADM0CAP === 1;
    if (!capital && p.SCALERANK > 7 && code !== "GR" && code !== "CY") continue;
    if (/station|historic/i.test(p.FEATURECLA)) continue;
    const key = `${code}|${p.NAME_EN}`;
    const name = better.get(key);
    if (name) used.add(key);
    rows.push({
      code,
      el: name?.el ?? p.NAME_EL,
      en: name?.en ?? p.NAME_EN,
      other: [...(name?.other ?? []), ...(p.NAME !== p.NAME_EN && p.NAME !== name?.en ? [p.NAME] : [])],
      lon: p.LONGITUDE,
      lat: p.LATITUDE,
      rank: capital ? Math.min(p.SCALERANK, 3) : p.SCALERANK,
      capital,
      order: p.NE_ID,
    });
  }
  for (const [code, el, en, lat, lon, other = ""] of table("cities-extra.tsv")) {
    rows.push({ code, el, en, other: other.split(",").filter(Boolean), lat: Number(lat), lon: Number(lon), rank: 7, capital: false, order: 0 });
  }
  const missing = [...better.keys()].filter((key) => !used.has(key));
  if (missing.length) throw new Error(`city names that match nothing: ${missing.join(", ")}`);

  rows.sort((a, b) => a.rank - b.rank || a.order - b.order || (a.en < b.en ? -1 : 1));
  const ids = new Set();
  for (const row of rows) {
    if (!row.el || !row.en) throw new Error(`city without a name in ${row.code}`);
    const base = `city-${row.code.toLowerCase()}-${slugify(row.en) || row.order}`;
    let id = base;
    for (let n = 2; ids.has(id); n++) id = `${base}-${n}`;
    ids.add(id);
    row.id = id;
  }
  return rows;
}

const degrees = (v) => String(Math.round(v * 1000) / 1000);

/** One line per place. The first block is the data, the second the folded search keys. */
function writePlaces(rows, extra) {
  const data = rows.map((r) => [r.id, r.el, r.en, degrees(r.lon), degrees(r.lat), ...extra(r)].join("\t"));
  const keys = rows.map((r) => [r.el, r.en, ...r.other].map(normalizeName).filter((k, i, all) => k && all.indexOf(k) === i).join("|"));
  if (data.some((line) => line.includes("\n")) || keys.some((line) => line === "")) throw new Error("unusable place row");
  return `${data.join("\n")}\n\n${keys.join("\n")}\n`;
}

/* -------------------------------------------------------------- geometry -- */

const MAX_EDGE = 3; // degrees between two points on an outline
const MAX_INNER = 6; // degrees between two points inside a country

function densify(ring) {
  const out = [];
  for (let i = 0; i + 1 < ring.length; i++) {
    const [a, b] = [ring[i], ring[i + 1]];
    const parts = Math.max(1, Math.ceil(Math.max(Math.abs(a[0] - b[0]) * Math.cos(((a[1] + b[1]) * Math.PI) / 360), Math.abs(a[1] - b[1])) / MAX_EDGE));
    for (let k = 0; k < parts; k++) out.push([a[0] + ((b[0] - a[0]) * k) / parts, a[1] + ((b[1] - a[1]) * k) / parts]);
  }
  out.push(ring[ring.length - 1]);
  return out;
}

const q = (v, max) => Math.max(-GEO_SCALE, Math.min(GEO_SCALE, Math.round((v / max) * GEO_SCALE)));

class Mesh {
  points = [];
  index = [];
  add(polygon, slot) {
    const rings = polygon.map((ring) => densify(ring).slice(0, -1));
    const local = [];
    const holes = [];
    for (const ring of rings) {
      if (local.length) holes.push(local.length);
      local.push(...ring);
    }
    const triangles = earcut(local.flat(), holes.length ? holes : undefined);
    const base = this.points.length / 4;
    for (const [lon, lat] of local) this.points.push(q(lon, 180), q(lat, 90), slot, 0);
    // Inner edges are cut the same way on both sides because the choice depends
    // only on the edge, so no gaps appear between neighbouring triangles.
    const middle = new Map();
    const at = (i) => local[i];
    const long = (i, j) => {
      const [a, b] = [at(i), at(j)];
      const dLon = Math.abs(a[0] - b[0]) * Math.cos((Math.min(Math.abs(a[1]), Math.abs(b[1])) * Math.PI) / 180);
      return Math.max(dLon, Math.abs(a[1] - b[1]));
    };
    const split = (i, j) => {
      const key = i < j ? `${i},${j}` : `${j},${i}`;
      let m = middle.get(key);
      if (m === undefined) {
        const [a, b] = [at(i), at(j)];
        m = local.length;
        const p = [(a[0] + b[0]) / 2, (a[1] + b[1]) / 2];
        local.push(p);
        this.points.push(q(p[0], 180), q(p[1], 90), slot, 0);
        middle.set(key, m);
      }
      return m;
    };
    const stack = [];
    for (let i = 0; i < triangles.length; i += 3) stack.push([triangles[i], triangles[i + 1], triangles[i + 2]]);
    while (stack.length) {
      const [a, b, c] = stack.pop();
      const ab = long(a, b);
      const bc = long(b, c);
      const ca = long(c, a);
      const max = Math.max(ab, bc, ca);
      if (max <= MAX_INNER) this.index.push(base + a, base + b, base + c);
      else if (max === ab) { const m = split(a, b); stack.push([a, m, c], [m, b, c]); }
      else if (max === bc) { const m = split(b, c); stack.push([a, b, m], [a, m, c]); }
      else { const m = split(c, a); stack.push([a, b, m], [m, b, c]); }
    }
  }
}

function buildGeometry(countryFile, lakeFile, borderFile, countries, minLake) {
  const codes = countries.map((c) => c.code);
  const slots = new Map(codes.map((code, i) => [code, i]));
  const mesh = new Mesh();
  const lines = [];
  const ringPoints = [];
  const ringStart = [0];
  const ringSlot = [];
  const edges = new Map();
  const rings = [];
  const key = (a, b) => {
    const ka = `${q(a[0], 180)},${q(a[1], 90)}`;
    const kb = `${q(b[0], 180)},${q(b[1], 90)}`;
    return ka < kb ? `${ka};${kb}` : `${kb};${ka}`;
  };
  for (const f of features(countryFile)) {
    const code = codeOf(f.properties);
    const slot = code === null ? undefined : slots.get(code);
    for (const polygon of polygonsOf(f.geometry)) {
      polygon.forEach((ring, i) => checkRing(ring, `${countryFile} ${f.properties.NAME} ring ${i}`));
      mesh.add(polygon, slot ?? NEUTRAL_SLOT);
      for (const ring of polygon) {
        rings.push(ring);
        for (const [lon, lat] of ring) ringPoints.push(q(lon, 180), q(lat, 90));
        ringStart.push(ringPoints.length / 2);
        ringSlot.push(slot ?? NEUTRAL_SLOT);
        for (let i = 0; i + 1 < ring.length; i++) {
          const k = key(ring[i], ring[i + 1]);
          edges.set(k, (edges.get(k) ?? 0) + 1);
        }
      }
    }
  }
  const push = (points, cls) => {
    densify(points).forEach(([lon, lat], i, all) => lines.push(q(lon, 180), q(lat, 90), i === all.length - 1 ? LINE.end : cls, 0));
  };
  // A side used by one country only is a coast. A side that lies on the edge of
  // the flat map (±180°, or the south pole) is not a real line at all.
  const seam = (a, b) => (Math.abs(a[0]) > 179.99 && Math.abs(b[0]) > 179.99) || (a[1] < -89.9 && b[1] < -89.9);
  for (const ring of rings) {
    let run = [];
    const flush = () => {
      if (run.length > 1) push(run, LINE.coast);
      run = [];
    };
    for (let i = 0; i + 1 < ring.length; i++) {
      const [a, b] = [ring[i], ring[i + 1]];
      if (edges.get(key(a, b)) === 1 && !seam(a, b)) {
        if (!run.length) run.push(a);
        run.push(b);
      } else flush();
    }
    flush();
  }
  for (const f of features(borderFile)) {
    const settled = f.properties.FEATURECLA === "International boundary (verify)";
    for (const line of linesOf(f.geometry)) push(line, settled ? LINE.border : LINE.disputed);
  }
  for (const f of features(lakeFile)) {
    for (const polygon of polygonsOf(f.geometry)) {
      const lats = polygon[0].map((c) => c[1]);
      const lons = polygon[0].map((c) => c[0]);
      if ((Math.max(...lats) - Math.min(...lats)) * (Math.max(...lons) - Math.min(...lons)) < minLake) continue;
      mesh.add(polygon, LAKE_SLOT);
      push(polygon[0], LINE.coast);
      for (const [lon, lat] of polygon[0]) ringPoints.push(q(lon, 180), q(lat, 90));
      ringStart.push(ringPoints.length / 2);
      ringSlot.push(LAKE_SLOT);
    }
  }
  return encodeGeo(codes, mesh.points, mesh.index, lines, ringPoints, ringStart, ringSlot);
}

function encodeGeo(codes, meshPoints, index, lines, ringPoints, ringStart, ringSlot) {
  const text = Buffer.from(codes.join(","), "utf8");
  const bytes = (array) => Buffer.from(array.buffer, array.byteOffset, array.byteLength);
  const pad = (b) => Buffer.concat([b, Buffer.alloc((4 - (b.length % 4)) % 4)]);
  const body = [text, bytes(Int16Array.from(meshPoints)), bytes(Uint32Array.from(index)), bytes(Int16Array.from(lines)), bytes(Int16Array.from(ringPoints)), bytes(Uint32Array.from(ringStart)), bytes(Uint16Array.from(ringSlot))].map(pad);
  const total = 40 + body.reduce((n, b) => n + b.length, 0);
  const head = Uint32Array.from([GEO_MAGIC, text.length, meshPoints.length / 4, index.length, lines.length / 4, ringPoints.length / 2, ringSlot.length, total, 0, 0]);
  return Buffer.concat([bytes(head), ...body]);
}

/* ---------------------------------------------------------------- relief -- */

function unzip(archive, name) {
  let at = archive.lastIndexOf(Buffer.from([0x50, 0x4b, 0x05, 0x06]));
  const count = archive.readUInt16LE(at + 10);
  at = archive.readUInt32LE(at + 16);
  for (let i = 0; i < count; i++) {
    const nameLength = archive.readUInt16LE(at + 28);
    const entry = archive.toString("utf8", at + 46, at + 46 + nameLength);
    if (entry === name) {
      const size = archive.readUInt32LE(at + 20);
      const local = archive.readUInt32LE(at + 42);
      const start = local + 30 + archive.readUInt16LE(local + 26) + archive.readUInt16LE(local + 28);
      const raw = archive.subarray(start, start + size);
      return archive.readUInt16LE(at + 10) === 0 ? raw : zlib.inflateRawSync(raw);
    }
    at += 46 + nameLength + archive.readUInt16LE(at + 30) + archive.readUInt16LE(at + 32);
  }
  throw new Error(`${name} is not in the archive`);
}

/** Shaded relief, averaged to 2048 x 1024 and reduced to 32 grey steps. */
function buildRelief() {
  const tif = unzip(source("SR_50M.zip"), "SR_50M.tif");
  const ifd = tif.readUInt32LE(4);
  const tag = {};
  for (let i = 0; i < tif.readUInt16LE(ifd); i++) {
    const at = ifd + 2 + i * 12;
    tag[tif.readUInt16LE(at)] = tif.readUInt16LE(at + 2) === 3 ? tif.readUInt16LE(at + 8) : tif.readUInt32LE(at + 8);
  }
  const [w, h] = [tag[256], tag[257]];
  if (w !== 10800 || h !== 5400 || tag[258] !== 8 || tag[259] !== 1) throw new Error("unexpected relief format");
  const row = (y) => tif.readUInt32LE(tag[273] + y * 4);
  const [W, H] = [2048, 1024];
  const out = Buffer.alloc((W + 1) * H);
  for (let y = 0; y < H; y++) {
    const [y0, y1] = [Math.floor((y * h) / H), Math.max(Math.floor(((y + 1) * h) / H), Math.floor((y * h) / H) + 1)];
    for (let x = 0; x < W; x++) {
      const [x0, x1] = [Math.floor((x * w) / W), Math.floor(((x + 1) * w) / W)];
      let sum = 0;
      for (let sy = y0; sy < y1; sy++) {
        const start = row(sy);
        for (let sx = x0; sx < x1; sx++) sum += tif[start + sx];
      }
      const mean = sum / ((y1 - y0) * (x1 - x0));
      out[y * (W + 1) + 1 + x] = Math.round((mean / 255) * 31) * 8;
    }
  }
  return { png: encodePng(out, W, H), pixels: sha256(out) };
}

function encodePng(rows, width, height) {
  // "Up" filtering helps smooth pictures compress.
  const filtered = Buffer.from(rows);
  for (let y = height - 1; y > 0; y--) {
    const at = y * (width + 1);
    filtered[at] = 2;
    for (let x = 1; x <= width; x++) filtered[at + x] = (rows[at + x] - rows[at - width - 1 + x]) & 0xff;
  }
  const chunk = (type, data) => {
    const body = Buffer.concat([Buffer.from(type, "latin1"), data]);
    const out = Buffer.alloc(body.length + 8);
    out.writeUInt32BE(data.length, 0);
    body.copy(out, 4);
    out.writeUInt32BE(zlib.crc32(body), body.length + 4);
    return out;
  };
  const head = Buffer.alloc(13);
  head.writeUInt32BE(width, 0);
  head.writeUInt32BE(height, 4);
  head.set([8, 0, 0, 0, 0], 8);
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", head), chunk("IDAT", zlib.deflateSync(filtered, { level: 9 })), chunk("IEND", Buffer.alloc(0))]);
}

/* ------------------------------------------------------------------ main -- */

function build() {
  const countries = buildCountries();
  const cities = buildCities(countries);
  const relief = buildRelief();
  const files = {
    "countries.txt": Buffer.from(writePlaces(countries, (r) => [r.region, String(Math.round(r.radius * 10) / 10)])),
    "cities.txt": Buffer.from(writePlaces(cities, (r) => [String(r.rank), r.capital ? "1" : ""])),
    "geo-110m.bin": buildGeometry("ne_110m_admin_0_countries.geojson", "ne_110m_lakes.geojson", "ne_110m_admin_0_boundary_lines_land.geojson", countries, 0),
    "geo-50m.bin": buildGeometry("ne_50m_admin_0_countries.geojson", "ne_50m_lakes.geojson", "ne_50m_admin_0_boundary_lines_land.geojson", countries, 0.4),
    "relief-2k.png": relief.png,
  };
  const manifest = {
    schemaVersion: 2,
    version: VERSION,
    source: "Natural Earth 5.1.2 (vector) and Natural Earth 50m shaded relief",
    license: "Public domain",
    termsUrl: "https://www.naturalearthdata.com/about/terms-of-use/",
    names: "Country names are kept in packages/atlas/data. City names come from Natural Earth, with corrections in the same folder.",
    countries: countries.length,
    cities: cities.length,
    reliefPixels: relief.pixels,
    files: Object.fromEntries(Object.entries(files).map(([name, body]) => [name, { bytes: body.length, sha256: sha256(body) }])),
    inputs: Object.fromEntries(Object.entries(INPUTS).map(([name, [base, hash]]) => [name, { url: base + name, sha256: hash }])),
    recipe: "node tools/build_atlas.mjs --fetch",
  };
  files["manifest.json"] = Buffer.from(`${JSON.stringify(manifest, null, 2)}\n`);
  return files;
}

if (process.argv.includes("--fetch")) await fetchSources();
const files = build();
if (process.argv.includes("--check")) {
  const different = Object.entries(files).filter(([name, body]) => !fs.existsSync(path.join(PACK, name)) || sha256(fs.readFileSync(path.join(PACK, name))) !== sha256(body));
  if (different.length) {
    console.error(`atlas pack differs: ${different.map(([name]) => name).join(", ")}`);
    process.exit(1);
  }
  console.log("atlas pack matches its sources");
} else {
  fs.mkdirSync(PACK, { recursive: true });
  for (const [name, body] of Object.entries(files)) fs.writeFileSync(path.join(PACK, name), body);
  for (const [name, body] of Object.entries(files)) console.log(`${name.padEnd(16)} ${String(body.length).padStart(9)} bytes  gzip ${zlib.gzipSync(body).length}`);
}
