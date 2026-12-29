import type { ApiError, Exit, Operation, Profile } from "@cavevpn/contracts";
import { CONNECTION, type App } from "../app";
import { clock } from "../lib/clock";
import { asksStrict } from "./abilities";
import { isConfirmed, type AgentState } from "./agent";
import { ACTIVE_STATES, MOVING_STATES } from "./connection";
import { runningTest, wayKey, wayNow, type Way } from "./speed";

/** The work of a test, by name, so that it cannot start twice. */
export const TEST = "speed";
export const STOP_TEST = "speed:cancel";

export const STEPS = ["tunnel", "disconnect", "direct", "reconnect"] as const;
export type Step = (typeof STEPS)[number];
export type Mark = "waiting" | "running" | "done" | "failed" | "skipped";

type Problem = Pick<ApiError, "reasonCode" | "safeParams">;

/**
 * A comparison that the person agreed to. It belongs to the window and not to a
 * page, because it goes on while another page is open: in its middle the VPN is
 * off, and somebody has to turn it on again.
 */
export interface Comparison {
  way: Way;
  steps: Readonly<Record<Step, Mark>>;
  state: "running" | "done" | "stopped";
  /** The person asked to stop. The connection still comes back first. */
  stopping: boolean;
  /** Why it did not come to its end. */
  why: { kind: "cancelled" | "changed" } | { kind: "failed"; error: Problem } | null;
}

/** Why the comparison is not offered. Each one has a text. */
export type NoComparison = "off" | "paused" | "moving" | "unsure" | "strict" | "managed";

export function comparisonBlock(state: Pick<AgentState, "link" | "snapshot" | "profiles">): NoComparison | null {
  if (!isConfirmed(state)) return "unsure";
  const { state: name, activeProfileId } = state.snapshot;
  if (name === "PAUSED") return "paused";
  if (name === "OFF" || name === "LOCAL_FILTERS") return "off";
  if (MOVING_STATES.includes(name)) return "moving";
  if (!ACTIVE_STATES.includes(name)) return "unsure";
  const profiles = state.profiles.data ?? [];
  const active = profiles.find((p) => p.profileId === activeProfileId);
  // Without its profile nobody can say what it allows, and nobody could connect it again.
  if (!active) return "unsure";
  // The administrator asks for a minimum of protection from everybody here, also with a profile of their own.
  if (profiles.some((p) => p.managed)) return "managed";
  return asksStrict(active) ? "strict" : null;
}

export type Outcome = { kind: "ok" } | { kind: "cancelled" | "changed" } | { kind: "failed"; error: Problem };
const failed = (reasonCode: string): Outcome => ({ kind: "failed", error: { reasonCode: reasonCode as ApiError["reasonCode"] } });

/** Longer than a test can take, so that a service that went silent does not keep the person without a VPN. */
const TEST_MS = 120_000;
const CHANGE_MS = 90_000;
const BACK_MS = 30_000;
/** Right after a change the service may still be looking at the new state. */
const BUSY_TRIES = 5;
const BUSY_MS = 1000;

const sleep = (ms: number): Promise<void> => new Promise((done) => clock().after(ms, done));

/** Waits until the state says so. False when the time is over first. */
function until(app: App, holds: (state: AgentState) => boolean, ms: number): Promise<boolean> {
  if (holds(app.agent.store.get())) return Promise.resolve(true);
  return new Promise((done) => {
    const end = (value: boolean): void => {
      stop();
      cancel();
      done(value);
    };
    const stop = app.agent.store.subscribe(() => {
      if (holds(app.agent.store.get())) end(true);
    });
    const cancel = clock().after(ms, () => end(false));
  });
}

/** Follows a piece of work of the service to its end. */
async function finished(app: App, operation: Operation, ms: number): Promise<Outcome> {
  const { operationId } = operation;
  const now = (state: AgentState): Operation => state.operations[operationId] ?? operation;
  const ended = await until(app, (state) => state.link !== "ready" || now(state).result !== "pending", ms);
  const state = app.agent.store.get();
  const last = now(state);
  if (last.result === "ok") return { kind: "ok" };
  if (last.result === "cancelled") return { kind: "cancelled" };
  if (last.result === "error") return failed(last.reasonCode ?? "INTERNAL");
  return failed(ended ? "AGENT_UNREACHABLE" : "TIMEOUT");
}

/** One test, from the press to its end. */
export async function measure(app: App): Promise<Outcome> {
  const answer = await app.actions.call(TEST, "speed.run", {});
  if (!answer.ok) return answer.error ? { kind: "failed", error: answer.error } : failed("BUSY");
  const { operation } = answer.value;
  // The answer may come before the first event. Then the operation is known from here.
  app.agent.store.set((s) => (s.operations[operation.operationId] ? {} : { operations: { ...s.operations, [operation.operationId]: operation } }));
  return finished(app, operation, TEST_MS);
}

export const stopTest = (app: App): Promise<unknown> => app.actions.call(STOP_TEST, "speed.cancel", {});

