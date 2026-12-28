// @cavevpn/atlas — Offline Natural Earth GeoIndex, WGS84 spherical math,
// quaternion/occluded markers, antimeridian arcs, and clustering (P03-01..06).
import rawPack from "../pack/atlas-v1.json";

export interface CityEntry {
  id: string;
  el: string;
  en: string;
  aliases: string[];
  lat: number;
  lon: number;
}

export interface CountryEntry {
  id: string;
  isoNumeric: string;
  nameEl: string;
  nameEn: string;
  aliases: string[];
  region: string;
  lat: number;
  lon: number;
  cities: CityEntry[];
}

export interface CoastPolygon {
  id: string;
  rings: Array<Array<[number, number]>>;
}

export interface AtlasPack {
  schemaVersion: number;
  version: string;
  source: string;
  license: string;
  countries: CountryEntry[];
  polygons: CoastPolygon[];
}

export interface ExitRecord {
  exitId: string;
  label: string;
  locationId: string; // matches CountryEntry.id or CityEntry.id, or "UNKNOWN"
  locationKind: "physical" | "declared" | "unknown";
  transport: "wireguard";
  capabilities: Array<"ipv4" | "ipv6" | "filters" | "dns">;
  enabled: boolean;
  health: "up" | "down" | "unknown";
  lastCheckedAt: string | null;
  rttMs: number | null;
  publicIpVerified: boolean;
  costNote?: string | null;
  isHomeGateway?: boolean;
}

export interface Vec3 {
  x: number;
  y: number;
  z: number;
}

export const DEG2RAD = Math.PI / 180;
export const RAD2DEG = 180 / Math.PI;

/** Strict numeric coordinate validator — NEVER uses truthiness (E03-01: 0,0 is valid). */
export function isValidLatLon(lat: unknown, lon: unknown): boolean {
  return (
    typeof lat === "number" &&
    typeof lon === "number" &&
    Number.isFinite(lat) &&
    Number.isFinite(lon) &&
    lat >= -90 &&
    lat <= 90 &&
    lon >= -180 &&
    lon <= 180
  );
}

/**
 * WGS84 degrees -> unit sphere (Three.js Y-up right-handed convention matching
 * SphereGeometry UV mapping where lon=0 faces +X, lat=90 is +Y, east is -Z).
 */
export function latLonToVec3(lat: number, lon: number, radius = 1): Vec3 {
  if (!isValidLatLon(lat, lon)) {
    throw new RangeError(`Invalid coordinates lat=${lat} lon=${lon}`);
  }
  const phi = (90 - lat) * DEG2RAD;
  const theta = (lon + 180) * DEG2RAD;
  return {
    x: -radius * Math.sin(phi) * Math.cos(theta),
    y: radius * Math.cos(phi),
    z: radius * Math.sin(phi) * Math.sin(theta),
  };
}

/** Inverse of latLonToVec3 (round-trip tested across equator, poles, antimeridian). */
export function vec3ToLatLon(v: Vec3): { lat: number; lon: number } {
  const r = Math.hypot(v.x, v.y, v.z);
  if (r < 1e-9) return { lat: 0, lon: 0 };
  const clampedY = Math.max(-1, Math.min(1, v.y / r));
  const lat = 90 - Math.acos(clampedY) * RAD2DEG;
  const theta = Math.atan2(v.z, -v.x);
  let lon = theta * RAD2DEG - 180;
  if (lon < -180) lon += 360;
  if (lon > 180) lon -= 360;
  return { lat, lon };
}

/** Back-hemisphere occlusion check: pin on far side of sphere returns false (E03-04). */
export function isPinVisible(pin: Vec3, cameraDir: Vec3): boolean {
  const pl = Math.hypot(pin.x, pin.y, pin.z) || 1;
  const cl = Math.hypot(cameraDir.x, cameraDir.y, cameraDir.z) || 1;
  const dot = (pin.x * cameraDir.x + pin.y * cameraDir.y + pin.z * cameraDir.z) / (pl * cl);
  return dot > 0.08;
}

