#!/usr/bin/env node
/**
 * Reproducible offline Natural Earth geographic pack builder (P03-01, UI-05).
 * Reads Natural Earth 50m + 110m TopoJSON from `world-atlas` (Public Domain),
 * validates every geometry & coordinate, merges bilingual el/en country & city
 * index (including small island states and antimeridian territories), and emits:
 *   - packages/atlas/pack/atlas-v1.json
 *   - packages/atlas/pack/manifest.json (with SHA-256 & license provenance)
 */
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createRequire } from "node:module";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const ROOT = path.resolve(__dirname, "..");
const require = createRequire(path.join(ROOT, "packages", "atlas", "package.json"));
const topojson = require("topojson-client");
const countries50m = require("world-atlas/countries-50m.json");
const countries110m = require("world-atlas/countries-110m.json");

// Curated Greek & English localization + public city centers (no user home data, no GPS)
const ENRICH = {
  "300": { code: "GR", el: "Ελλάδα", en: "Greece", region: "Europe", aliases: ["Ελλαδα", "Hellas", "GR"], cities: [
    { id: "GR-ATH", el: "Αθήνα", en: "Athens", aliases: ["Αθηνα", "Athina"], lat: 37.9838, lon: 23.7275 },
    { id: "GR-SKG", el: "Θεσσαλονίκη", en: "Thessaloniki", aliases: ["Θεσσαλονικη", "Salonika"], lat: 40.6401, lon: 22.9444 },
  ]},
  "196": { code: "CY", el: "Κύπρος", en: "Cyprus", region: "Europe", aliases: ["Κυπρος", "CY"], cities: [
    { id: "CY-NIC", el: "Λευκωσία", en: "Nicosia", aliases: ["Λευκωσια"], lat: 35.1856, lon: 33.3823 },
  ]},
  "276": { code: "DE", el: "Γερμανία", en: "Germany", region: "Europe", aliases: ["Γερμανια", "Deutschland", "DE"], cities: [
    { id: "DE-FRA", el: "Φρανκφούρτη", en: "Frankfurt", aliases: ["Φρανκφουρτη", "Frankfurt am Main"], lat: 50.1109, lon: 8.6821 },
    { id: "DE-BER", el: "Βερολίνο", en: "Berlin", aliases: ["Βερολινο"], lat: 52.52, lon: 13.405 },
  ]},
  "528": { code: "NL", el: "Ολλανδία", en: "Netherlands", region: "Europe", aliases: ["Ολλανδια", "Holland", "NL"], cities: [
    { id: "NL-AMS", el: "Άμστερνταμ", en: "Amsterdam", aliases: ["Αμστερνταμ"], lat: 52.3676, lon: 4.9041 },
  ]},
  "756": { code: "CH", el: "Ελβετία", en: "Switzerland", region: "Europe", aliases: ["Ελβετια", "Suisse", "CH"], cities: [
    { id: "CH-ZRH", el: "Ζυρίχη", en: "Zurich", aliases: ["Ζυριχη", "Zürich"], lat: 47.3769, lon: 8.5417 },
  ]},
  "752": { code: "SE", el: "Σουηδία", en: "Sweden", region: "Europe", aliases: ["Σουηδια", "Sverige", "SE"], cities: [
    { id: "SE-STO", el: "Στοκχόλμη", en: "Stockholm", aliases: ["Στοκχολμη"], lat: 59.3293, lon: 18.0686 },
  ]},
  "826": { code: "GB", el: "Ηνωμένο Βασίλειο", en: "United Kingdom", region: "Europe", aliases: ["Ηνωμενο Βασιλειο", "Αγγλία", "UK", "Britain", "GB"], cities: [
    { id: "GB-LON", el: "Λονδίνο", en: "London", aliases: ["Λονδινο"], lat: 51.5074, lon: -0.1278 },
  ]},
  "250": { code: "FR", el: "Γαλλία", en: "France", region: "Europe", aliases: ["Γαλλια", "FR"], cities: [
    { id: "FR-PAR", el: "Παρίσι", en: "Paris", aliases: ["Παρισι"], lat: 48.8566, lon: 2.3522 },
  ]},
  "380": { code: "IT", el: "Ιταλία", en: "Italy", region: "Europe", aliases: ["Ιταλια", "IT"], cities: [
    { id: "IT-MIL", el: "Μιλάνο", en: "Milan", aliases: ["Μιλανο"], lat: 45.4642, lon: 9.19 },
    { id: "IT-ROM", el: "Ρώμη", en: "Rome", aliases: ["Ρωμη"], lat: 41.9028, lon: 12.4964 },
  ]},
  "724": { code: "ES", el: "Ισπανία", en: "Spain", region: "Europe", aliases: ["Ισπανια", "ES"], cities: [
    { id: "ES-MAD", el: "Μαδρίτη", en: "Madrid", aliases: ["Μαδριτη"], lat: 40.4168, lon: -3.7038 },
  ]},
  "040": { code: "AT", el: "Αυστρία", en: "Austria", region: "Europe", aliases: ["Αυστρια", "AT"], cities: [
    { id: "AT-VIE", el: "Βιέννη", en: "Vienna", aliases: ["Βιεννη"], lat: 48.2082, lon: 16.3738 },
  ]},
  "352": { code: "IS", el: "Ισλανδία", en: "Iceland", region: "Europe", aliases: ["Ισλανδια", "IS"], cities: [
    { id: "IS-REK", el: "Ρέικιαβικ", en: "Reykjavik", aliases: ["Ρεικιαβικ"], lat: 64.1466, lon: -21.9426 },
  ]},
  "470": { code: "MT", el: "Μάλτα", en: "Malta", region: "Europe", aliases: ["Μαλτα", "MT"], cities: [
    { id: "MT-MLA", el: "Βαλέτα", en: "Valletta", aliases: ["Βαλετα"], lat: 35.8989, lon: 14.5146 },
  ]},
  "442": { code: "LU", el: "Λουξεμβούργο", en: "Luxembourg", region: "Europe", aliases: ["Λουξεμβουργο", "LU"], cities: [
    { id: "LU-LUX", el: "Λουξεμβούργο", en: "Luxembourg City", aliases: ["Λουξεμβουργο"], lat: 49.6116, lon: 6.1319 },
  ]},
  "246": { code: "FI", el: "Φινλανδία", en: "Finland", region: "Europe", aliases: ["Φινλανδια", "FI"], cities: [
    { id: "FI-HEL", el: "Ελσίνκι", en: "Helsinki", aliases: ["Ελσινκι"], lat: 60.1699, lon: 24.9384 },
  ]},
  "578": { code: "NO", el: "Νορβηγία", en: "Norway", region: "Europe", aliases: ["Νορβηγια", "NO"], cities: [
    { id: "NO-OSL", el: "Όσλο", en: "Oslo", aliases: ["Οσλο"], lat: 59.9139, lon: 10.7522 },
  ]},
  "616": { code: "PL", el: "Πολωνία", en: "Poland", region: "Europe", aliases: ["Πολωνια", "PL"], cities: [
    { id: "PL-WAW", el: "Βαρσοβία", en: "Warsaw", aliases: ["Βαρσοβια"], lat: 52.2297, lon: 21.0122 },
  ]},
  "100": { code: "BG", el: "Βουλγαρία", en: "Bulgaria", region: "Europe", aliases: ["Βουλγαρια", "BG"], cities: [
    { id: "BG-SOF", el: "Σόφια", en: "Sofia", aliases: ["Σοφια"], lat: 42.6977, lon: 23.3219 },
  ]},
  "642": { code: "RO", el: "Ρουμανία", en: "Romania", region: "Europe", aliases: ["Ρουμανια", "RO"], cities: [
    { id: "RO-BUH", el: "Βουκουρέστι", en: "Bucharest", aliases: ["Βουκουρεστι"], lat: 44.4268, lon: 26.1025 },
  ]},
  "840": { code: "US", el: "Ηνωμένες Πολιτείες", en: "United States", region: "Americas", aliases: ["ΗΠΑ", "Ηνωμενες Πολιτειες", "USA", "US"], cities: [
    { id: "US-NYC", el: "Νέα Υόρκη", en: "New York", aliases: ["Νεα Υορκη", "NYC"], lat: 40.7128, lon: -74.006 },
    { id: "US-SJC", el: "Σαν Φρανσίσκο", en: "San Francisco", aliases: ["Σαν Φρανσισκο"], lat: 37.7749, lon: -122.4194 },
  ]},
  "124": { code: "CA", el: "Καναδάς", en: "Canada", region: "Americas", aliases: ["Καναδας", "CA"], cities: [
    { id: "CA-TOR", el: "Τορόντο", en: "Toronto", aliases: ["Τοροντο"], lat: 43.6532, lon: -79.3832 },
  ]},
  "076": { code: "BR", el: "Βραζιλία", en: "Brazil", region: "Americas", aliases: ["Βραζιλια", "BR"], cities: [
    { id: "BR-SAO", el: "Σάο Πάολο", en: "São Paulo", aliases: ["Σαο Παολο", "Sao Paulo"], lat: -23.5505, lon: -46.6333 },
  ]},
  "392": { code: "JP", el: "Ιαπωνία", en: "Japan", region: "Asia-Pacific", aliases: ["Ιαπωνια", "JP"], cities: [
    { id: "JP-TYO", el: "Τόκιο", en: "Tokyo", aliases: ["Τοκιο"], lat: 35.6762, lon: 139.6503 },
  ]},
  "702": { code: "SG", el: "Σιγκαπούρη", en: "Singapore", region: "Asia-Pacific", aliases: ["Σιγκαπουρη", "SG"], cities: [
    { id: "SG-SIN", el: "Σιγκαπούρη", en: "Singapore", aliases: ["Σιγκαπουρη"], lat: 1.3521, lon: 103.8198 },
  ]},
  "036": { code: "AU", el: "Αυστραλία", en: "Australia", region: "Asia-Pacific", aliases: ["Αυστραλια", "AU"], cities: [
    { id: "AU-SYD", el: "Σίδνεϊ", en: "Sydney", aliases: ["Σιδνεϊ", "Σιδνει"], lat: -33.8688, lon: 151.2093 },
  ]},
  "554": { code: "NZ", el: "Νέα Ζηλανδία", en: "New Zealand", region: "Asia-Pacific", aliases: ["Νεα Ζηλανδια", "NZ"], cities: [
    { id: "NZ-AKL", el: "Όκλαντ", en: "Auckland", aliases: ["Οκλαντ"], lat: -36.8485, lon: 174.7633 },
  ]},
  "242": { code: "FJ", el: "Φίτζι", en: "Fiji", region: "Asia-Pacific", aliases: ["Φιτζι", "FJ"], cities: [
    { id: "FJ-SUV", el: "Σούβα", en: "Suva", aliases: ["Σουβα"], lat: -18.1416, lon: 178.4419 },
  ]},
  "882": { code: "WS", el: "Σαμόα", en: "Samoa", region: "Asia-Pacific", aliases: ["Σαμοα", "WS"], cities: [
    { id: "WS-APW", el: "Άπια", en: "Apia", aliases: ["Απια"], lat: -13.8333, lon: -171.7667 },
  ]},
  "710": { code: "ZA", el: "Νότια Αφρική", en: "South Africa", region: "Africa", aliases: ["Νοτια Αφρικη", "ZA"], cities: [
    { id: "ZA-JNB", el: "Γιοχάνεσμπουργκ", en: "Johannesburg", aliases: ["Γιοχανεσμπουργκ"], lat: -26.2041, lon: 28.0473 },
  ]},
  "356": { code: "IN", el: "Ινδία", en: "India", region: "Asia-Pacific", aliases: ["Ινδια", "IN"], cities: [
    { id: "IN-BOM", el: "Βομβάη", en: "Mumbai", aliases: ["Βομβαη"], lat: 19.076, lon: 72.8777 },
  ]},
  "410": { code: "KR", el: "Νότια Κορέα", en: "South Korea", region: "Asia-Pacific", aliases: ["Νοτια Κορεα", "KR"], cities: [
    { id: "KR-SEL", el: "Σεούλ", en: "Seoul", aliases: ["Σεουλ"], lat: 37.5665, lon: 126.978 },
  ]},
};

