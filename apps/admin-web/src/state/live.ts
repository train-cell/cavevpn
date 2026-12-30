import { Client, OTHER_VERSION, Refusal, signedOut, UNREACHABLE, type Transport } from "../api/client";
import type { Capabilities, Devices, Exits, Filters, Identity, Policy, Resolvers, Session, Settings, Status } from "../api/types";
import { createStore, type Store } from "./store";

/** Everything a screen can show, and where it comes from. */
export interface Things {
  status: Status;
  devices: Devices;
  policy: Policy;
  exits: Exits;
  filters: Filters;
  resolvers: Resolvers;
  capabilities: Capabilities;
  settings: Settings;
}
export type Thing = keyof Things;

const PATHS: Record<Thing, string> = {
  status: "/v1/status",
  devices: "/v1/devices",
  policy: "/v1/policy",
  exits: "/v1/exits",
  filters: "/v1/filters",
  resolvers: "/v1/resolvers",
  capabilities: "/v1/capabilities",
  settings: "/v1/settings",
};
const TOPICS: Record<string, readonly Thing[]> = {
  devices: ["devices", "status"],
  policy: ["status", "policy", "exits", "filters", "devices"],
  change: ["status", "policy", "exits"],
  health: ["status", "exits", "filters"],
  identity: ["status"],
  settings: ["settings", "status"],
};
/** Counters and times that move without an event. Read again only while they are on screen. */
const MOVING: Partial<Record<Thing, number>> = { status: 15_000, devices: 10_000 };

export interface Read<T> {
  data: T | null;
  /** Why the newest attempt failed. Older data stays, marked as old. */
  error: Refusal | null;
  /** When `data` arrived, on this computer's clock. */
  at: number;
}

export type Phase = "opening" | "setup" | "signed-out" | "signed-in" | "unreachable" | "other-version";

type Shelf = { [K in Thing]: Read<Things[K]> };

export interface LiveState extends Shelf {
  phase: Phase;
  identity: Identity | null;
  /** Why the person is in front of the sign-in page again. */
  farewell: "" | "ended" | "left";
  /** The gateway tells about changes as they happen. */
  live: boolean;
}

const nothing = { data: null, error: null, at: 0 };

export class Live {
  readonly client: Client;
  readonly store: Store<LiveState>;
  private wanted = new Map<Thing, number>();
  private running = new Map<Thing, Promise<void>>();
  private stale = new Set<Thing>();
  private tried = new Map<Thing, number>();
  private unfollow: (() => void) | null = null;
  private timer = 0;
  private closed = false;

  constructor(
    readonly transport: Transport,
    /** The time that a screen compares the gateway's times with. */
    readonly now: () => number = Date.now,
  ) {
    this.client = new Client(transport, () => this.close({ phase: "other-version", farewell: "" }));
    this.store = createStore<LiveState>({
      phase: "opening",
      identity: null,
      farewell: "",
      live: false,
      status: nothing,
      devices: nothing,
      policy: nothing,
      exits: nothing,
      filters: nothing,
      resolvers: nothing,
      capabilities: nothing,
      settings: nothing,
    });
  }

  /** Finds out where the person stands. A page that was loaded again continues its session. */
  async open(): Promise<void> {
    this.closed = false;
    try {
      const identity = await this.client.read<Identity>("/v1/identity", {}, false);
      this.store.set({ identity });
      if (identity.state === "setup") return this.store.set({ phase: "setup" });
    } catch (error) {
      return this.missed(error, "unreachable");
    }
    try {
      await this.client.read<Session>("/v1/session");
      this.enter();
    } catch (error) {
      this.missed(error, "signed-out");
    }
  }

  private missed(error: unknown, otherwise: Phase): void {
    const code = error instanceof Refusal ? error.code : "";
    if (code !== OTHER_VERSION) this.store.set({ phase: code === UNREACHABLE ? "unreachable" : otherwise });
  }