/** Great-circle 3D arc samples handling identical & antipodal points without NaN (E03-03). */
export function greatCircleArc3D(
  lat1: number,
  lon1: number,
  lat2: number,
  lon2: number,
  segments = 48,
  altitude = 0.14
): Vec3[] {
  const a = latLonToVec3(lat1, lon1, 1);
  const b = latLonToVec3(lat2, lon2, 1);
  const dot = Math.max(-1, Math.min(1, a.x * b.x + a.y * b.y + a.z * b.z));

  // Identical points
  if (dot > 0.99999) return [a];

  // Antipodal pair: pick an arbitrary perpendicular great-circle axis to avoid sin(pi)=0 NaN
  if (dot < -0.9999) {
    const up = Math.abs(a.y) < 0.9 ? { x: 0, y: 1, z: 0 } : { x: 1, y: 0, z: 0 };
    const cx = a.y * up.z - a.z * up.y;
    const cy = a.z * up.x - a.x * up.z;
    const cz = a.x * up.y - a.y * up.x;
    const cl = Math.hypot(cx, cy, cz) || 1;
    const mid = { x: cx / cl, y: cy / cl, z: cz / cl };
    const out: Vec3[] = [];
    for (let i = 0; i <= segments; i++) {
      const t = i / segments;
      const angle = t * Math.PI;
      const elev = 1 + altitude * Math.sin(angle);
      out.push({
        x: (Math.cos(angle) * a.x + Math.sin(angle) * mid.x) * elev,
        y: (Math.cos(angle) * a.y + Math.sin(angle) * mid.y) * elev,
        z: (Math.cos(angle) * a.z + Math.sin(angle) * mid.z) * elev,
      });
    }
    return out;
  }

  const omega = Math.acos(dot);
  const sinO = Math.sin(omega);
  const out: Vec3[] = [];
  for (let i = 0; i <= segments; i++) {
    const t = i / segments;
    const s1 = Math.sin((1 - t) * omega) / sinO;
    const s2 = Math.sin(t * omega) / sinO;
    const elev = 1 + altitude * Math.sin(t * Math.PI);
    out.push({
      x: (s1 * a.x + s2 * b.x) * elev,
      y: (s1 * a.y + s2 * b.y) * elev,
      z: (s1 * a.z + s2 * b.z) * elev,
    });
  }
  return out;
}

/** Splits a 2D Equirectangular great-circle route cleanly across the +/-180° antimeridian (E03-02). */
export function greatCircleArc2DSplit(
  lat1: number,
  lon1: number,
  lat2: number,
  lon2: number,
  segments = 48
): Array<Array<{ lat: number; lon: number }>> {
  const pts = greatCircleArc3D(lat1, lon1, lat2, lon2, segments, 0).map(vec3ToLatLon);
  const chunks: Array<Array<{ lat: number; lon: number }>> = [[]];
  for (let i = 0; i < pts.length; i++) {
    const cur = pts[i]!;
    const prev = i > 0 ? pts[i - 1] : undefined;
    if (prev && Math.abs(cur.lon - prev.lon) > 180) {
      chunks.push([cur]);
    } else {
      chunks[chunks.length - 1]!.push(cur);
    }
  }
  return chunks.filter((c) => c.length > 0);
}

/** Accent-insensitive, case-insensitive normalization for Greek & Latin search (UI-04). */
export function foldText(s: string): string {
  return s
    .normalize("NFD")
    .replace(/[\u0300-\u036f]/g, "")
    .replace(/ς/g, "σ")
    .toLowerCase()
    .trim();
}

export interface ScreenMarkerInput {
  id: string;
  x: number;
  y: number;
  lat: number;
  lon: number;
  priority: number; // active=3, selected=2, available=1, unavailable=0
}

export interface MarkerCluster {
  id: string;
  x: number;
  y: number;
  sameCoords: boolean;
  items: ScreenMarkerInput[];
  primary: ScreenMarkerInput;
}

