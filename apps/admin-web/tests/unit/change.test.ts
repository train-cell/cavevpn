import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { UNREACHABLE, type Ask, type Reply, type Transport } from "../../src/api/client";
import { Changes } from "../../src/state/change";
import { Live } from "../../src/state/live";

const preview = { changeId: "c-1", lines: [{ path: "groups/home/profile", before: "a", after: "b", risk: "none" }], warnings: [], needsConfirmation: true, affectedDevices: 1 };
const no = (status: number, reasonCode: string, detail: string): Reply => ({ status, body: { reasonCode, safeParams: { detail } } });
const change = (stage: string, more: object = {}): Reply => ({ status: 200, body: { preview, stage, reason: "", remainingMs: 0, ...more } });

/** Answers from a list per route. Everything it was asked stays visible. */
class Fake implements Transport {
  readonly kind = "browser";
  asked: Ask[] = [];
  constructor(readonly answers: Record<string, (Reply | "silence")[]>) {}
  send(ask: Ask): Promise<Reply> {
    this.asked.push(ask);
    const list = this.answers[`${ask.method} ${ask.path}`] ?? [];
    const answer = list.length > 1 ? list.shift()! : list[0];
    if (answer === "silence") return Promise.reject(new Error("no answer"));
    return Promise.resolve(answer ?? { status: 200, body: {} });
  }
  follow(): () => void {
    return () => undefined;
  }
  of(path: string): Ask[] {
    return this.asked.filter((a) => a.path === path && a.method === "POST");
  }
}

async function start(answers: Fake["answers"]): Promise<{ fake: Fake; live: Live; changes: Changes }> {
  const fake = new Fake({ "GET /v1/policy": [{ status: 200, body: { revision: 7 } }], "POST /v1/changes/preview": [{ status: 201, body: preview }], ...answers });
  const live = new Live(fake);
  const changes = new Changes(live);
  live.enter();
  await changes.propose("A change", { kind: "group.profile", groupId: "home", profileId: "b" });
  return { fake, live, changes };
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("window", globalThis);
  vi.stubGlobal("document", { visibilityState: "visible", addEventListener: () => undefined, removeEventListener: () => undefined });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("a change", () => {
  it("is previewed from the revision on the screen and applied only when asked", async () => {
    const { fake, changes } = await start({});
    expect(fake.of("/v1/changes/preview")[0]).toMatchObject({ ifMatch: 7, body: { kind: "group.profile" } });
    expect(fake.of("/v1/changes/c-1/apply")).toHaveLength(0);
    expect(changes.store.get().proposal).toMatchObject({ step: "review", preview });
  });

  it("goes out again with the same key when the answer is lost", async () => {
    const { fake, changes } = await start({ "POST /v1/changes/c-1/apply": ["silence", "silence", change("waiting", { remainingMs: 60_000 })] });
    const run = changes.apply();
    await vi.advanceTimersByTimeAsync(2000);
    await run;
    const asks = fake.of("/v1/changes/c-1/apply");
    expect(asks).toHaveLength(3);
    expect(new Set(asks.map((a) => a.key)).size).toBe(1);
    expect(changes.store.get().waiting?.change.stage).toBe("waiting");
    expect(changes.store.get().proposal).toBeNull();
  });

  it("never says that it worked when nobody answered", async () => {
    const { changes } = await start({ "POST /v1/changes/c-1/apply": ["silence"] });
    const run = changes.apply();
    await vi.advanceTimersByTimeAsync(5000);
    await run;
    expect(changes.store.get().proposal?.error?.code).toBe(UNREACHABLE);
    expect(changes.store.get().news).toBeNull();
  });

  it("asks for the password and goes on, or stops when the person closes the question", async () => {
    const { changes } = await start({ "POST /v1/changes/c-1/apply": [no(403, "PERMISSION_DENIED", "password-again"), no(403, "PERMISSION_DENIED", "password-again"), change("confirmed")] });
    let run = changes.apply();
    await vi.advanceTimersByTimeAsync(0);
    changes.store.get().password!.resolve(false);
    await run;
    expect(changes.store.get().proposal).toMatchObject({ step: "review", error: null });
    run = changes.apply();
    await vi.advanceTimersByTimeAsync(0);
    changes.store.get().password!.resolve(true);
    await run;
    expect(changes.store.get()).toMatchObject({ proposal: null, password: null, news: { stage: "confirmed" } });
  });

  it("confirms again when the connection is older than the change", async () => {
    const { fake, changes } = await start({
      "POST /v1/changes/c-1/apply": [change("waiting", { remainingMs: 60_000 })],
      "POST /v1/changes/c-1/confirm": [no(409, "CONFLICT", "same-connection"), change("confirmed")],
    });
    await changes.apply();
    const run = changes.settle("keep");
    await vi.advanceTimersByTimeAsync(1000);
    await run;
    expect(fake.of("/v1/changes/c-1/confirm")).toHaveLength(2);
    expect(changes.store.get()).toMatchObject({ waiting: null, news: { stage: "confirmed" } });
  });

  it("shows how the gateway ended it, not how this window expected it", async () => {
    const { changes } = await start({
      "POST /v1/changes/c-1/apply": [change("waiting", { remainingMs: 60_000 })],
      "POST /v1/changes/c-1/confirm": [change("rolled-back", { reason: "timeout" })],
    });
    await changes.apply();
    await changes.settle("keep");
    expect(changes.store.get().news).toMatchObject({ stage: "rolled-back", reason: "timeout" });
  });

  it("disappears with the session", async () => {
    const { live, changes } = await start({ "POST /v1/changes/c-1/apply": [no(401, "PERMISSION_DENIED", "sign-in")] });
    await changes.apply();
    expect(live.store.get()).toMatchObject({ phase: "signed-out", farewell: "ended" });
    expect(changes.store.get()).toMatchObject({ proposal: null, waiting: null });
  });
});