  enter(): void {
    this.closed = false;
    this.store.set({ phase: "signed-in", farewell: "" });
    this.unfollow?.();
    this.unfollow = this.transport.follow({
      topic: (topic) => this.heard(topic),
      live: (live) => {
        if (!live) this.client.doubt();
        this.store.set({ live });
      },
      ended: () => this.leave("ended"),
    });
    clearInterval(this.timer);
    this.timer = window.setInterval(() => this.tick(), 1000);
    document.addEventListener("visibilitychange", this.shown);
    for (const thing of this.wanted.keys()) void this.load(thing);
  }

  leave(farewell: "ended" | "left"): void {
    this.close({ phase: "signed-out", farewell });
  }

  /** Nothing about the gateway stays on the screen or in memory. */
  private close(end: Pick<LiveState, "phase" | "farewell">): void {
    if (this.closed) return;
    this.closed = true;
    this.stop();
    const empty = Object.fromEntries((Object.keys(PATHS) as Thing[]).map((thing) => [thing, nothing])) as unknown as Shelf;
    this.store.set({ ...empty, ...end, live: false });
  }

  stop(): void {
    this.unfollow?.();
    this.unfollow = null;
    clearInterval(this.timer);
    document.removeEventListener("visibilitychange", this.shown);
  }

  /** A screen needs this for as long as it is open. */
  want(thing: Thing): () => void {
    this.wanted.set(thing, (this.wanted.get(thing) ?? 0) + 1);
    if (this.store.get()[thing].data === null || this.stale.has(thing) || MOVING[thing]) void this.load(thing);
    return () => {
      const left = (this.wanted.get(thing) ?? 1) - 1;
      if (left > 0) this.wanted.set(thing, left);
      else this.wanted.delete(thing);
    };
  }

  async load(thing: Thing): Promise<void> {
    if (this.store.get().phase !== "signed-in") return;
    const busy = this.running.get(thing);
    if (busy) {
      this.stale.add(thing); // the answer on its way may be from before
      return busy;
    }
    const run = (async (): Promise<void> => {
      do {
        this.stale.delete(thing);
        this.tried.set(thing, performance.now());
        try {
          this.put(thing, { data: await this.client.read<never>(PATHS[thing]), error: null, at: this.now() });
        } catch (error) {
          if (!(error instanceof Refusal)) throw error;
          if (this.over(error)) return;
          this.put(thing, { ...this.store.get()[thing], error });
        }
      } while (this.stale.has(thing) && !this.closed);
    })();
    this.running.set(thing, run);
    await run.finally(() => this.running.delete(thing));
  }

  /** After a change of this window. The events would bring the same a moment later. */
  async refresh(...things: Thing[]): Promise<void> {
    await Promise.all(things.map((thing) => (this.wanted.has(thing) ? this.load(thing) : void this.stale.add(thing))));
  }

  /** Any call that shows the session is over ends it here too. With another version it has ended already. */
  over(error: unknown): boolean {
    if (error instanceof Refusal && error.code === OTHER_VERSION) return true;
    if (signedOut(error)) {
      this.leave("ended");
      return true;
    }
    return false;
  }

  private put<K extends Thing>(thing: K, read: Read<Things[K]>): void {
    if (this.closed) return;
    this.store.set({ [thing]: read } as unknown as Partial<LiveState>);
  }

  private heard(topic: string): void {
    void this.refresh(...(TOPICS[topic] ?? (Object.keys(PATHS) as Thing[])));
  }

  private readonly shown = (): void => {
    if (document.visibilityState === "visible") this.tick();
  };

  private tick(): void {
    if (document.visibilityState !== "visible") return;
    for (const thing of this.wanted.keys()) {
      const every = this.store.get()[thing].error ? 5000 : MOVING[thing];
      if (every && performance.now() - (this.tried.get(thing) ?? 0) >= every && !this.running.has(thing)) void this.load(thing);
    }
  }
}