/** Screen-space clustering preserving active & selected priority and flagging coincident pins (E03-04). */
export function clusterMarkers(markers: ScreenMarkerInput[], radiusPx = 22): MarkerCluster[] {
  const sorted = [...markers].sort((a, b) => b.priority - a.priority || a.id.localeCompare(b.id));
  const clusters: MarkerCluster[] = [];
  for (const m of sorted) {
    let placed = false;
    for (const c of clusters) {
      if (Math.hypot(c.x - m.x, c.y - m.y) <= radiusPx) {
        c.items.push(m);
        if (Math.abs(c.primary.lat - m.lat) > 0.01 || Math.abs(c.primary.lon - m.lon) > 0.01) {
          c.sameCoords = false;
        }
        placed = true;
        break;
      }
    }
    if (!placed) {
      clusters.push({ id: `clu-${m.id}`, x: m.x, y: m.y, sameCoords: true, items: [m], primary: m });
    }
  }
  return clusters;
}

/** Validate an atlas pack safely; falls back to built-in pack if corrupt (E03-06). */
export function loadAtlasPack(candidate?: unknown): { pack: AtlasPack; fallbackUsed: boolean } {
  const isValidPack = (p: unknown): p is AtlasPack => {
    if (!p || typeof p !== "object") return false;
    const obj = p as Partial<AtlasPack>;
    return obj.schemaVersion === 1 && Array.isArray(obj.countries) && obj.countries.length > 0 && Array.isArray(obj.polygons);
  };
  if (candidate !== undefined) {
    if (isValidPack(candidate)) return { pack: candidate, fallbackUsed: false };
    return { pack: rawPack as unknown as AtlasPack, fallbackUsed: true };
  }
  return { pack: rawPack as unknown as AtlasPack, fallbackUsed: false };
}

export interface SearchHit {
  kind: "country" | "city";
  id: string;
  countryId: string;
  nameEl: string;
  nameEn: string;
  countryNameEl: string;
  countryNameEn: string;
  lat: number;
  lon: number;
  exits: ExitRecord[];
  score: number;
}

export class GeoIndex {
  readonly pack: AtlasPack;
  readonly countriesById = new Map<string, CountryEntry>();
  readonly citiesById = new Map<string, { city: CityEntry; country: CountryEntry }>();

  constructor(pack?: AtlasPack) {
    this.pack = pack ?? (rawPack as unknown as AtlasPack);
    for (const c of this.pack.countries) {
      this.countriesById.set(c.id, c);
      for (const city of c.cities) {
        this.citiesById.set(city.id, { city, country: c });
      }
    }
  }

  resolveCoords(locationId: string): { lat: number; lon: number; labelEl: string; labelEn: string } | null {
    const cityHit = this.citiesById.get(locationId);
    if (cityHit) {
      return {
        lat: cityHit.city.lat,
        lon: cityHit.city.lon,
        labelEl: `${cityHit.city.el}, ${cityHit.country.nameEl}`,
        labelEn: `${cityHit.city.en}, ${cityHit.country.nameEn}`,
      };
    }
    const c = this.countriesById.get(locationId);
    if (c) {
      return { lat: c.lat, lon: c.lon, labelEl: c.nameEl, labelEn: c.nameEn };
    }
    return null;
  }

