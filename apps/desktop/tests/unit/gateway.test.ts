import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { AgentError } from "@cavevpn/contracts";
import { DEMO_START } from "../../src/demo/clock";
import { DemoGateway } from "../../src/demo/gateway";
import { approve, askGateway, giveAgain, LISTS, newKey, readAudit, readDevices, readGroups, readProfiles, refusal, revoke, sameCode, sessionIsOver, signIn, signOut, withdraw } from "../../src/state/gatewayAdmin";
import { TARGET, generate, readSchema, type Schema } from "../../tools/gateway-types";
import { freezeTime, HandBridge } from "./helpers";

const schema = readSchema();
const KNOWN = new Set(["$ref", "description", "type", "enum", "const", "anyOf", "items", "properties", "required", "additionalProperties", "minimum", "format"]);

/** What is wrong with a value. A rule that this does not know stops the test instead of passing it. */
function faults(value: unknown, rule: Schema, where = "$"): string[] {
  const unknown = Object.keys(rule).filter((key) => !KNOWN.has(key));
  if (unknown.length) throw new Error(`cannot check ${unknown.join(", ")} at ${where}`);
  if (rule.$ref) return faults(value, schema.$defs![rule.$ref.split("/").at(-1)!]!, where);
  if (rule.anyOf) return rule.anyOf.some((option) => faults(value, option, where).length === 0) ? [] : [`${where}: fits no option`];
  if (rule.const !== undefined) return value === rule.const ? [] : [`${where}: is not ${String(rule.const)}`];
  if (rule.enum) return rule.enum.includes(value) ? [] : [`${where}: ${String(value)} is not allowed`];
  const kind = value === null ? "null" : Array.isArray(value) ? "array" : Number.isInteger(value) ? "integer" : typeof value;
  if (![rule.type].flat().includes(kind)) return [`${where}: is ${kind}`];
  if (kind === "integer" && rule.minimum !== undefined && (value as number) < rule.minimum) return [`${where}: is too small`];
  if (kind === "string" && rule.format === "date-time" && Number.isNaN(Date.parse(value as string))) return [`${where}: is no time`];
  if (kind === "array") return (value as unknown[]).flatMap((item, i) => faults(item, rule.items ?? {}, `${where}[${i}]`));
  if (kind !== "object") return [];
  const [object, fields] = [value as Record<string, unknown>, rule.properties ?? {}];
  return [
    ...(rule.required ?? []).filter((name) => !(name in object)).map((name) => `${where}.${name}: is missing`),
    ...Object.keys(object).filter((name) => rule.additionalProperties === false && !(name in fields)).map((name) => `${where}.${name}: is not in the schema`),
    ...Object.entries(fields).flatMap(([name, field]) => (name in object ? faults(object[name], field, `${where}.${name}`) : [])),
  ];
}
const against = (value: unknown, name: string): string[] => faults(value, { $ref: `#/$defs/${name}` });

/** The answers in the API description were recorded from the real gateway. */
function example(route: string): Record<string, unknown> {
  const text = readFileSync(new URL("../../../../api/openapi.yaml", import.meta.url), "utf8");
  const found = /example: (\{.*\})/.exec(text.slice(text.indexOf(`\n  ${route}:\n    get:`)))?.[1];
  return JSON.parse(found!) as Record<string, unknown>;
}

const KEY = `${"A".repeat(43)}=`;
const WISH = "one-wish-one-key";
const CODE = "1A2B-3C4D-5E6F-7081-92A3-B4C5";

function world(): { gateway: DemoGateway; agent: { bridge: HandBridge }; clock: ReturnType<typeof freezeTime>; keys: (string | undefined)[] } {
  const clock = freezeTime();
  const gateway = new DemoGateway(clock, "A17F-0B52-9E3C-771D-42C8-06EB");
  const keys: (string | undefined)[] = [];
  const bridge = new HandBridge();
  bridge.answers["gatewayAdmin.request"] = (request) => {
    keys.push(request.idempotencyKey);
    return gateway.answer(request) as { status: number; body: Record<string, unknown> };
  };
  return { gateway, agent: { bridge }, clock, keys };
}
const word = async (promise: Promise<unknown>): Promise<string | null> => promise.then(() => "accepted", (cause: unknown) => (cause instanceof AgentError ? refusal(cause.detail) : "not an agent error"));

