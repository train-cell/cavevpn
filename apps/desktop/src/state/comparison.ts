import type { ApiError, Exit, Operation, Profile } from "@cavevpn/contracts";
import { CONNECTION, type App } from "../app";
import { clock } from "../lib/clock";
import { cannotPause } from "./abilities";
import { isConfirmed, type AgentState } from "./agent";
import { ACTIVE_STATES, MOVING_STATES } from "./connection";
import { runningTest, wayKey, wayNow, type Way } from "./speed";

/** The work of a test, by name, so that it cannot start twice. */
export const TEST = "speed";
export const STOP_TEST = "speed:cancel";

export const STEPS = ["tunnel", "pause", "direct", "resume"] as const;
export type Step = (typeof STEPS)[number];
export type Mark = "waiting" | "running" | "done" | "failed" | "skipped";

type Problem = Pick<ApiError, "reasonCode" | "safeParams">;

/**
 * A comparison that the person agreed to. It belongs to the window and not to a
 * page, because it goes on while another page is open: in its middle the VPN is
 * paused, and it should not stay so longer than it takes to measure.
 */
export interface Comparison {
  way: Way;
  steps: Readonly<Record<Step, Mark>>;
  state: "running" | "done" | "stopped";
  /** The person asked to stop. The VPN still comes back first. */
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
  // Without its profile nobody can say what it allows.
  if (!active) return "unsure";
  // What the administrator asks for holds for everybody here, also with a profile of their own.
  if (profiles.some((p) => p.managed && cannotPause(p))) return "managed";
  return cannotPause(active) ? "strict" : null;
}

export type Outcome = { kind: "ok" } | { kind: "cancelled" | "changed" } | { kind: "failed"; error: Problem };
const failed = (reasonCode: string): Outcome => ({ kind: "failed", error: { reasonCode: reasonCode as ApiError["reasonCode"] } });

/** The shortest pause there is. It holds a whole test, and the service ends it also without this window. */
const PAUSE_MINUTES = 5;
/** Longer than a test can take and shorter than the pause, so that a service that went silent does not use it up. */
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
export async function measure(app: App, stopped: () => boolean = () => false): Promise<Outcome> {
  app.actions.forget(STOP_TEST);
  const answer = await app.actions.call(TEST, "speed.run", {});
  if (!answer.ok) return answer.error ? { kind: "failed", error: answer.error } : failed("BUSY");
  const { operation } = answer.value;
  app.agent.ownTest(operation.operationId);
  // The answer may come before the first event. Then the operation is known from here.
  app.agent.store.set((s) => (s.operations[operation.operationId] ? {} : { operations: { ...s.operations, [operation.operationId]: operation } }));
  // A stop that came before this answer found nothing to end.
  if (stopped()) void stopTest(app);
  return finished(app, operation, TEST_MS);
}

/**
 * Ends the test that runs. The service refuses what was asked on an old picture
 * of it. To stop depends on nothing in that picture, so it is asked once more.
 */
export async function stopTest(app: App): Promise<void> {
  const stop = () => app.actions.call(STOP_TEST, "speed.cancel", {});
  const answer = await stop();
  if (answer.ok || answer.error?.reasonCode !== "STALE_REVISION") return;
  await app.agent.resync();
  await stop();
}

/** Waits while somebody else measures. A wish to stop can come in every wait, and no test starts after it. */
async function measureWhenFree(app: App, stopped: () => boolean): Promise<Outcome> {
  for (let i = 1; ; i++) {
    const outcome = await measure(app, stopped);
    if (i >= BUSY_TRIES || outcome.kind !== "failed" || outcome.error.reasonCode !== "BUSY") return outcome;
    if (!stopped()) await sleep(BUSY_MS);
    if (stopped()) return { kind: "cancelled" };
  }
}

const isPaused = (app: App): boolean => {
  const state = app.agent.store.get();
  return isConfirmed(state) && state.snapshot.state === "PAUSED";
};

/** True when the VPN is on in the end. While it opens or checks itself this waits. */
async function vpnIsBack(app: App): Promise<boolean> {
  const moves = (state: AgentState): boolean => isConfirmed(state) && MOVING_STATES.includes(state.snapshot.state);
  await until(app, (state) => !moves(state), CHANGE_MS);
  return wayNow(app.agent.store.get())?.way === "tunnel";
}