function computeSphericalCentroid(geom) {
  let sx = 0, sy = 0, sz = 0, count = 0;
  const visit = (coords) => {
    if (typeof coords[0] === "number") {
      const [lon, lat] = coords;
      if (!Number.isFinite(lon) || !Number.isFinite(lat) || lat < -90 || lat > 90 || lon < -180 || lon > 180) {
        throw new Error(`Invalid coordinate (${lat}, ${lon})`);
      }
      const la = (lat * Math.PI) / 180;
      const lo = (lon * Math.PI) / 180;
      sx += Math.cos(la) * Math.cos(lo);
      sy += Math.cos(la) * Math.sin(lo);
      sz += Math.sin(la);
      count++;
      return;
    }
    for (const c of coords) visit(c);
  };
  if (geom && geom.coordinates) visit(geom.coordinates);
  if (count === 0) return { lat: 0, lon: 0 };
  const hyp = Math.sqrt(sx * sx + sy * sy);
  const lat = (Math.atan2(sz, hyp) * 180) / Math.PI;
  const lon = (Math.atan2(sy, sx) * 180) / Math.PI;
  return { lat: Number(lat.toFixed(4)), lon: Number(lon.toFixed(4)) };
}

function extractRings(geom, step = 1) {
  const rings = [];
  const pushRing = (ring) => {
    if (!Array.isArray(ring) || ring.length < 3) return;
    const pts = [];
    for (let i = 0; i < ring.length; i += step) {
      const [lon, lat] = ring[i];
      pts.push([Number(lon.toFixed(2)), Number(lat.toFixed(2))]);
    }
    const last = ring[ring.length - 1];
    if (pts.length > 0) {
      pts.push([Number(last[0].toFixed(2)), Number(last[1].toFixed(2))]);
    }
    if (pts.length >= 4) rings.push(pts);
  };
  if (geom.type === "Polygon") {
    pushRing(geom.coordinates[0]);
  } else if (geom.type === "MultiPolygon") {
    for (const poly of geom.coordinates) pushRing(poly[0]);
  }
  return rings;
}

