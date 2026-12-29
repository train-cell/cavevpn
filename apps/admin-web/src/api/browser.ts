import type { Ask, Reply, Transport } from "./client";
import type { Session } from "./types";

/**
 * A browser on the gateway itself, or behind `ssh -L`. The session lives in a
 * cookie no script can read. The request token lives here and nowhere else.
 */
export function browserTransport(): Transport {
  let token = "";

  const send = async (ask: Ask): Promise<Reply> => {
    const query = new URLSearchParams(ask.query).toString();
    const headers: Record<string, string> = {};
    if (ask.body) headers["Content-Type"] = "application/json";
    if (ask.method !== "GET") headers["X-CSRF-Token"] = token;
    if (ask.key) headers["Idempotency-Key"] = ask.key;
    if (ask.ifMatch !== undefined) headers["If-Match"] = String(ask.ifMatch);
    const waiting = new AbortController();
    const timer = setTimeout(() => waiting.abort(), ask.method === "GET" ? 15_000 : 60_000);
    try {
      const answer = await fetch(query ? `${ask.path}?${query}` : ask.path, {
        method: ask.method,
        headers,
        credentials: "same-origin",
        cache: "no-store",
        redirect: "error",
        signal: waiting.signal,
        ...(ask.body ? { body: JSON.stringify(ask.body) } : {}),
      });
      const text = await answer.text();
      let body: unknown = {};
      try {
        body = text ? JSON.parse(text) : {};
      } catch {
        // Something else listens on this port. The status alone decides.
      }
      if (typeof (body as Partial<Session>).csrfToken === "string") {
        token = (body as Session).csrfToken;
        body = { ...(body as Session), csrfToken: "" };
      }
      const wait = Number(answer.headers.get("Retry-After"));
      return { status: answer.status, body, text, ...(wait > 0 ? { retryAfter: wait } : {}) };
    } finally {
      clearTimeout(timer);
    }
  };

  const follow: Transport["follow"] = (on) => {
    let source: EventSource | null = null;
    let timer = 0;
    let over = false;
    let missed = false; // a new stream does not know what the old one had told
    const open = (): void => {
      if (over) return;
      source = new EventSource("/v1/events");
      source.addEventListener("hello", () => {
        on.live(true);
        if (missed) on.topic("reset");
        missed = false;
      });
      source.addEventListener("notice", (event) => {
        const topic = (JSON.parse((event as MessageEvent<string>).data) as { topic?: unknown }).topic;
        if (typeof topic === "string") on.topic(topic);
      });
      source.addEventListener("signed-out", () => stop(true));
      source.onerror = () => {
        on.live(false);
        // The browser goes on by itself after a broken line, but not after a refusal.
        if (source?.readyState !== EventSource.CLOSED) return;
        void send({ method: "GET", path: "/v1/session", query: { background: "1" } }).then(
          (answer) => (answer.status === 401 || answer.status === 403 ? stop(true) : later()),
          later,
        );
      };
    };
    const later = (): void => {
      if (over) return;
      clearTimeout(timer);
      missed = true;
      timer = window.setTimeout(open, 2000);
    };
    const stop = (told: boolean): void => {
      if (over) return;
      over = true;
      clearTimeout(timer);
      source?.close();
      if (told) on.ended();
    };
    open();
    return () => stop(false);
  };

  return { kind: "browser", send, follow };
}
