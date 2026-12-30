import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { NO_VALUES, fieldOf, typedText, unwritable, type TypedKey, type TypedValues } from "../../src/views/typedExit";

interface Case {
  name: string;
  values: TypedValues;
  privateKey?: string;
  presharedKey?: string;
  devicePublicKey?: string;
  format: string;
  text: string;
  problems: string[];
}
/** The tests of the service read the same texts, and say which problems they have. */
const { cases } = JSON.parse(readFileSync(new URL("../../../../packages/contracts/v1/flows/typed-exit.json", import.meta.url), "utf8")) as { cases: Case[] };
const keyOf = (c: Case): TypedKey => (c.devicePublicKey === undefined ? { privateKey: c.privateKey!, presharedKey: c.presharedKey! } : { devicePublicKey: c.devicePublicKey });

describe("an exit that was typed", () => {
  for (const c of cases) {
    it(`becomes the text of a file: ${c.name}`, () => {
      expect(unwritable(c.values, keyOf(c))).toEqual({});
      expect(typedText(c.values, keyOf(c))).toEqual({ format: c.format, text: c.text });
    });
  }

  it("has a field for every problem of the service", () => {
    const names = { wireguard: ["Endpoint", "PublicKey", "PrivateKey", "PresharedKey", "Address", "DNS", "AllowedIPs", "MTU", "PersistentKeepalive"], "cavevpn-exit": ["endpoint", "exitPublicKey", "devicePublicKey", "deviceAddresses", "tunnelDns", "allowedIps", "mtu", "keepalive"] };
    for (const [format, all] of Object.entries(names)) {
      const told = new Set(cases.filter((c) => c.format === format).flatMap((c) => c.problems.map((p) => p.split(" ")[0])));
      expect(new Set(all.map(fieldOf))).toEqual(told);
    }
    expect(fieldOf("file")).toBeNull();
    expect(fieldOf("constructor")).toBeNull();
  });

  it("is not written when something is missing or would become another line", () => {
    expect(unwritable(NO_VALUES, { privateKey: " ", presharedKey: "" })).toEqual({ server: "MISSING", serverKey: "MISSING", ownKey: "MISSING", addresses: "MISSING" });
    expect(unwritable({ ...NO_VALUES, networks: "" }, { devicePublicKey: "" })).toMatchObject({ ownKey: "MISSING", networks: "MISSING" });
    const line = { ...cases[0]!.values, server: "203.0.113.7:51820\nPostUp = sh", dns: "10.8.0.1 # mine", mtu: "1e3", keepalive: "off" };
    expect(unwritable(line, { privateKey: "a\rb", presharedKey: "#" })).toEqual({ server: "MALFORMED_LINE", dns: "MALFORMED_LINE", mtu: "INVALID_NUMBER", keepalive: "INVALID_NUMBER", ownKey: "MALFORMED_LINE", presharedKey: "MALFORMED_LINE" });
  });
});
