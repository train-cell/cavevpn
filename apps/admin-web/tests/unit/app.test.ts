import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { appTransport, type AppRequest } from "../../src/api/app";

type Reply = { status: number; body: unknown };
/** A window that can be hidden, and a service that answers when the test says so. */
function world(): { asked: AppRequest[]; answer: (reply: Reply | Error) => Promise<void>; show: (seen: boolean) => Promise<void>; heard: string[]; stop: () => void } {
  const page = Object.assign(new EventTarget(), { visibilityState: "visible" });
  vi.stubGlobal("document", page);
  const asked: AppRequest[] = [];
  const open: { done: (reply: Reply) => void; fail: (cause: Error) => void }[] = [];
  const settle = async (): Promise<void> => void (await vi.advanceTimersByTimeAsync(0));
  const transport = appTransport((ask) => {
    asked.push(ask);
    return new Promise((done, fail) => open.push({ done, fail }));
  });
  const heard: string[] = [];
  const stop = transport.follow!({ live: (on) => heard.push(on ? "live" : "lost"), topic: (topic) => heard.push(topic), ended: () => heard.push("ended") });
  return {
    asked,
    heard,
    stop,
    answer: async (reply) => {
      const next = open.shift()!;
      if (reply instanceof Error) next.fail(reply);
      else next.done(reply);
      await settle();
    },
    show: async (seen) => {
      page.visibilityState = seen ? "visible" : "hidden";
      page.dispatchEvent(new Event("visibilitychange"));
      await settle();
    },
  };
}
const news = (last: string, ...topics: string[]): Reply => ({ status: 200, body: { events: topics.map((topic, i) => ({ id: `e-${i}`, topic, at: "2026-12-29T10:00:00Z" })), last } });

beforeEach(() => void vi.useFakeTimers());
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("the panel inside the app", () => {
  it("asks from where it stopped, and the first answer only says where that is", async () => {
    const { asked, answer, heard } = world();
    await answer(news("ev-4", "devices"));
    await answer(news("ev-5", "policy"));
    await answer(news("ev-5"));
    expect(asked.map((ask) => ask.body)).toEqual([undefined, { after: "ev-4" }, { after: "ev-5" }, { after: "ev-5" }]);
    expect(heard).toEqual(["live", "live", "policy", "live"]);
  });

  it("asks nothing while nobody sees it, and goes on from the same place", async () => {
    const { asked, answer, show } = world();
    await answer(news("ev-4"));
    await show(false);
    await answer(news("ev-4"));
    await vi.advanceTimersByTimeAsync(60_000);
    expect(asked).toHaveLength(2);
    await show(true);
    expect(asked.map((ask) => ask.body)).toEqual([undefined, { after: "ev-4" }, { after: "ev-4" }]);
  });

  it("waits after a failure, and stops when the session is over or the window closes", async () => {
    const { asked, answer, heard } = world();
    await answer(new Error("no answer"));
    expect(asked).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(2000);
    expect(asked).toHaveLength(2);
    await answer({ status: 401, body: {} });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(asked).toHaveLength(2);
    expect(heard).toEqual(["lost", "ended"]);

    const other = world();
    other.stop();
    await other.answer(news("ev-1"));
    expect(other.asked).toHaveLength(1);
    expect(other.heard).toEqual([]);
  });
});
