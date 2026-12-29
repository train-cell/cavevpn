import { describe, expect, it } from "vitest";
import { isKey, keyCode, readInvite } from "../../src/api/invite";

const key = Buffer.from(Array.from({ length: 32 }, (_, i) => i)).toString("base64");

describe("keys and invitations", () => {
  // The same value is in the tests of the Go package that the gateway, cavectl
  // and the app use. If one side changes, people would compare two codes.
  it("shows the same code as every other part", async () => expect(await keyCode(key)).toBe("630D-CD29-66C4-3366-9112-5448"));

  it("knows a whole key from a part of one", () => {
    expect(isKey(key)).toBe(true);
    expect([key.slice(1), `${key}=`, key.replace("=", "A"), Buffer.alloc(32).toString("base64"), "", "hello"].map(isKey)).toEqual([false, false, false, false, false, false]);
  });

  it("reads an invitation and survives anything else", () => {
    const content = { gatewayKey: key, endpoints: ["203.0.113.7:51820"], addresses: ["10.83.100.2"], dns: ["10.83.100.1"], confirm: "10.83.100.1:7880", mtu: 1420 };
    const text = `cavevpn-invite:${Buffer.concat([Buffer.alloc(4), Buffer.from(JSON.stringify(content))]).toString("base64url")}`;
    expect(readInvite(text)).toEqual(content);
    expect(readInvite(`${text.slice(0, 40)}\n ${text.slice(40)}`)).toEqual(content);
    expect(["", "cavevpn-invite:", "cavevpn-invite:%%%", text.slice(0, 50)].map(readInvite)).toEqual([null, null, null, null]);
  });
});
