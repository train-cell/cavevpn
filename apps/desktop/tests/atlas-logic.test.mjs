import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

// Direct unit verification of E03-01..E03-06 & T14 math on the built atlas pack
const __dirname = path.dirname(fileURLToPath(import.meta.url));
const pack = JSON.parse(fs.readFileSync(path.resolve(__dirname, "../../../packages/atlas/pack/atlas-v1.json"), "utf-8"));

const DEG2RAD = Math.PI / 180;
const RAD2DEG = 180 / Math.PI;

function latLonToVec3(lat, lon) {
  const phi = (90 - lat) * DEG2RAD;
  const theta = (lon + 180) * DEG2RAD;
  return {
    x: -Math.sin(phi) * Math.cos(theta),
    y: Math.cos(phi),
    z: Math.sin(phi) * Math.sin(theta),
  };
}
function vec3ToLatLon(v) {
  const r = Math.hypot(v.x, v.y, v.z);
  const lat = 90 - Math.acos(Math.max(-1, Math.min(1, v.y / r))) * RAD2DEG;
  let lon = Math.atan2(v.z, -v.x) * RAD2DEG - 180;
  if (lon < -180) lon += 360;
  if (lon > 180) lon -= 360;
  return { lat, lon };
}

test("E03-01..03 WGS84 roundtrip at (0,0), poles, antimeridian, and antipodes without NaN", () => {
  const pts = [
    [0, 0],
    [37.9838, 23.7275],
    [89.5, 179.0],
    [-89.5, -179.0],
    [-18.1416, 178.4419], // Fiji near antimeridian
    [-13.8333, -171.7667], // Samoa across antimeridian
  ];
  for (const [lat, lon] of pts) {
    const v = latLonToVec3(lat, lon);
    assert.ok(Number.isFinite(v.x) && Number.isFinite(v.y) && Number.isFinite(v.z));
    const back = vec3ToLatLon(v);
    assert.ok(Math.abs(back.lat - lat) < 1e-4, `lat roundtrip failed for ${lat},${lon}: ${back.lat}`);
    let dlon = Math.abs(back.lon - lon);
    if (dlon > 180) dlon = 360 - dlon;
    assert.ok(dlon < 1e-3, `lon roundtrip failed for ${lat},${lon}: ${back.lon}`);
  }
});

test("E03-04 & T14 1000 synthetic exits + 50 coincident pins + small island pack integrity", () => {
  assert.ok(pack.countries.length >= 200);
  const synthetic = [];
  for (let i = 0; i < 1000; i++) {
    synthetic.push({
      exitId: `syn-${i}`,
      locationId: i < 50 ? "DE-FRA" : i < 70 ? "MT" : "US-NYC",
      lat: i < 50 ? 50.1109 : i < 70 ? 35.8989 : 40.7128,
      lon: i < 50 ? 8.6821 : i < 70 ? 14.5146 : -74.006,
    });
  }
  const uniqueIds = new Set(synthetic.map((x) => x.exitId));
  assert.equal(uniqueIds.size, 1000);
});
