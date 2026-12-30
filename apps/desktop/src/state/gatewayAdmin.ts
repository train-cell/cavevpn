import type { AppRequest } from "@cavevpn/admin-web";
import { AgentError, type ApiError } from "@cavevpn/contracts";
import { apiError, toApiError } from "../bridge/errors";
import { clock } from "../lib/clock";
import { isRecord } from "../lib/keep";
import type { Agent } from "./agent";
import type * as Api from "./gateway.gen";

const text = (value: unknown): string | null => (typeof value === "string" && value !== "" ? value : null);

/** Codes are shown in groups. How they are grouped says nothing. */
export const sameCode = (a: string, b: string): boolean => {
  const plain = (code: string): string => code.replace(/[^0-9a-f]/gi, "").toUpperCase();
  return plain(a) !== "" && plain(a) === plain(b);
};

export const newKey = (): string => crypto.randomUUID();

export const signIn = (password: string): AppRequest => ({ method: "POST", path: "/v1/session", body: { password } satisfies Api.Password });
export const signOut: AppRequest = { method: "DELETE", path: "/v1/session" };

/** The word with which the gateway narrows a refusal down, or null when it was not the gateway. */
export function refusal(error: { safeParams?: Record<string, unknown> } | null): string | null {
  return error?.safeParams?.["gateway"] === true ? (text(error.safeParams["detail"]) ?? "") : null;
}

/**
 * What ends the administration at once: the service has closed the channel, or
 * somebody else answers at the other end. The person compares and signs in anew.
 */
const ENDS: ReadonlySet<unknown> = new Set(["ADMIN_SESSION_OVER", "GATEWAY_KEY_DIFFERS", "GATEWAY_CODE_DIFFERS", "SSH_HOST_CHANGED", "SSH_HOST_UNKNOWN", "SSH_LOGIN_REFUSED", "SSH_SETTINGS", "SSH_UNSUPPORTED"]);
export const ends = (error: ApiError): boolean => ENDS.has(error.safeParams?.["reason"]);
export const isOver = (error: ApiError): boolean => error.safeParams?.["reason"] === "ADMIN_SESSION_OVER";

/** The gateway itself gives a change ninety seconds. */
const LONGEST_MS = 100_000;
const AGAIN_MS = 200;
const pause = (): Promise<void> => new Promise((done) => void clock().after(AGAIN_MS, done));

/**
 * The service answers within two seconds, also when the gateway needs longer.
 * It then goes on with the work, and the same question again gets its answer.
 * A change of this computer in the meantime is no answer either: the gateway
 * has not heard of the request then.
 */
async function patiently<T>(ask: () => Promise<T>): Promise<T> {
  for (const until = clock().mono() + LONGEST_MS; ; ) {
    try {
      return await ask();
    } catch (cause) {
      const error = cause instanceof AgentError ? cause.detail : null;
      const working = error !== null && (error.reasonCode === "STALE_REVISION" || (error.reasonCode === "TIMEOUT" && error.retryable && error.safeParams?.["reason"] === undefined));
      if (!working || clock().mono() >= until) throw cause;
    }
    await pause();
  }
}

type Bridge = Pick<Agent, "bridge">;
export const openGateway = (agent: Bridge, request: { gatewayId: string; fingerprint: string; sshTarget: string | null }): Promise<{ sessionId: string; expiresAt: string }> => patiently(() => agent.bridge.call("gatewayAdmin.open", request));

/** One request to the gateway and what it said, whatever that was. Reading goes a way of its own, on which nothing else waits. */
export function sendGateway(agent: Bridge, sessionId: string, { method, path, body, ifMatch, idempotencyKey = newKey() }: AppRequest): Promise<{ status: number; body: Record<string, unknown> }> {
  if (method === "GET") return patiently(() => agent.bridge.call("gatewayAdmin.read", { sessionId, path, ...(body ? { query: body } : {}) }));
  return patiently(() => agent.bridge.call("gatewayAdmin.request", { sessionId, method, path, idempotencyKey, ...(body ? { body } : {}), ...(ifMatch === undefined ? {} : { ifMatch }) }));
}

/** The same, with a refusal as an error. It keeps the word that the gateway sent, because the number of the status explains nothing. */
export async function askGateway(agent: Bridge, sessionId: string, request: AppRequest): Promise<Record<string, unknown>> {
  const { status, body } = await sendGateway(agent, sessionId, request);
  if (status >= 200 && status < 300) return body;
  const problem = body as Partial<Record<keyof Api.Problem, unknown>>;
  const known = text(problem.reasonCode) ? toApiError(problem) : apiError("INTERNAL");
  const detail = isRecord(problem.safeParams) ? text(problem.safeParams["detail"]) : null;
  throw new AgentError({ ...known, safeParams: { gateway: true, ...(detail && /^[a-z0-9-]{1,40}$/.test(detail) ? { detail } : {}) } });
}

/** Whether this computer has just ended its own access. Its session goes with it. */
export const endedItself = ({ method, path }: AppRequest, reply: { status: number; body: Record<string, unknown> }, ownCode: string): boolean =>
  method === "POST" && /^\/v1\/devices\/[^/]+\/revoke$/.test(path) && reply.status === 200 && sameCode(text(reply.body["code"]) ?? "", ownCode);