const fc50 = topojson.feature(countries50m, countries50m.objects.countries);
const fc110 = topojson.feature(countries110m, countries110m.objects.countries);

// Build verified country index from 50m (includes small islands & microstates!)
const countries = [];
const seenIds = new Set();
for (const feat of fc50.features) {
  const rawId = feat.id != null ? String(feat.id).padStart(3, "0") : null;
  const nameEnRaw = (feat.properties && feat.properties.name) || "Unknown";
  const id = rawId || `NE-${nameEnRaw.toUpperCase().replace(/[^A-Z0-9]/g, "").slice(0, 8)}`;
  if (seenIds.has(id)) continue;
  seenIds.add(id);

  const centroid = computeSphericalCentroid(feat.geometry);
  const meta = ENRICH[id];
  countries.push({
    id: meta ? meta.code : `ISO-${id}`,
    isoNumeric: id,
    nameEl: meta ? meta.el : nameEnRaw,
    nameEn: meta ? meta.en : nameEnRaw,
    aliases: meta ? meta.aliases : [nameEnRaw],
    region: meta ? meta.region : (centroid.lat < -60 ? "Antarctica" : "World"),
    lat: centroid.lat,
    lon: centroid.lon,
    cities: meta ? meta.cities : [],
  });
}

// Ensure Singapore (702) and Malta (470) are always present even if omitted in a scale
for (const [isoNum, meta] of Object.entries(ENRICH)) {
  if (!seenIds.has(isoNum)) {
    const c0 = meta.cities[0] || { lat: 0, lon: 0 };
    countries.push({
      id: meta.code,
      isoNumeric: isoNum,
      nameEl: meta.el,
      nameEn: meta.en,
      aliases: meta.aliases,
      region: meta.region,
      lat: c0.lat,
      lon: c0.lon,
      cities: meta.cities,
    });
    seenIds.add(isoNum);
  }
}

