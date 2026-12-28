import { pause, refusal, signedOut, type Ask, type Reply, type Transport } from "./client";
import { events } from "./stream";
import { RequestToken } from "./token";
import type { SignedIn } from "./types";

/** The gateway says something every 15 seconds. Longer silence is a dead line. */
const SILENCE = 40_000;

/**
 * A browser on the gateway itself, or behind `ssh -L`. The session has two
 * secrets: a cookie no script can read, and the request token.
 */
export function browserTransport(): Transport {
  const token = new RequestToken();

  /** Sends with the token of this tab, and once more when another tab has a newer one. */
  const ask = async (path: string, init: RequestInit, headers: Record<string, string> = {}): Promise<Response> => {
    const go = (value: string): Promise<Response> =>
      fetch(path, { ...init, headers: value ? { ...headers, "X-CSRF-Token": value } : headers, credentials: "same-origin", cache: "no-store", redirect: "error" });
    const used = token.get();
    const answer = await go(used);
    if (answer.status !== 403 || refusal({ status: 403, body: await answer.clone().json().catch(() => null) }).detail !== "request-token") return answer;
    // The gateway did nothing yet, so the same request may go out again.
    const other = await token.other(used);
    return other ? go(other) : answer;
  };

  const send = async ({ method, path, query, body, key, ifMatch }: Ask): Promise<Reply> => {
    const values = new URLSearchParams(query).toString();
    const headers: Record<string, string> = {};
    if (body) headers["Content-Type"] = "application/json";
    if (key) headers["Idempotency-Key"] = key;
    if (ifMatch !== undefined) headers["If-Match"] = String(ifMatch);
    const waiting = new AbortController();
    const timer = setTimeout(() => waiting.abort(), method === "GET" ? 15_000 : 60_000);
    try {
      const answer = await ask(values ? `${path}?${values}` : path, { method, signal: waiting.signal, ...(body ? { body: JSON.stringify(body) } : {}) }, headers);
      const text = await answer.text();
      let got: unknown = {};
      try {
        got = text ? JSON.parse(text) : {};
      } catch {
        // Something else listens on this port. The status alone decides.
      }
      const { csrfToken, ...rest } = (got ?? {}) as Partial<SignedIn>;
      if (typeof csrfToken === "string") {
        token.set(csrfToken);
        got = rest;
      }
      const wait = Number(answer.headers.get("Retry-After"));
      const reply: Reply = { status: answer.status, body: got, text, ...(wait > 0 ? { retryAfter: wait } : {}) };
      if (method === "DELETE" && path === "/v1/session" && answer.ok) token.set("");
      else if (!answer.ok && signedOut(refusal(reply))) token.forget();
      return reply;
    } finally {
      clearTimeout(timer);
    }
  };

  const follow: Transport["follow"] = (on) => {
    let over = false;
    let line = new AbortController();
    const stop = (): void => {
      over = true;
      line.abort();
    };
    const ended = (): void => {
      if (over) return;
      stop();
      token.forget();
      on.ended();
    };
    const run = async (): Promise<void> => {
      let last = ""; // the gateway goes on from here, or says that it cannot
      while (!over) {
        line = new AbortController();
        let timer = 0;
        const heard = (): void => {
          clearTimeout(timer);
          timer = window.setTimeout(() => line.abort(), SILENCE);
        };
        try {
          heard();
          const answer = await ask("/v1/events", { signal: line.signal }, { Accept: "text/event-stream", ...(last ? { "Last-Event-ID": last } : {}) });
          if (answer.status === 401 || answer.status === 403) return ended();
          if (!answer.ok || !answer.body) throw new Error("no events");
          for await (const e of events(answer.body)) {
            if (over) return;
            heard();
            if (!e) continue;
            if (e.id) last = e.id;
            if (e.event === "hello") on.live(true);
            else if (e.event === "signed-out") return ended();
            else if (e.event === "notice") {
              const { topic } = JSON.parse(e.data) as { topic?: unknown };
              if (typeof topic === "string") on.topic(topic);
            }
          }
        } catch {
          // A broken line. The next one goes on after the last event.
        } finally {
          clearTimeout(timer);
        }
        if (over) return;
        on.live(false);
        await pause(2000);
      }
    };
    void run();
    return stop;
  };

  return { kind: "browser", send, follow };
}
