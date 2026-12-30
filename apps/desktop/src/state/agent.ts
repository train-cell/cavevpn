import type { AgentEvent, ApiError, Bridge, Capabilities, Exception, Exit, LinkState, Operation, Profile, RecoveryReport, ResponseOf, Snapshot } from "@cavevpn/contracts";
import { toApiError } from "../bridge/errors";
import { clock } from "../lib/clock";
import { createStore, type Store } from "../lib/store";
import { tellApart } from "./names";
import { follow, withResult, type SoFar } from "./speed";

export type Filters = ResponseOf<"filters.list">;
export type Service = ResponseOf<"service.status">;
export type PersonalRule = ResponseOf<"personalRules.list">["items"][number];
export type KnownNetwork = ResponseOf<"networks.list">["items"][number];
export type Gateway = ResponseOf<"gateway.inspect">;
export type Speed = ResponseOf<"speed.results">;

/** A list from the agent. Old data stays visible, marked, when a refresh fails. */
export interface Loadable<T> {
  data: T | null;
  error: ApiError | null;
  loading: boolean;
  /** Wall time of the last good answer. */
  at: number | null;
}

export interface Lists {
  exits: Loadable<Exit[]>;
  profiles: Loadable<Profile[]>;
  filters: Loadable<Filters>;
  exceptions: Loadable<Exception[]>;
  personalRules: Loadable<PersonalRule[]>;
  service: Loadable<Service>;
  capabilities: Loadable<Capabilities>;
  networks: Loadable<KnownNetwork[]>;
  gateway: Loadable<Gateway>;
  recovery: Loadable<RecoveryReport>;
  speed: Loadable<Speed>;
}
export type ListName = keyof Lists;

export interface Tick {
  at: string;
  mono: number;
  rxBytes: number | null;
  txBytes: number | null;
  handshakeAgeSeconds: number | null;
}

export type ModelAnswer = Extract<AgentEvent, { event: "advice.answered" }>["data"];

export interface AgentState extends Lists {
  link: LinkState;
  /** The line that lets this account use the service, exactly as it came. Only while the link is "denied". */
  accessCommand: string | null;
  snapshot: Snapshot | null;
  /** When the snapshot arrived, on the clock that never goes back. */
  snapshotMono: number;
  operations: Readonly<Record<string, Operation>>;
  /**
   * The exit that was used or asked for last while this app runs, and whether
   * the person picked it. Kept in memory only, because it is a history.
   */
  last: { exitId: string; picked: boolean } | null;
  /** How the last change that waited for the person ended, until the window has told it. */
  settled: { changeId: string; outcome: "confirmed" | "rolled-back" } | null;
  ticks: readonly Tick[];
  /** What the model of the person wrote, by the question it belongs to. */
  answers: Readonly<Record<string, ModelAnswer>>;
  /** What the speed test that runs has said until now. */
  soFar: SoFar | null;
  /** The speed tests that this window asked for, or that the service told this account alone. */
  ownTests: readonly string[];
}

const empty = <T>(): Loadable<T> => ({ data: null, error: null, loading: false, at: null });

/** Snapshots with this stream describe an earlier run and prove nothing. */
export const LAST_KNOWN_STREAM = "last-known";

/**
 * True only for a snapshot that the agent sent on the link that is up now.
 * Every protected colour, word and symbol on the screen depends on this.
 */
export function isConfirmed(state: Pick<AgentState, "link" | "snapshot">): state is { link: "ready"; snapshot: Snapshot } {
  return state.link === "ready" && state.snapshot !== null && state.snapshot.streamId !== LAST_KNOWN_STREAM;
}

const KEEP_TICKS = 120;
const KEEP_OPERATIONS = 30;
const KEEP_ANSWERS = 4;

async function allPages<T>(page: (cursor: string | null) => Promise<{ items: T[]; nextCursor?: string | null }>): Promise<T[]> {
  const items: T[] = [];
  let cursor: string | null = null;
  for (let i = 0; i < 100; i++) {
    const answer: { items: T[]; nextCursor?: string | null } = await page(cursor);
    items.push(...answer.items);
    if (!answer.nextCursor || answer.nextCursor === cursor) return items;
    cursor = answer.nextCursor;
  }
  return items;
}

export interface Agent {
  readonly bridge: Bridge;
  readonly store: Store<AgentState>;
  start(): () => void;
  /** Asks for a full snapshot again. Used by "try again" and after a gap. */
  resync(): Promise<boolean>;
  load(...names: ListName[]): Promise<void>;
  /** Remembers a speed test as one of this account. */
  ownTest(operationId: string): void;
  /** Puts an answer into a list without waiting for the next event. */
  patch<N extends ListName>(name: N, change: (data: NonNullable<Lists[N]["data"]>) => NonNullable<Lists[N]["data"]>): void;
}