countries.sort((a, b) => a.id.localeCompare(b.id));

// Build compact Natural Earth 110m landmass polygons for both 3D Sphere & 2D fallback canvas
const polygons = [];
for (const feat of fc110.features) {
  const rawId = feat.id != null ? String(feat.id).padStart(3, "0") : "";
  const meta = ENRICH[rawId];
  const cid = meta ? meta.code : (rawId ? `ISO-${rawId}` : "UNKNOWN");
  const rings = extractRings(feat.geometry, 1);
  if (rings.length > 0) {
    polygons.push({ id: cid, rings });
  }
}

const packDir = path.join(ROOT, "packages", "atlas", "pack");
fs.mkdirSync(packDir, { recursive: true });

const packObj = {
  schemaVersion: 1,
  version: "2026.12.28-ne50m-110m",
  source: "Natural Earth 50m & 110m Cultural Vectors (via world-atlas 2.0.2)",
  license: "Public Domain (Natural Earth) / ISC (world-atlas)",
  countries,
  polygons,
};

const packJson = JSON.stringify(packObj);
const packPath = path.join(packDir, "atlas-v1.json");
fs.writeFileSync(packPath, packJson, "utf-8");

const sha256 = crypto.createHash("sha256").update(packJson).digest("hex");
const totalCities = countries.reduce((acc, c) => acc + c.cities.length, 0);
const totalRings = polygons.reduce((acc, p) => acc + p.rings.length, 0);

const manifest = {
  schemaVersion: 1,
  version: packObj.version,
  builtAt: "2026-12-28T00:00:00Z",
  source: packObj.source,
  termsUrl: "https://www.naturalearthdata.com/about/terms-of-use/",
  license: packObj.license,
  file: "atlas-v1.json",
  sha256,
  bytes: Buffer.byteLength(packJson, "utf-8"),
  countryCount: countries.length,
  cityCount: totalCities,
  polygonCount: polygons.length,
  ringCount: totalRings,
  recipe: "node tools/build_atlas.mjs",
};

fs.writeFileSync(path.join(packDir, "manifest.json"), JSON.stringify(manifest, null, 2) + "\n", "utf-8");
console.log(`atlas pack built: ${countries.length} countries/territories, ${totalCities} cities, ${totalRings} coastline rings, ${manifest.bytes} bytes, sha256=${sha256.slice(0, 16)}...`);