  /**
   * Accent-insensitive Greek/English search ordered per UI-04:
   * exact -> prefix -> alias -> substring -> locale tie-break -> stable ID.
   */
  search(query: string, exits: ExitRecord[], onlyAvailable = false, lang: "el" | "en" = "el"): SearchHit[] {
    const q = foldText(query);
    const exitsByLoc = new Map<string, ExitRecord[]>();
    for (const ex of exits) {
      if (!ex.enabled) continue;
      const arr = exitsByLoc.get(ex.locationId) ?? [];
      arr.push(ex);
      exitsByLoc.set(ex.locationId, arr);
      const cityHit = this.citiesById.get(ex.locationId);
      if (cityHit) {
        const carr = exitsByLoc.get(cityHit.country.id) ?? [];
        carr.push(ex);
        exitsByLoc.set(cityHit.country.id, carr);
      }
    }

    const scoreNames = (primary: string, alt: string, aliases: string[], extraLabels: string[]): number => {
      if (!q) return 10;
      const p = foldText(primary);
      const a = foldText(alt);
      if (p === q || a === q) return 100;
      if (p.startsWith(q) || a.startsWith(q)) return 80;
      for (const al of aliases) {
        const fa = foldText(al);
        if (fa === q) return 90;
        if (fa.startsWith(q)) return 70;
        if (fa.includes(q)) return 50;
      }
      if (p.includes(q) || a.includes(q)) return 60;
      for (const exLbl of extraLabels) {
        if (foldText(exLbl).includes(q)) return 55;
      }
      return 0;
    };

    const hits: SearchHit[] = [];
    for (const c of this.pack.countries) {
      const cExits = exitsByLoc.get(c.id) ?? [];
      if (onlyAvailable && cExits.length === 0) continue;
      const cs = scoreNames(c.nameEl, c.nameEn, c.aliases, cExits.map((e) => e.label));
      if (cs > 0) {
        hits.push({
          kind: "country",
          id: c.id,
          countryId: c.id,
          nameEl: c.nameEl,
          nameEn: c.nameEn,
          countryNameEl: c.nameEl,
          countryNameEn: c.nameEn,
          lat: c.lat,
          lon: c.lon,
          exits: cExits,
          score: cs,
        });
      }
      if (q) {
        for (const city of c.cities) {
          const cityExits = exitsByLoc.get(city.id) ?? [];
          if (onlyAvailable && cityExits.length === 0) continue;
          const sc = scoreNames(city.el, city.en, city.aliases, cityExits.map((e) => e.label));
          if (sc > 0) {
            hits.push({
              kind: "city",
              id: city.id,
              countryId: c.id,
              nameEl: city.el,
              nameEn: city.en,
              countryNameEl: c.nameEl,
              countryNameEn: c.nameEn,
              lat: city.lat,
              lon: city.lon,
              exits: cityExits,
              score: sc + 5,
            });
          }
        }
      }
    }

    const locale = lang === "el" ? "el" : "en";
    hits.sort((a, b) => {
      if (b.score !== a.score) return b.score - a.score;
      const aAvail = a.exits.length > 0 ? 1 : 0;
      const bAvail = b.exits.length > 0 ? 1 : 0;
      if (bAvail !== aAvail) return bAvail - aAvail;
      const an = lang === "el" ? a.nameEl : a.nameEn;
      const bn = lang === "el" ? b.nameEl : b.nameEn;
      const cmp = an.localeCompare(bn, locale);
      return cmp !== 0 ? cmp : a.id.localeCompare(b.id);
    });
    return hits;
  }
}

/** Recommend best policy-compliant exit (Section 6 & P09-05): never treats null RTT as 0ms. */
export function recommendExit(
  exits: ExitRecord[],
  opts: { requireIPv6?: boolean; requireFilters?: boolean; countryId?: string; activeExitId?: string | null }
): { exit: ExitRecord | null; reason: string } {
  const eligible = exits.filter((e) => {
    if (!e.enabled || e.health === "down") return false;
    if (opts.requireIPv6 && !e.capabilities.includes("ipv6")) return false;
    if (opts.requireFilters && !e.capabilities.includes("filters")) return false;
    if (opts.countryId && !(e.locationId === opts.countryId || e.locationId.startsWith(opts.countryId + "-"))) {
      return false;
    }
    return true;
  });
  if (eligible.length === 0) {
    return { exit: null, reason: "NO_SAFE_EXIT" };
  }
  eligible.sort((a, b) => {
    // Verified healthy exits first
    const ah = a.health === "up" ? 1 : 0;
    const bh = b.health === "up" ? 1 : 0;
    if (bh !== ah) return bh - ah;
    // Measured RTT before unmeasured (null RTT is Infinity, NEVER 0ms!)
    const ar = a.rttMs === null ? Number.POSITIVE_INFINITY : a.rttMs;
    const br = b.rttMs === null ? Number.POSITIVE_INFINITY : b.rttMs;
    if (ar !== br) return ar - br;
    // Ties prefer already-active exit for stability
    const aa = a.exitId === opts.activeExitId ? 1 : 0;
    const ba = b.exitId === opts.activeExitId ? 1 : 0;
    if (ba !== aa) return ba - aa;
    return a.exitId.localeCompare(b.exitId);
  });
  const best = eligible[0]!;
  return {
    exit: best,
    reason: best.rttMs === null ? "policy_match_no_rtt_sample" : `lowest_measured_rtt_${best.rttMs}ms`,
  };
}
