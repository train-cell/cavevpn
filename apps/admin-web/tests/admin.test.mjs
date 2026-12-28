import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
test("admin-web CSP enforces loopback-only connect-src and no remote scripts", () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");
  assert.ok(html.includes("script-src 'self'"));
  assert.ok(html.includes("http://localhost:7879"));
  assert.ok(!html.includes("https://cdn"));
});
