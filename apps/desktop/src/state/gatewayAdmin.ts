import { AgentError, type RequestOf } from "@cavevpn/contracts";
import { apiError, toApiError } from "../bridge/errors";
import { isRecord } from "../lib/keep";
import type { Agent } from "./agent";
import type * as Api from "./gateway.gen";

type Status = Api.Device["status"];

export interface GatewayDevice extends Pick<Api.Device, "id" | "name" | "groupId" | "code" | "expiresAt" | "connected" | "lastHandshake" | "inForce"> {
  status: Status | "unknown";
}
export type GatewayGroup = Pick<Api.Group, "id" | "name" | "profileId" | "held">;
export interface GatewayProfile extends Pick<Api.Profile, "id" | "name"> {
  mode: Api.Profile["mode"] | null;
}
export type AuditEvent = Pick<Api.Audit["events"][number], "at" | "type" | "result">;

const text = (value: unknown): string | null => (typeof value === "string" && value !== "" ? value : null);
const flag = (value: unknown): boolean | null => (typeof value === "boolean" ? value : null);
/** Written as records, so that a new value in the schema does not compile until it is handled. */
const STATUSES: Record<Status, true> = { invited: true, pending: true, active: true, revoked: true, expired: true };
const MODES: Record<Api.Profile["mode"], true> = { HOME_GATEWAY: true, GATEWAY_EXIT: true, DNS_ONLY: true };
const oneOf = <K extends string>(known: Record<K, true>, value: unknown): K | null => (typeof value === "string" && Object.hasOwn(known, value) ? (value as K) : null);

/**
 * The gateway may be older or newer than this app, so no value is trusted. The
 * names do come from its schema: a wrong one does not compile.
 */
function rows<Body, Key extends keyof Body & string, Item, Out>(body: Record<string, unknown>, key: Key, read: (item: Partial<Record<keyof Item, unknown>>) => Out | null): Out[] {
  const list = body[key];
  return Array.isArray(list) ? list.filter(isRecord).flatMap((item) => read(item as Partial<Record<keyof Item, unknown>>) ?? []) : [];
}

export const readDevices = (body: Record<string, unknown>): GatewayDevice[] =>
  rows<Api.Devices, "devices", Api.Device, GatewayDevice>(body, "devices", (d) => {
    const id = text(d.id);
    return id
      ? {
          id,
          name: text(d.name) ?? id,
          groupId: text(d.groupId) ?? "",
          code: text(d.code) ?? "",
          status: oneOf(STATUSES, d.status) ?? "unknown",
          expiresAt: text(d.expiresAt),
          connected: flag(d.connected),
          lastHandshake: text(d.lastHandshake),
          inForce: flag(d.inForce),
        }
      : null;
  });

export const readGroups = (body: Record<string, unknown>): GatewayGroup[] =>
  rows<Api.Groups, "groups", Api.Group, GatewayGroup>(body, "groups", (g) => {
    const id = text(g.id);
    return id ? { id, name: text(g.name) ?? id, profileId: text(g.profileId) ?? "", held: g.held === true } : null;
  });

export const readProfiles = (body: Record<string, unknown>): GatewayProfile[] =>
  rows<Api.Profiles, "profiles", Api.Profile, GatewayProfile>(body, "profiles", (p) => {
    const id = text(p.id);
    return id ? { id, name: text(p.name) ?? id, mode: oneOf(MODES, p.mode) } : null;
  });

export const readAudit = (body: Record<string, unknown>): AuditEvent[] =>
  rows<Api.Audit, "events", AuditEvent, AuditEvent>(body, "events", (e) => {
    const [at, type] = [text(e.at), text(e.type)];
    return at && type ? { at, type, result: text(e.result) ?? "" } : null;
  });

/** Codes are shown in groups. How they are grouped says nothing. */
export const sameCode = (a: string, b: string): boolean => {
  const plain = (code: string): string => code.replace(/[^0-9a-f]/gi, "").toUpperCase();
  return plain(a) !== "" && plain(a) === plain(b);
};

export const newKey = (): string => crypto.randomUUID();

type Call = Omit<RequestOf<"gatewayAdmin.request">, "sessionId" | "idempotencyKey">;
export const signIn = (password: string): Call => ({ method: "POST", path: "/v1/session", body: { password } satisfies Api.Password });
export const signOut: Call = { method: "DELETE", path: "/v1/session" };
export const giveAgain = (password: string): Call => ({ method: "POST", path: "/v1/session/password", body: { password } satisfies Api.Password });
export const approve = (id: string, publicKey: string, fingerprint: string): Call => ({ method: "POST", path: `/v1/enrollments/${encodeURIComponent(id)}/confirm`, body: { publicKey, fingerprint } satisfies Api.DeviceKey });
export const withdraw = (id: string): Call => ({ method: "DELETE", path: `/v1/enrollments/${encodeURIComponent(id)}` });
export const revoke = (id: string): Call => ({ method: "POST", path: `/v1/devices/${encodeURIComponent(id)}/revoke` });
export const LISTS = { devices: "/v1/devices", groups: "/v1/groups", profiles: "/v1/profiles", audit: "/v1/audit" } as const;

/** The word with which the gateway narrows a refusal down, or null when it was not the gateway. */
export function refusal(error: { safeParams?: Record<string, unknown> } | null): string | null {
  return error?.safeParams?.["gateway"] === true ? (text(error.safeParams["detail"]) ?? "") : null;
}

/** Both the gateway and the service end a session. The service closes the channel, the gateway forgets who signed in. */
export const sessionIsOver = (error: Parameters<typeof refusal>[0]): boolean => refusal(error) === "sign-in" || error?.safeParams?.["reason"] === "ADMIN_SESSION_OVER";

/**
 * One call to the gateway. A refusal keeps the reason and the word that the
 * gateway sent. The number of the HTTP status is too coarse to explain anything.
 * Everything but reading needs a key. Pass one to repeat the same wish.
 */
export async function askGateway(agent: Pick<Agent, "bridge">, sessionId: string, call: Call, idempotencyKey = newKey()): Promise<Record<string, unknown>> {
  const { status, body } = await agent.bridge.call("gatewayAdmin.request", { sessionId, ...call, ...(call.method === "GET" ? {} : { idempotencyKey }) });
  if (status >= 200 && status < 300) return body;
  const problem = body as Partial<Record<keyof Api.Problem, unknown>>;
  const known = text(problem.reasonCode) ? toApiError(problem) : apiError("INTERNAL");
  const detail = isRecord(problem.safeParams) ? text(problem.safeParams["detail"]) : null;
  throw new AgentError({ ...known, safeParams: { gateway: true, ...(detail && /^[a-z0-9-]{1,40}$/.test(detail) ? { detail } : {}) } });
}