async function measureWhenFree(app: App): Promise<Outcome> {
  for (let i = 1; ; i++) {
    const outcome = await measure(app);
    if (i >= BUSY_TRIES || outcome.kind !== "failed" || outcome.error.reasonCode !== "BUSY" || app.ui.get().compare?.stopping) return outcome;
    await sleep(BUSY_MS);
  }
}

/** Without a VPN, confirmed by the service. */
const isOff = (app: App): boolean => {
  const state = app.agent.store.get();
  return isConfirmed(state) && (state.snapshot.state === "OFF" || state.snapshot.state === "LOCAL_FILTERS");
};

/** The same profile and the same exit as before, asked for as the main button would ask. */
export async function connectAgain(app: App, { exitId, profileId }: Way): Promise<Outcome> {
  if (profileId === null) return failed("NOT_FOUND");
  const { profiles, exits } = app.agent.store.get();
  const profile: Profile | undefined = profiles.data?.find((p) => p.profileId === profileId);
  const exit: Exit | undefined = exits.data?.find((e) => e.exitId === exitId);
  const unverified = profile?.blockWithoutExitIp === true && exit?.exitIpStatus === "not-configured";
  const answer = await app.actions.call(CONNECTION, "connection.connect", { profileId, exitId, ...(unverified ? { allowUnverifiedExitIp: true } : {}) });
  if (!answer.ok) return answer.error ? { kind: "failed", error: answer.error } : failed("BUSY");
  return finished(app, answer.value.operation, CHANGE_MS);
}

/**
 * Measures with the VPN, disconnects, measures without it and connects the same
 * profile again. Whatever happens after it has disconnected, it tries to
 * connect again, because the person agreed to a moment without a VPN and not to
 * more. It leaves a connection alone that somebody else has changed meanwhile.
 */
export async function compare(app: App): Promise<void> {
  const { ui, agent } = app;
  const way = wayNow(agent.store.get());
  if (ui.get().compare?.state === "running" || way?.way !== "tunnel" || comparisonBlock(agent.store.get())) return;
  const put = (change: Partial<Comparison>): void => ui.set((s) => (s.compare ? { compare: { ...s.compare, ...change } } : {}));
  const mark = (step: Step, how: Mark): void => put({ steps: { ...ui.get().compare!.steps, [step]: how } });
  const run = async (step: Step, work: () => Promise<Outcome>): Promise<Outcome> => {
    mark(step, "running");
    const outcome = await work();
    mark(step, outcome.kind === "ok" ? "done" : "failed");
    return outcome;
  };
  const stopping = (): boolean => ui.get().compare?.stopping === true;
  const end = (outcome: Outcome): void => {
    const { steps } = ui.get().compare!;
    const rest = Object.fromEntries(STEPS.map((step) => [step, steps[step] === "waiting" ? "skipped" : steps[step]])) as Record<Step, Mark>;
    put({ state: outcome.kind === "ok" ? "done" : "stopped", stopping: false, steps: rest, why: outcome.kind === "ok" ? null : outcome });
  };

  ui.set({ compare: { way, steps: { tunnel: "waiting", disconnect: "waiting", direct: "waiting", reconnect: "waiting" }, state: "running", stopping: false, why: null } });

  const first = await run("tunnel", () => measureWhenFree(app));
  // Nothing has been touched yet, so the connection is as it was.
  if (first.kind !== "ok") return end(first);
  if (stopping()) return end({ kind: "cancelled" });
  const still = wayNow(agent.store.get());
  if (!still || wayKey(still) !== wayKey(way)) return end({ kind: "changed" });

  const left = await run("disconnect", async () => {
    const answer = await app.actions.call(CONNECTION, "connection.disconnect", {});
    if (!answer.ok) return answer.error ? { kind: "failed", error: answer.error } : failed("BUSY");
    const outcome = await finished(app, answer.value.operation, CHANGE_MS);
    if (outcome.kind !== "ok") return outcome;
    // The end of the work and the new state are two messages.
    return (await until(app, () => isOff(app), CHANGE_MS)) ? outcome : failed("TIMEOUT");
  });

  let second: Outcome = left;
  if (left.kind === "ok") second = stopping() ? { kind: "cancelled" } : await run("direct", () => measureWhenFree(app));
  // A service that starts again is back in a few seconds, and the VPN is still off then.
  if (!(await until(app, isConfirmed, BACK_MS))) return end(failed("AGENT_UNREACHABLE"));
  if (!isOff(app)) return end(left.kind === "ok" ? { kind: "changed" } : left);

  const back = await run("reconnect", () => connectAgain(app, way));
  end(back.kind === "ok" ? (stopping() ? { kind: "cancelled" } : second) : back);
}

/** Ends the test that runs. When the VPN is already off, it is turned on again before the comparison is over. */
export function stopComparison(app: App): void {
  app.ui.set((s) => (s.compare?.state === "running" ? { compare: { ...s.compare, stopping: true } } : {}));
  if (runningTest(app.agent.store.get()) || app.ui.get().compare?.steps.tunnel === "running" || app.ui.get().compare?.steps.direct === "running") void stopTest(app);
}
