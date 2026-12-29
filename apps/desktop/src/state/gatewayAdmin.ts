import { AgentError, type RequestOf } from "@cavevpn/contracts";
import type { Agent } from "./agent";
import { apiError } from "../bridge/errors";
import { isRecord } from "../lib/keep";

export interface GatewayDevice {
  deviceId: string;
  name: string;
  group: string | null;
  fingerprint: string | null;
  status: "pending" | "active" | "revoked" | "expired" | "unknown";
  createdAt: string | null;
  expiresAt: string | null;
}
export interface GatewayGroup {
  id: string;
  name: string;
  policyMode: string | null;
}
export interface AuditEvent {
  at: string;
  kind: string;
  result: string;
}

const text = (value: unknown): string | null => (typeof value === "string" && value !== "" ? value : null);
const list = (body: Record<string, unknown>, key: string): Record<string, unknown>[] => (Array.isArray(body[key]) ? body[key].filter(isRecord) : Array.isArray(body["items"]) ? body["items"].filter(isRecord) : []);
const STATUSES: readonly string[] = ["pending", "active", "revoked", "expired"];

/** The gateway may be older or newer than this app, so nothing here trusts a shape. */
export const readDevices = (body: Record<string, unknown>): GatewayDevice[] =>
  list(body, "devices").flatMap((d) => {
    const deviceId = text(d["deviceId"]);
    if (!deviceId) return [];
    const status = text(d["status"]);
    return [
      {
        deviceId,
        name: text(d["name"]) ?? deviceId,
        group: text(d["group"]),
        fingerprint: text(d["fingerprint"]),
        status: status && STATUSES.includes(status) ? (status as GatewayDevice["status"]) : "unknown",
        createdAt: text(d["createdAt"]),
        expiresAt: text(d["expiresAt"]),
      },
    ];
  });

export const readGroups = (body: Record<string, unknown>): GatewayGroup[] =>
  list(body, "groups").flatMap((g) => {
    const id = text(g["id"]);
    return id ? [{ id, name: text(g["name"]) ?? id, policyMode: text(g["policyMode"]) }] : [];
  });

export const readAudit = (body: Record<string, unknown>): AuditEvent[] =>
  list(body, "events").flatMap((e) => {
    const [at, kind] = [text(e["at"]), text(e["kind"])];
    return at && kind ? [{ at, kind, result: text(e["result"]) ?? "" }] : [];
  });

export const newKey = (): string => crypto.randomUUID();

/** One call to the gateway. An answer outside of 2xx becomes an ordinary error. */
export async function askGateway(agent: Agent, request: RequestOf<"gatewayAdmin.request">): Promise<Record<string, unknown>> {
  const { status, body } = await agent.bridge.call("gatewayAdmin.request", request);
  if (status >= 200 && status < 300) return body;
  if (status === 409 || status === 412) throw new AgentError(apiError("STALE_REVISION"));
  if (status === 429) throw new AgentError(apiError("BUSY"));
  if (status === 401 || status === 403) throw new AgentError(apiError("PERMISSION_DENIED"));
  if (status === 404) throw new AgentError(apiError("NOT_FOUND"));
  throw new AgentError(apiError("INTERNAL"));
}
