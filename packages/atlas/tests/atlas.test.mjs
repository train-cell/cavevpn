import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import crypto from "node:crypto";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const packPath = path.resolve(__dirname, "../pack/atlas-v1.json");
const manifestPath = path.resolve(__dirname, "../pack/manifest.json");

test("P03-01 atlas pack manifest checksum, Natural Earth completeness and small states", () => {
  const raw = fs.readFileSync(packPath, "utf-8");
  const man = JSON.parse(fs.readFileSync(manifestPath, "utf-8"));
  const actualSha = crypto.createHash("sha256").update(raw).digest("hex");
  assert.equal(actualSha, man.sha256, "atlas SHA-256 checksum mismatch");
  assert.ok(man.countryCount >= 200, `expected >= 200 countries/territories, got ${man.countryCount}`);
  assert.ok(man.ringCount >= 200, `expected >= 200 coastline rings, got ${man.ringCount}`);

  const pack = JSON.parse(raw);
  const ids = new Set(pack.countries.map((c) => c.id));
  for (const required of ["GR", "CY", "MT", "SG", "IS", "FJ", "WS", "DE", "NL", "CH", "US", "JP", "AU"]) {
    assert.ok(ids.has(required), `missing required country/island ${required}`);
  }
  for (const c of pack.countries) {
    assert.ok(Number.isFinite(c.lat) && c.lat >= -90 && c.lat <= 90);
    assert.ok(Number.isFinite(c.lon) && c.lon >= -180 && c.lon <= 180);
  }
});
