import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import type { AppRequest } from "@cavevpn/admin-web";
import { AgentError, type ApiError } from "@cavevpn/contracts";
import { apiError } from "../../src/bridge/errors";
import { DEMO_START } from "../../src/demo/clock";
import { DemoGateway } from "../../src/demo/gateway";
import { askGateway, endedItself, ends, isOver, newKey, openGateway, refusal, sameCode, sendGateway, signIn, signOut } from "../../src/state/gatewayAdmin";
import { TARGET, generate, readSchema, type Schema } from "../../tools/gateway-types";
import { freezeTime, HandBridge } from "./helpers";

const schema = readSchema();
const KNOWN = new Set(["$ref", "description", "type", "enum", "const", "anyOf", "items", "properties", "required", "additionalProperties", "minimum", "maximum", "format"]);

/** What is wrong with a value. A rule that this does not know stops the test instead of passing it. */
function faults(value: unknown, rule: Schema, where = "$"): string[] {
  const unknown = Object.keys(rule).filter((key) => !KNOWN.has(key));
  if (unknown.length) throw new Error(`cannot check ${unknown.join(", ")} at ${where}`);
  if (rule.$ref) return faults(value, schema.$defs![rule.$ref.split("/").at(-1)!]!, where);
  if (rule.anyOf) return rule.anyOf.some((option) => faults(value, option, where).length === 0) ? [] : [`${where}: fits no option`];
  if (rule.const !== undefined) return value === rule.const ? [] : [`${where}: is not ${String(rule.const)}`];
  if (rule.enum) return rule.enum.includes(value) ? [] : [`${where}: ${String(value)} is not allowed`];
  const kind = value === null ? "null" : Array.isArray(value) ? "array" : Number.isInteger(value) ? "integer" : typeof value;
  const kinds = [rule.type].flat();
  if (!kinds.includes(kind) && !(kind === "integer" && kinds.includes("number"))) return [`${where}: is ${kind}`];
  if (kind === "integer" && rule.minimum !== undefined && (value as number) < rule.minimum) return [`${where}: is too small`];
  if (kind === "integer" && rule.maximum !== undefined && (value as number) > rule.maximum) return [`${where}: is too large`];
  if (kind === "string" && rule.format === "date-time" && Number.isNaN(Date.parse(value as string))) return [`${where}: is no time`];
  if (kind === "array") return (value as unknown[]).flatMap((item, i) => faults(item, rule.items ?? {}, `${where}[${i}]`));
  if (kind !== "object") return [];
  const more = rule.additionalProperties;
  if (!rule.properties && typeof more === "object") return Object.entries(value as object).flatMap(([name, item]) => faults(item, more, `${where}.${name}`));
  const [object, fields] = [value as Record<string, unknown>, rule.properties ?? {}];
  return [
    ...(rule.required ?? []).filter((name) => !(name in object)).map((name) => `${where}.${name}: is missing`),
    ...Object.keys(object).filter((name) => rule.additionalProperties === false && !(name in fields)).map((name) => `${where}.${name}: is not in the schema`),
    ...Object.entries(fields).flatMap(([name, field]) => (name in object ? faults(object[name], field, `${where}.${name}`) : [])),
  ];
}
const against = (value: unknown, name: string): string[] => faults(value, { $ref: `#/$defs/${name}` });

const KEY = `${"A".repeat(43)}=`;
const WISH = "one-wish-one-key";
const CODE = "1A2B-3C4D-5E6F-7081-92A3-B4C5";
const get = (path: string): AppRequest => ({ method: "GET", path });
const post = (path: string, body: Record<string, unknown> = {}, idempotencyKey = newKey()): AppRequest => ({ method: "POST", path, body, idempotencyKey });
const approve = (id: string): AppRequest => post(`/v1/enrollments/${id}/confirm`, { publicKey: KEY, fingerprint: CODE });
const revoke = (id: string, key?: string): AppRequest => post(`/v1/devices/${id}/revoke`, {}, key);

