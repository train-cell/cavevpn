import type { ApiError, Snapshot, UpdateStatus } from "@cavevpn/contracts";
import type { App } from "../app";
import { isConfirmed } from "./agent";
import type { Outcome } from "./actions";

export type Channel = UpdateStatus["channel"];
/** A person's wish to install as soon as nothing can be interrupted. */
export interface LaterInstall {
  channel: Channel;
  version: string;
}

export const updateName = (channel: Channel): string => `update:${channel}`;

/** This build cannot tell a real package from another, so it has no updates at all. */
export const withoutUpdates = (updates: readonly UpdateStatus[]): boolean => updates.length > 0 && updates.every((u) => u.reasonCode === "SIGNING_KEY_MISSING");
export const updatedBySystem = (update: UpdateStatus): boolean => update.reasonCode === "NOT_MANAGED_HERE";

/** The service interrupts only what is on. Local filters count as well. */
export const wouldInterrupt = (update: UpdateStatus, snapshot: Snapshot | null): boolean => update.requiresDisconnect && snapshot?.state !== "OFF";

/** The service asks the person to choose the moment. That is a question and not a failure. */
export const asksForTime = (error: ApiError | null): boolean => error?.reasonCode === "BUSY" && error.safeParams?.["reason"] === "ACTIVE_CONNECTION";

/** Only a package with a good signature may be installed. */
export const isReady = (update: UpdateStatus | undefined): update is UpdateStatus & { availableVersion: string } => update?.state === "ready" && update.signatureOk === true && update.availableVersion !== null;

/**
 * Asks for a check. The answer may only say that the work has begun, and the
 * result may even arrive before that answer. A newer state is never replaced.
 */
export async function askForUpdate(app: App, update: UpdateStatus, command: "updates.check" | "updates.verify"): Promise<void> {
  const result = await app.actions.call(updateName(update.channel), command, { channel: update.channel });
  if (!result.ok) return;
  app.agent.patch("service", (service) => ({ ...service, updates: service.updates.map((u) => (u === update ? result.value : u)) }));
}

export const install = (app: App, channel: Channel, version: string, allowDisconnect: boolean): Promise<Outcome<unknown>> => app.actions.call(updateName(channel), "updates.install", { channel, version, allowDisconnect });

/**
 * Starts the installation that waits, once the service has confirmed that
 * everything is off. It never disconnects anything itself.
 */
export function watchLaterInstall(app: App): () => void {
  const look = (): void => {
    const { later } = app.ui.get();
    const state = app.agent.store.get();
    if (!later || !isConfirmed(state) || state.snapshot.state !== "OFF") return;
    app.ui.set({ later: null });
    const update = state.service.data?.updates.find((u) => u.channel === later.channel);
    if (isReady(update) && update.availableVersion === later.version) void install(app, later.channel, later.version, false);
  };
  return app.agent.store.subscribe(look);
}