export function createAgent(bridge: Bridge): Agent {
  const store = createStore<AgentState>({
    link: "connecting",
    accessCommand: null,
    snapshot: null,
    snapshotMono: 0,
    operations: {},
    last: null,
    settled: null,
    ticks: [],
    answers: {},
    soFar: null,
    ownTests: [],
    exits: empty(),
    profiles: empty(),
    filters: empty(),
    exceptions: empty(),
    personalRules: empty(),
    service: empty(),
    capabilities: empty(),
    networks: empty(),
    gateway: empty(),
    recovery: empty(),
    speed: empty(),
  });

  // Whoever gives a profile another preferred exit says something newer than the exit that was picked before.
  let known = store.get().profiles.data;
  store.subscribe(() => {
    const { profiles, last } = store.get();
    const before = known;
    known = profiles.data;
    if (!last?.picked || !before || !known || before === known) return;
    const newer = known.some((p) => p.preferredExitId && before.some((old) => old.profileId === p.profileId && old.preferredExitId !== p.preferredExitId));
    if (newer) store.set({ last: { ...last, picked: false } });
  });

  const readers: { [N in ListName]: () => Promise<NonNullable<Lists[N]["data"]>> } = {
    exits: async () => tellApart(await allPages((cursor) => bridge.call("exits.list", { cursor }))),
    profiles: () => allPages((cursor) => bridge.call("profiles.list", { cursor })),
    filters: () => bridge.call("filters.list", {}),
    exceptions: () => allPages((cursor) => bridge.call("exceptions.list", { cursor })),
    personalRules: () => allPages((cursor) => bridge.call("personalRules.list", { cursor })),
    service: () => bridge.call("service.status", {}),
    capabilities: () => bridge.call("capabilities.get", {}),
    networks: async () => (await bridge.call("networks.list", {})).items,
    gateway: () => bridge.call("gateway.inspect", {}),
    recovery: () => bridge.call("recovery.inspect", {}),
    speed: async () => {
      const answer = await bridge.call("speed.results", {});
      if (answer.running) ownTest(answer.running.operationId);
      return answer;
    },
  };

  // A late answer to an old question must not replace a newer one.
  const turn: Partial<Record<ListName, number>> = {};
  const wanted = new Set<ListName>(["exits", "profiles", "gateway", "service", "capabilities"]);

  async function loadOne<N extends ListName>(name: N): Promise<void> {
    wanted.add(name);
    const mine = (turn[name] = (turn[name] ?? 0) + 1);
    const put = (next: Partial<Loadable<unknown>>): void => {
      if (turn[name] === mine) store.set((s) => ({ [name]: { ...s[name], ...next } }) as Partial<AgentState>);
    };
    put({ loading: true });
    try {
      put({ data: await readers[name](), error: null, loading: false, at: clock().now() });
    } catch (cause) {
      put({ error: toApiError(cause), loading: false });
    }
  }
  const load = async (...names: ListName[]): Promise<void> => {
    await Promise.all(names.map((name) => loadOne(name)));
  };

  function noteOperation(operation: Operation | null): void {
    if (!operation) return;
    store.set((s) => {
      const others = Object.entries(s.operations).filter(([id]) => id !== operation.operationId);
      return { operations: Object.fromEntries([...others.slice(-KEEP_OPERATIONS + 1), [operation.operationId, operation]]) };
    });
  }

  function ownTest(operationId: string): void {
    store.set((s) => (s.ownTests.includes(operationId) ? {} : { ownTests: [...s.ownTests.slice(-KEEP_OPERATIONS + 1), operationId] }));
  }

  function acceptSnapshot(next: Snapshot): void {
    const old = store.get().snapshot;
    // The shell already drops old events. This is a cheap second check: an
    // earlier attempt may never bring back a success.
    if (old && old.streamId === next.streamId && (next.generation < old.generation || (next.generation === old.generation && next.sequence < old.sequence))) return;
    const exitId = next.streamId === LAST_KNOWN_STREAM ? null : (next.requestedExitId ?? next.activeExitId);
    store.set((s) => ({ snapshot: next, snapshotMono: clock().mono(), ...(exitId === null || exitId === s.last?.exitId ? {} : { last: { exitId, picked: false } }) }));
    noteOperation(next.operation);
  }

  let gapCheck: (() => void) | null = null;
  function onEvent(event: AgentEvent): void {
    const before = store.get().snapshot;
    if (event.event === "connection.state") {
      acceptSnapshot(event.data);
      return;
    }
    if (before && before.streamId !== LAST_KNOWN_STREAM && event.streamId !== before.streamId) {
      // Another stream means another agent run. Ask instead of guessing.
      gapCheck ??= clock().after(100, () => {
        gapCheck = null;
        void resync();
      });
      return;
    }
    switch (event.event) {
      case "operation.progress":
        noteOperation(event.data);
        break;
      case "exits.changed":
        // The service has no event of its own for the gateway. Whatever changes about it is told with this one.
        void load("exits", "gateway");
        break;
      case "profiles.changed":
        void load("profiles", "exits");
        break;
      case "networks.changed":
        // Rules belong to a network, so other ones may be in force now.
        void load("service", ...(["networks"] as const).filter((name) => wanted.has(name)));
        break;
      case "filters.changed":
        // The service says the same word when an exception or a rule of the firewall ends, and the rules come with "service".
        void load("filters", "service", ...(["exceptions", "personalRules"] as const).filter((name) => wanted.has(name)));
        break;
      case "preferences.changed":
        patch("service", (service) => ({ ...service, preferences: event.data }));
        break;
      case "policy.pending":
        store.set((s) => (s.snapshot ? { snapshot: { ...s.snapshot, pendingConfirmation: event.data }, snapshotMono: clock().mono(), settled: null } : {}));
        break;
      case "policy.settled":
        store.set((s) => ({
          settled: event.data,
          ...(s.snapshot?.pendingConfirmation?.changeId === event.data.changeId ? { snapshot: { ...s.snapshot, pendingConfirmation: null } } : {}),
        }));
        void load("service", "profiles");
        break;
      case "metrics.tick":
        store.set((s) => ({ ticks: [...s.ticks.slice(-KEEP_TICKS + 1), { ...event.data, mono: clock().mono() }] }));
        break;
      case "updates.changed":
        patch("service", (service) => ({ ...service, updates: [...service.updates.filter((u) => u.channel !== event.data.channel), event.data] }));
        break;
      case "advice.answered":
        // It may come before the answer to the question, or long after it. Whoever asked knows which one is theirs.
        store.set((s) => ({ answers: Object.fromEntries([...Object.entries(s.answers).slice(-KEEP_ANSWERS + 1), [event.data.adviceId, event.data]]) }));
        break;
      case "speed.changed": {
        const { running, result } = event.data;
        if (running) ownTest(running.operationId);
        store.set((s) => ({ soFar: running && follow(s.soFar, running) }));
        // One alone would look like the only one, so it waits for the others when they were not read yet.
        const unread = store.get().speed.data === null;
        patch("speed", ({ results }) => ({ running, results: result ? withResult(results, result) : results }));
        // The new one is on the screen at once. Which older ones it replaced is for the service to say.
        if (unread || result) void load("speed");
        break;
      }
      case "recovery.needed":
        store.set((s) => ({ recovery: { ...s.recovery, data: event.data, error: null, at: clock().now() } }));
        break;
    }
  }

  function onLink(link: LinkState, command: string | null = null): void {
    const { link: before, snapshot, speed } = store.get();
    if (link !== "ready") {
      // What was true before the break proves nothing after it. Only a new
      // snapshot can confirm a state again, even if the link comes back first.
      store.set({ link, accessCommand: link === "denied" ? command : null, ticks: [], soFar: null, speed: { ...speed, data: speed.data && { ...speed.data, running: null } }, snapshot: snapshot && { ...snapshot, streamId: LAST_KNOWN_STREAM, sequence: 0 } });
      return;
    }
    store.set({ link, accessCommand: null });
    if (before === "ready") return;
    void load(...wanted);
    if (!isConfirmed(store.get())) void resync();
  }

  // Several parts may ask at the same moment. One answer serves them all.
  let asking: Promise<boolean> | null = null;
  const resync = (): Promise<boolean> =>
    (asking ??= askSnapshot().finally(() => {
      asking = null;
    }));

  async function askSnapshot(): Promise<boolean> {
    try {
      const snapshot = await bridge.call("core.snapshot", { subscribe: true });
      acceptSnapshot(snapshot);
      if (snapshot.streamId !== LAST_KNOWN_STREAM && store.get().link !== "ready") onLink("ready");
      return isConfirmed(store.get());
    } catch (cause) {
      const { reasonCode } = toApiError(cause);
      // Without access every question fails. That says nothing new, and the way in has to stay on the screen.
      const { link, accessCommand } = store.get();
      if (link === "denied" || reasonCode === "PERMISSION_DENIED") onLink("denied", accessCommand);
      else onLink(reasonCode === "SCHEMA_UNSUPPORTED" ? "incompatible" : "unreachable");
      return false;
    }
  }

  function patch<N extends ListName>(name: N, change: (data: NonNullable<Lists[N]["data"]>) => NonNullable<Lists[N]["data"]>): void {
    store.set((s) => {
      const list = s[name];
      return list.data === null ? {} : ({ [name]: { ...list, data: change(list.data as NonNullable<Lists[N]["data"]>) } } as Partial<AgentState>);
    });
  }

  return {
    bridge,
    store,
    load,
    patch,
    resync,
    ownTest,
    start() {
      // Listeners first, so that nothing is missed between the two steps.
      const stops = [bridge.onEvent(onEvent), bridge.onLink(onLink)];
      void resync();
      return () => {
        for (const stop of stops) stop();
        gapCheck?.();
        gapCheck = null;
      };
    },
  };
}