function world(): { gateway: DemoGateway; agent: { bridge: HandBridge }; clock: ReturnType<typeof freezeTime>; keys: (string | undefined)[] } {
  const clock = freezeTime();
  const gateway = new DemoGateway(clock, "A17F-0B52-9E3C-771D-42C8-06EB");
  const keys: (string | undefined)[] = [];
  const bridge = new HandBridge();
  bridge.answers["gatewayAdmin.request"] = (request) => {
    keys.push(request.idempotencyKey);
    return gateway.answer(request) as { status: number; body: Record<string, unknown> };
  };
  bridge.answers["gatewayAdmin.read"] = ({ sessionId, path, query }) => gateway.answer({ sessionId, method: "GET", path, ...(query ? { body: query } : {}) }) as { status: number; body: Record<string, unknown> };
  return { gateway, agent: { bridge }, clock, keys };
}
const word = async (promise: Promise<unknown>): Promise<string | null> => promise.then(() => "accepted", (cause: unknown) => (cause instanceof AgentError ? refusal(cause.detail) : "not an agent error"));

describe("the shapes of the gateway", () => {
  it("are generated from its schema and are up to date", () => {
    expect(readFileSync(TARGET, "utf8")).toBe(generate(schema));
  });

  it("are the ones that the demo gateway answers with, refusals included", () => {
    const { gateway } = world();
    const answer = (request: AppRequest, shape: string): Record<string, unknown> => {
      const { body } = gateway.answer({ sessionId: "s", idempotencyKey: newKey(), ...request });
      expect(against(body, shape), `${request.method} ${request.path}`).toEqual([]);
      return body as Record<string, unknown>;
    };
    answer(revoke("dev-laptop"), "Problem");
    answer(signIn("nope"), "Problem");
    answer(signIn("demo"), "SignedIn");
    answer(post("/v1/session/password", { password: "demo" }), "SignedIn");
    const reads = { identity: "Identity", session: "Session", status: "Status", capabilities: "Capabilities", devices: "Devices", groups: "Groups", profiles: "Profiles", policy: "Policy", exits: "Exits", filters: "Filters", resolvers: "Resolvers", settings: "Settings", audit: "Audit", "metrics/summary": "Metrics", "changes/current": "CurrentChange" };
    for (const [path, shape] of Object.entries(reads)) answer(get(`/v1/${path}`), shape);
    answer(post("/v1/filters/explain", { domain: "ads.example.com", profileId: "home" }), "Explanation");
    answer(approve("dev-phone"), "Device");
    const { device } = answer(post("/v1/enrollments", { name: "Tablet", groupId: "family" }), "Enrollment") as { device: { id: string } };
    answer({ method: "DELETE", path: `/v1/enrollments/${device.id}` }, "Empty");
    answer({ method: "PUT", path: "/v1/settings", body: { historyEnabled: false } }, "Settings");
    answer(revoke("dev-laptop"), "Device");
    answer(signOut, "Empty");
  });

  it("are the ones of a change in the demo, which counts its minute and goes back by itself", () => {
    const { gateway, clock } = world();
    const send = (request: AppRequest): Record<string, unknown> => gateway.answer({ sessionId: "s", idempotencyKey: newKey(), ...request }).body as Record<string, unknown>;
    const resolver = (): unknown => send(get("/v1/policy"))["resolver"];
    for (const end of ["confirm", "rollback", "nobody"]) {
      const preview = send(post("/v1/changes/preview", { kind: "resolver.set", resolverId: "mullvad-dns" }));
      expect(against(preview, "Preview")).toEqual([]);
      const change = send(post(`/v1/changes/${String(preview["changeId"])}/apply`));
      expect([against(change, "Change"), change["stage"]]).toEqual([[], "waiting"]);
      if (end === "nobody") clock.advance(61_000);
      else send(post(`/v1/changes/${String(preview["changeId"])}/${end}`));
      expect(send(get("/v1/changes/current"))["change"]).toMatchObject({ stage: end === "confirm" ? "confirmed" : "rolled-back" });
      expect(resolver()).toBe("mullvad-dns");
    }
  });

  it("are checked by a check that can fail", () => {
    const { gateway } = world();
    const body = gateway.answer({ sessionId: "s", ...get("/v1/devices") }).body as { devices: Record<string, unknown>[] };
    const { id, ...rest } = body.devices[0]!;
    expect(against({ ...body, devices: [{ ...rest, deviceId: id }] }, "Devices")).toEqual(["$.devices[0].id: is missing", "$.devices[0].deviceId: is not in the schema"]);
    expect(against({ ...body, devices: [{ ...body.devices[0], status: "approved" }] }, "Devices")).toEqual(["$.devices[0].status: approved is not allowed"]);
    expect(against({ ...(gateway.answer({ sessionId: "s", ...get("/v1/policy") }).body as object), drops: { drop_dns: "7" } }, "Policy")).toEqual(["$.drops: fits no option"]);
  });
});