/** Asks the service for a change of the connection and waits until the state says that it happened. */
async function change(app: App, command: "connection.pause" | "connection.resume", holds: () => boolean): Promise<Outcome> {
  const answer = await (command === "connection.pause" ? app.actions.call(CONNECTION, command, { minutes: PAUSE_MINUTES }) : app.actions.call(CONNECTION, command, {}));
  if (!answer.ok) return answer.error ? { kind: "failed", error: answer.error } : failed("BUSY");
  const outcome = await finished(app, answer.value.operation, CHANGE_MS);
  if (outcome.kind !== "ok") return outcome;
  // The end of the work and the new state are two messages.
  return (await until(app, holds, CHANGE_MS)) ? outcome : failed("TIMEOUT");
}

/** Ends the pause now. The service may have done it a moment earlier, and then there is nothing left to ask for. */
export async function resumeNow(app: App): Promise<Outcome> {
  const outcome = await change(app, "connection.resume", () => wayNow(app.agent.store.get())?.way === "tunnel");
  if (outcome.kind === "ok" || isPaused(app)) return outcome;
  return (await vpnIsBack(app)) ? { kind: "ok" } : outcome;
}

/** The same profile and the same exit as before, asked for as the main button would ask. For a VPN that is off or blocked, where there is no pause to end. */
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
 * Measures with the VPN, pauses it, measures without it and resumes it. It is a
 * pause and not a disconnect, because the service ends a pause by itself: a
 * window that was closed or a computer that slept leaves nobody without a VPN.
 * Whatever happens in the pause, this ends it as soon as nothing is measured any
 * more, because the person agreed to a moment. It leaves a connection alone that
 * somebody else has changed meanwhile.
 */
export async function compare(app: App): Promise<void> {
  const { ui, agent } = app;
  const way = wayNow(agent.store.get());
  if (ui.get().compare?.state === "running" || way?.way !== "tunnel" || comparisonBlock(agent.store.get())) return;
  const put = (part: Partial<Comparison>): void => ui.set((s) => (s.compare ? { compare: { ...s.compare, ...part } } : {}));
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

  ui.set({ compare: { way, steps: { tunnel: "waiting", pause: "waiting", direct: "waiting", resume: "waiting" }, state: "running", stopping: false, why: null } });

  const first = await run("tunnel", () => measureWhenFree(app, stopping));
  // Nothing has been touched yet, so the connection is as it was.
  if (first.kind !== "ok") return end(first);
  if (stopping()) return end({ kind: "cancelled" });
  const same = (): boolean => {
    const now = wayNow(agent.store.get());
    return now !== null && wayKey(now) === wayKey(way);
  };
  if (!same()) return end({ kind: "changed" });

  const paused = await run("pause", () => change(app, "connection.pause", () => isPaused(app)));
  let second: Outcome = paused;
  if (paused.kind === "ok") second = stopping() ? { kind: "cancelled" } : await run("direct", () => measureWhenFree(app, stopping));
  // A service that starts again is back in a few seconds, and it may still be in the pause then.
  if (!(await until(app, isConfirmed, BACK_MS))) return end(failed("AGENT_UNREACHABLE"));
  if (!isPaused(app)) {
    if (paused.kind !== "ok") return end(paused);
    // The pause was over before the test was, for example because the computer slept, or somebody ended it.
    if (!(await vpnIsBack(app)) || !same()) return end({ kind: "changed" });
    mark("resume", "done");
    return end(stopping() ? { kind: "cancelled" } : second);
  }

  const back = await run("resume", () => resumeNow(app));
  end(back.kind === "ok" ? (stopping() ? { kind: "cancelled" } : second) : back);
}

/** Ends the test that runs. In the pause the VPN is resumed before the comparison is over. */
export function stopComparison(app: App): void {
  app.ui.set((s) => (s.compare?.state === "running" ? { compare: { ...s.compare, stopping: true } } : {}));
  if (runningTest(app.agent.store.get()) || app.ui.get().compare?.steps.tunnel === "running" || app.ui.get().compare?.steps.direct === "running") void stopTest(app);
}
