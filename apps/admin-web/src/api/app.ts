import { pause, type Method, type Transport } from "./client";
import type { Notices } from "./types";

/** One request to the service of the desktop app, without the session. A read has its values in `body`. */
export interface AppRequest {
  method: Method;
  path: string;
  body?: Record<string, unknown>;
  ifMatch?: number;
  idempotencyKey?: string;
}

/**
 * The service of the desktop app holds the pinned channel, the session and the
 * request token. It has no stream, so this one asks again and again. A window
 * that nobody sees asks nothing.
 */
export function appTransport(request: (ask: AppRequest) => Promise<{ status: number; body: unknown }>): Transport {
  return {
    kind: "app",
    send: ({ method, path, query, body, ifMatch, key }) => {
      const values: Record<string, unknown> | undefined = method === "GET" ? (query && Object.keys(query).length > 0 ? query : undefined) : (body as Record<string, unknown> | undefined);
      return request({ method, path, ...(values ? { body: values } : {}), ...(ifMatch === undefined ? {} : { ifMatch }), ...(key ? { idempotencyKey: key } : {}) });
    },
    follow(on) {
      let over = false;
      const run = async (): Promise<void> => {
        let after = "";
        while (!over) {
          if (document.visibilityState === "hidden") await seen();
          if (over) return;
          try {
            const { status, body } = await request({ method: "GET", path: "/v1/events/next", ...(after ? { body: { after } } : {}) });
            if (over) return;
            if (status === 401 || status === 403) return on.ended();
            if (status !== 200) throw new Error("no events");
            on.live(true);
            const { events, last } = body as Notices;
            if (after) for (const event of events) on.topic(event.topic);
            after = last;
          } catch {
            if (over) return;
            on.live(false);
            await pause(2000);
          }
        }
      };
      void run();
      return () => (over = true);
    },
  };
}

const seen = (): Promise<void> =>
  new Promise((done) => {
    const look = (): void => {
      if (document.visibilityState === "hidden") return;
      document.removeEventListener("visibilitychange", look);
      done();
    };
    document.addEventListener("visibilitychange", look);
  });
