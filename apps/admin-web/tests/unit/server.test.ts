import { readdirSync, readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { render } from "../../scripts/write-types.mjs";
import { WARNINGS } from "../../src/shell/ChangeFlow";
import { CODES, DETAILS } from "../../src/text/reasons";
import { AUDIT } from "../../src/views/Activity";

const root = new URL("../../../../", import.meta.url);
const read = (path: string): string => readFileSync(new URL(path, root), "utf8");
const source = (...folders: string[]): string =>
  folders
    .flatMap((f) => readdirSync(new URL(`${f}/`, root)).filter((n) => n.endsWith(".go") && !n.endsWith("_test.go")).map((n) => read(`${f}/${n}`)))
    .join("\n");
const found = (text: string, pattern: RegExp): string[] => [...new Set([...text.matchAll(pattern)].map((m) => m[1]!))].sort();

// The panel and the server are written in two languages. These tests read the
// server's source, so a reason that is new there cannot stay without words here.
describe("the panel knows what the server can say", () => {
  it("has the types of today's schema", () => {
    expect(readFileSync(new URL("../../src/api/types.ts", import.meta.url), "utf8")).toBe(render());
  });

  it("explains every reason", () => {
    // These mean that the panel itself sent something wrong.
    const ownMistakes = ["before", "body", "content-type", "file", "host", "idempotency-key", "if-match", "kind", "method", "origin", "panel", "request-token", "route", "too-large", "window"];
    const details = found(source("internal/api", "internal/changes", "internal/enrollment", "internal/gatewaydaemon"), /[rR]efuse[A-Za-z]*\("[A-Z_]+", *"([a-z-]+)"/g);
    expect(details.length).toBeGreaterThan(40);
    expect(details.filter((d) => !(d in DETAILS) && !ownMistakes.includes(d))).toEqual([]);
  });

  it("explains every reason code", () => {
    const schema = JSON.parse(read("api/gateway-api.schema.json")) as { $defs: { Problem: { properties: { reasonCode: { enum: string[] } } } } };
    const never = ["POLICY_MANAGED"]; // only the desktop app is managed by an organisation
    const sent = source("internal/api", "internal/changes", "internal/enrollment", "internal/gatewaydaemon", "internal/nethelper", "internal/gatewaystore");
    expect(never.filter((code) => sent.includes(`"${code}"`))).toEqual([]);
    expect(schema.$defs.Problem.properties.reasonCode.enum.filter((c) => !(c in CODES) && !never.includes(c))).toEqual([]);
  });

  it("names every entry of the log", () => {
    const types = found(source("internal/api", "internal/changes", "internal/enrollment", "internal/gatewaystore"), /"((?:session|admin|device|change|settings|backup|audit|history)\.[a-z]+|group\.reopened)"/g).filter((t) => t !== "device.group");
    expect(types.length).toBeGreaterThan(14);
    expect(types.filter((t) => !(t in AUDIT))).toEqual([]);
  });

  it("puts every warning of a preview in words", () => {
    const text = read("internal/changes/changes.go");
    const warnings = found(text.slice(text.indexOf("func warnings(")), /\badd\("([a-z-]+)"\)/g);
    expect(warnings.length).toBeGreaterThan(5);
    expect(warnings.filter((w) => !(w in WARNINGS))).toEqual([]);
  });
});