describe("the shapes of the gateway", () => {
  it("are generated from its schema and are up to date", () => {
    expect(readFileSync(TARGET, "utf8")).toBe(generate(schema));
  });

  it("are the ones that the demo gateway answers with, refusals included", () => {
    const { gateway } = world();
    const send = (call: Parameters<typeof askGateway>[2]): { status: number; body: object } => gateway.answer({ sessionId: "s", ...call, idempotencyKey: newKey() });
    const early = send(revoke("dev-laptop"));
    expect([early.status, against(early.body, "Problem")]).toEqual([403, []]);
    expect(against(send(signIn("nope")).body, "Problem")).toEqual([]);
    expect(against(send(signIn("demo")).body, "SignedIn")).toEqual([]);
    expect(against(send(giveAgain("demo")).body, "SignedIn")).toEqual([]);
    for (const [path, name] of [[LISTS.devices, "Devices"], [LISTS.groups, "Groups"], [LISTS.profiles, "Profiles"], [LISTS.audit, "Audit"]] as const) expect(against(send({ method: "GET", path }).body, name), name).toEqual([]);
    expect(against(send(approve("dev-phone", KEY, CODE)).body, "Device")).toEqual([]);
    expect(against(send(revoke("dev-laptop")).body, "Device")).toEqual([]);
    expect(against(send(withdraw("dev-tv")).body, "Empty")).toEqual([]);
    expect(against(send(signOut).body, "Empty")).toEqual([]);
  });

  it("are checked by a check that can fail", () => {
    const { gateway } = world();
    const body = gateway.answer({ sessionId: "s", method: "GET", path: LISTS.devices }).body as { devices: Record<string, unknown>[] };
    const { id, ...rest } = body.devices[0]!;
    expect(against({ ...body, devices: [{ ...rest, deviceId: id }] }, "Devices")).toEqual(["$.devices[0].id: is missing", "$.devices[0].deviceId: is not in the schema"]);
    expect(against({ ...body, devices: [{ ...body.devices[0], status: "approved" }] }, "Devices")).toEqual(["$.devices[0].status: approved is not allowed"]);
  });

  it("are what this app sends", () => {
    expect(against(approve("d", KEY, CODE).body, "DeviceKey")).toEqual([]);
    expect(against(giveAgain("x").body, "Password")).toEqual([]);
  });

  it("are read from the answers that the real gateway gave", () => {
    const devices = readDevices(example(LISTS.devices));
    expect(devices.length).toBeGreaterThan(0);
    for (const d of devices) {
      expect(d.status).not.toBe("unknown");
      expect(d.groupId).not.toBe("");
    }
    const profiles = readProfiles(example(LISTS.profiles));
    const groups = readGroups(example(LISTS.groups));
    expect(groups.length).toBeGreaterThan(0);
    expect(profiles.every((p) => p.mode !== null)).toBe(true);
    expect(groups.some((g) => profiles.some((p) => p.id === g.profileId))).toBe(true);
    expect(readAudit(example(LISTS.audit))[0]).toMatchObject({ type: "change.confirmed", result: "ok" });
  });
});

describe("asking the gateway", () => {
  it("keeps the word that explains a refusal, whatever the number of the status is", async () => {
    const { gateway, agent } = world();
    for (const detail of ["key-used", "change-waiting", "same-connection"]) {
      gateway.refuseNext = { status: 409, reasonCode: "CONFLICT", detail };
      expect(await word(askGateway(agent, "s", approve("dev-phone", KEY, CODE), newKey()))).toBe(detail);
    }
  });

  it("does not repeat text that is no fixed word, and survives an answer without a shape", async () => {
    const { agent } = world();
    const { bridge } = agent;
    bridge.answers["gatewayAdmin.request"] = () => ({ status: 500, body: { reasonCode: "INTERNAL", safeParams: { detail: "open /etc/x: permission denied" } } });
    expect(await word(askGateway(agent, "s", signOut))).toBe("");
    bridge.answers["gatewayAdmin.request"] = () => ({ status: 502, body: {} });
    expect(await word(askGateway(agent, "s", signOut))).toBe("");
  });

  it("asks for the password again after five minutes and then repeats the same action once", async () => {
    const { agent, clock, keys } = world();
    await askGateway(agent, "s", signIn("demo"));
    clock.advance(5 * 60_000);
    expect(await word(askGateway(agent, "s", revoke("dev-laptop"), WISH))).toBe("password-again");
    await askGateway(agent, "s", giveAgain("demo"));
    const first = await askGateway(agent, "s", revoke("dev-laptop"), WISH);
    expect(first["status"]).toBe("revoked");
    expect(await askGateway(agent, "s", revoke("dev-laptop"), WISH)).toEqual(first);
    // Everything that is not a read has a key, or the service refuses to pass it on.
    expect(keys.every((key) => /^[A-Za-z0-9_-]{8,64}$/.test(key ?? ""))).toBe(true);
    expect(keys.map((key) => key === WISH)).toEqual([false, true, false, true, true]);
    await askGateway(agent, "s", { method: "GET", path: LISTS.devices });
    expect(keys.at(-1)).toBeUndefined();
    expect(await word(askGateway(agent, "s", withdraw("dev-tv"), WISH))).toBe("idempotency-key");
  });

  it("gives an approved device five minutes and nothing more to approve", async () => {
    const { agent } = world();
    const phone = readDevices({ devices: [await askGateway(agent, "s", approve("dev-phone", KEY, CODE), newKey())] })[0]!;
    expect([phone.status, phone.code, Date.parse(phone.expiresAt!) - DEMO_START]).toEqual(["pending", CODE, 300_000]);
    expect(await word(askGateway(agent, "s", approve("dev-phone", KEY, CODE), newKey()))).toBe("enrollment-over");
  });
});

describe("the end of a session", () => {
  it("is noticed whether the gateway or the service ended it", () => {
    expect(sessionIsOver({ safeParams: { reason: "ADMIN_SESSION_OVER" } })).toBe(true);
    expect(sessionIsOver({ safeParams: { gateway: true, detail: "sign-in" } })).toBe(true);
    // The same word from anybody else is not the gateway's.
    expect(sessionIsOver({ safeParams: { detail: "sign-in" } })).toBe(false);
    expect(sessionIsOver({ safeParams: { gateway: true, detail: "password-again" } })).toBe(false);
    expect(sessionIsOver(null)).toBe(false);
  });
});

describe("codes", () => {
  it("are the same however they are grouped, and nothing is equal to an empty one", () => {
    expect(sameCode("a17f0b52", "A17F-0B52")).toBe(true);
    expect(sameCode("A17F-0B52", "A17F-0B53")).toBe(false);
    expect(sameCode("", "")).toBe(false);
  });
});