describe("asking the gateway", () => {
  it("keeps the word that explains a refusal, whatever the number of the status is", async () => {
    const { gateway, agent } = world();
    for (const detail of ["key-used", "change-waiting", "same-connection"]) {
      gateway.refuseNext = { status: 409, reasonCode: "CONFLICT", detail };
      expect(await word(askGateway(agent, "s", approve("dev-phone")))).toBe(detail);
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
    expect(await word(askGateway(agent, "s", revoke("dev-laptop", WISH)))).toBe("password-again");
    await askGateway(agent, "s", post("/v1/session/password", { password: "demo" }));
    const first = await askGateway(agent, "s", revoke("dev-laptop", WISH));
    expect(first["status"]).toBe("revoked");
    expect(await askGateway(agent, "s", revoke("dev-laptop", WISH))).toEqual(first);
    // Everything that is not a read has a key, or the service refuses to pass it on.
    expect(keys.every((key) => /^[A-Za-z0-9_-]{8,64}$/.test(key ?? ""))).toBe(true);
    expect(keys.map((key) => key === WISH)).toEqual([false, true, false, true, true]);
  });

  it("gives an approved device five minutes and nothing more to approve", async () => {
    const { agent } = world();
    const phone = await askGateway(agent, "s", approve("dev-phone"));
    expect([phone["status"], phone["code"], Date.parse(phone["expiresAt"] as string) - DEMO_START]).toEqual(["pending", CODE, 300_000]);
    expect(await word(askGateway(agent, "s", approve("dev-phone")))).toBe("enrollment-over");
  });

  it("reads on the way on which nothing else waits, and changes on the other", async () => {
    const { agent } = world();
    await sendGateway(agent, "s", { ...get("/v1/audit"), body: { limit: 20 } });
    await sendGateway(agent, "s", { method: "PUT", path: "/v1/settings", body: { auditEnabled: true }, ifMatch: 7, idempotencyKey: WISH });
    expect(agent.bridge.calls).toEqual([
      { command: "gatewayAdmin.read", payload: { sessionId: "s", path: "/v1/audit", query: { limit: 20 } } },
      { command: "gatewayAdmin.request", payload: { sessionId: "s", method: "PUT", path: "/v1/settings", idempotencyKey: WISH, ifMatch: 7, body: { auditEnabled: true } } },
    ]);
  });
});

describe("a gateway that needs longer than the service may take", () => {
  const working = (): AgentError => new AgentError(apiError("TIMEOUT"));
  /** Lets everything that waits for the clock go on, one step at a time. */
  const run = async (clock: ReturnType<typeof freezeTime>, ms: number): Promise<void> => {
    for (let gone = 0; gone < ms; gone += 200) {
      await new Promise((done) => setTimeout(done));
      clock.advance(200);
    }
  };

  it("is asked again with the same words, and its answer arrives", async () => {
    const { agent, clock } = world();
    const { answers, calls } = agent.bridge;
    let left = 3;
    const answer = answers["gatewayAdmin.request"]!;
    answers["gatewayAdmin.request"] = (request) => {
      if (left-- > 0) throw left === 1 ? new AgentError(apiError("STALE_REVISION")) : working();
      return answer(request);
    };
    const reply = askGateway(agent, "s", approve("dev-phone"));
    await run(clock, 800);
    expect((await reply)["status"]).toBe("pending");
    expect(calls).toHaveLength(4);
    expect(new Set(calls.map((call) => JSON.stringify(call))).size).toBe(1);
    left = 1;
    answers["gatewayAdmin.open"] = () => {
      if (left-- > 0) throw working();
      return { sessionId: "adm", expiresAt: "2026-12-29T10:15:00Z" };
    };
    const opened = openGateway(agent, { gatewayId: "gw-1", fingerprint: CODE, sshTarget: null });
    await run(clock, 400);
    expect((await opened).sessionId).toBe("adm");
  });

  it("is not waited for without an end", async () => {
    const { agent, clock } = world();
    agent.bridge.answers["gatewayAdmin.read"] = () => {
      throw working();
    };
    const reply = sendGateway(agent, "s", get("/v1/status")).catch((cause: unknown) => (cause as AgentError).detail.reasonCode);
    await run(clock, 101_000);
    expect(await reply).toBe("TIMEOUT");
  });

  it("is a different thing from a gateway that cannot be reached, which is said at once", async () => {
    const { agent } = world();
    for (const error of [{ ...apiError("TIMEOUT"), safeParams: { reason: "GATEWAY_SILENT" } }, apiError("TIMEOUT", false), apiError("AGENT_UNREACHABLE")] satisfies ApiError[]) {
      agent.bridge.calls.length = 0;
      agent.bridge.answers["gatewayAdmin.read"] = () => {
        throw new AgentError(error);
      };
      await expect(sendGateway(agent, "s", get("/v1/status"))).rejects.toMatchObject({ detail: error });
      expect(agent.bridge.calls).toHaveLength(1);
    }
  });
});

describe("the end of a session", () => {
  const error = (reason?: string): ApiError => ({ ...apiError("EXIT_MISMATCH"), ...(reason ? { safeParams: { reason } } : {}) });
  it("comes when the service closed the channel or somebody else answers, and not with every refusal", () => {
    expect([ends(error("ADMIN_SESSION_OVER")), isOver(error("ADMIN_SESSION_OVER"))]).toEqual([true, true]);
    expect([ends(error("SSH_HOST_CHANGED")), isOver(error("SSH_HOST_CHANGED"))]).toEqual([true, false]);
    expect([ends(error("GATEWAY_KEY_DIFFERS")), ends(error("GATEWAY_SILENT")), ends(error())]).toEqual([true, false, false]);
  });

  it("comes with the revocation of this computer, and of no other", () => {
    const reply = (code: string, status = 200): { status: number; body: Record<string, unknown> } => ({ status, body: { code } });
    expect(endedItself(revoke("dev-laptop"), reply(CODE), CODE.toLowerCase())).toBe(true);
    expect(endedItself(revoke("dev-tv"), reply("A17F-0B52-9E3C-771D-42C8-06EB"), CODE)).toBe(false);
    expect(endedItself(revoke("dev-laptop"), reply(CODE, 409), CODE)).toBe(false);
    expect(endedItself(approve("dev-laptop"), reply(CODE), CODE)).toBe(false);
    expect(endedItself(revoke("dev-laptop"), reply(""), "")).toBe(false);
  });
});

describe("codes", () => {
  it("are the same however they are grouped, and nothing is equal to an empty one", () => {
    expect(sameCode("a17f0b52", "A17F-0B52")).toBe(true);
    expect(sameCode("A17F-0B52", "A17F-0B53")).toBe(false);
    expect(sameCode("", "")).toBe(false);
  });
});
