import type { Problem } from "./types";

export type Method = "GET" | "POST" | "PUT" | "DELETE";

export interface Ask {
  method: Method;
  path: string;
  /** Values of the address line. Never anything private. */
  query?: Record<string, string>;
  body?: object;
  /** The revision a change starts from. */
  ifMatch?: number;
  /** One key for one wish of the person, also when it has to be sent again. */
  key?: string;
}

export interface Reply {
  status: number;
  body: unknown;
  /** The exact bytes, for files whose content is covered by a hash. */
  text?: string;
  retryAfter?: number;
}

/** How the panel reaches its gateway. The rest of the panel does not know which one it is. */
export interface Transport {
  readonly kind: "browser" | "app";
  /** Fails only when no answer came at all. */
  send(ask: Ask): Promise<Reply>;
  /** Calls back with every topic that changed, until the returned function is called. */
  follow(on: { topic: (topic: string) => void; live: (live: boolean) => void; ended: () => void }): () => void;
}

/** An answer that is a refusal, or no answer. `detail` is the server's exact reason. */
export class Refusal extends Error {
  constructor(
    readonly code: string,
    readonly detail: string,
    readonly status: number,
    readonly retryAfter?: number,
  ) {
    super(detail || code);
  }
}

export const UNREACHABLE = "PANEL_UNREACHABLE";
/** The gateway speaks another version of the contract than this panel. */
export const OTHER_VERSION = "PANEL_OTHER_VERSION";
/** The only version this panel can read and write. */
const SCHEMA = 1;

const record = (value: unknown): value is Record<string, unknown> => typeof value === "object" && value !== null && !Array.isArray(value);

export function refusal(reply: Reply): Refusal {
  const p = (record(reply.body) ? reply.body : {}) as Partial<Problem>;
  return new Refusal(typeof p.reasonCode === "string" ? p.reasonCode : "INTERNAL", typeof p.safeParams?.detail === "string" ? p.safeParams.detail : "", reply.status, reply.retryAfter);
}

/** The session is over, or this page never had both of its secrets. */
export const signedOut = (error: unknown): boolean => error instanceof Refusal && (error.status === 401 || error.detail === "sign-in" || error.detail === "request-token");

export const newKey = (): string => crypto.randomUUID();
export const pause = (ms: number): Promise<void> => new Promise((done) => setTimeout(done, ms));

export class Client {
  /** The line broke, so another gateway version may be at its other end by now. */
  private unsure = false;

  constructor(
    readonly transport: Transport,
    private readonly onOther: () => void = () => undefined,
  ) {}

  /** Before the next change the gateway has to say again which version it speaks. */
  doubt(): void {
    this.unsure = true;
  }

  /** What a screen reads by itself does not keep a session alive. */
  async read<T>(path: string, query: Record<string, string> = {}, background = true): Promise<T> {
    return this.ask<T>({ method: "GET", path, query: background ? { ...query, background: "1" } : query });
  }

  /**
   * Sends a change. When the line breaks nobody knows whether it arrived, so it
   * goes out again with the same key and the server does it once. After an
   * update the other end may take the same words for something else. So it goes
   * out only when the gateway has said that it still speaks this version.
   */
  async write<T>(method: Method, path: string, body?: object, more: { ifMatch?: number; tries?: number } = {}): Promise<T> {
    const ask: Ask = { method, path, key: newKey(), ...(body ? { body } : {}), ...(more.ifMatch === undefined ? {} : { ifMatch: more.ifMatch }) };
    for (let left = more.tries ?? 3; ; left--) {
      try {
        if (this.unsure) {
          await this.ask({ method: "GET", path: "/v1/identity", query: { background: "1" } });
          this.unsure = false;
        }
        return await this.ask<T>(ask);
      } catch (error) {
        // A confirmation has to come on a connection that is newer than the change.
        const again = error instanceof Refusal && (error.code === UNREACHABLE || error.detail === "same-connection");
        if (!again || left <= 1) throw error;
        await pause(400);
      }
    }
  }

  /** The answer as it came, for a file. */
  async file(method: Method, path: string): Promise<string> {
    return (await this.reply({ method, path })).text ?? "";
  }

  private async ask<T>(ask: Ask): Promise<T> {
    return (await this.reply(ask)).body as T;
  }

  private async reply(ask: Ask): Promise<Reply> {
    let reply: Reply;
    try {
      reply = await this.transport.send(ask);
    } catch {
      this.doubt();
      throw new Refusal(UNREACHABLE, "", 0);
    }
    if (record(reply.body) && reply.body["schemaVersion"] !== undefined && reply.body["schemaVersion"] !== SCHEMA) {
      this.doubt();
      this.onOther();
      throw new Refusal(OTHER_VERSION, "", reply.status);
    }
    if (reply.status < 200 || reply.status > 299) throw refusal(reply);
    return reply;
  }
}
