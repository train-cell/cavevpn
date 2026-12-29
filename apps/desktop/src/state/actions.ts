import type { ApiError, Command, RequestOf, ResponseOf } from "@cavevpn/contracts";
import { toApiError } from "../bridge/errors";
import { createStore, type Store } from "../lib/store";
import type { Agent } from "./agent";

export interface ActionState {
  /** Work that is on its way, by name. */
  pending: Readonly<Record<string, true>>;
  /** The last problem of each piece of work. It stays until the next try. */
  failures: Readonly<Record<string, ApiError>>;
}

export type Outcome<T> = { ok: true; value: T } | { ok: false; error: ApiError | null };

/**
 * One piece of work runs once at a time under its name. A second click does
 * nothing until the first has an answer, because the shell gives every call a
 * new key and the agent could not tell a double click from a second wish.
 */
export class Actions {
  readonly store: Store<ActionState> = createStore<ActionState>({ pending: {}, failures: {} });

  constructor(private readonly agent: Agent) {}

  async run<T>(name: string, work: () => Promise<T>): Promise<Outcome<T>> {
    if (this.store.get().pending[name]) return { ok: false, error: null };
    this.store.set((s) => ({ pending: { ...s.pending, [name]: true }, failures: without(s.failures, name) }));
    try {
      const value = await work();
      // The service knows that it can save again from the first thing that it saved.
      if ((this.agent.store.get().service.data?.service.storage ?? "ok") !== "ok") void this.agent.load("service");
      return { ok: true, value };
    } catch (cause) {
      const error = toApiError(cause);
      this.store.set((s) => ({ failures: { ...s.failures, [name]: error } }));
      // The agent refused because our picture was old. Get the new one now.
      if (error.reasonCode === "STALE_REVISION" || error.reasonCode === "CONFLICT" || error.reasonCode === "NOT_FOUND") {
        void this.agent.resync();
        void this.agent.load("exits", "profiles", "service");
      }
      // It says so in its status only, and every page has to know, not only the one that asked.
      if (error.reasonCode === "STORAGE_FULL" || error.safeParams?.reason === "STORAGE_READ_ONLY") void this.agent.load("service");
      if (error.reasonCode === "AGENT_UNREACHABLE" || error.reasonCode === "TIMEOUT") void this.agent.resync();
      return { ok: false, error };
    } finally {
      this.store.set((s) => ({ pending: without(s.pending, name) }));
    }
  }

  call<C extends Command>(name: string, command: C, payload: RequestOf<C>): Promise<Outcome<ResponseOf<C>>> {
    return this.run(name, () => this.agent.bridge.call(command, payload));
  }

  forget(...names: string[]): void {
    this.store.set((s) => ({ failures: names.reduce((all, name) => without(all, name), s.failures) }));
  }
}

function without<V>(record: Readonly<Record<string, V>>, name: string): Readonly<Record<string, V>> {
  if (!(name in record)) return record;
  const { [name]: _gone, ...rest } = record;
  return rest;
}
