import { readFileSync } from "node:fs";
import type { AgentEvent, Bridge, Command, LinkState, Preferences, RequestOf, ResponseOf, Snapshot } from "@cavevpn/contracts";
import { AgentError } from "@cavevpn/contracts";
import { GeoIndex, parseCities, parseCountries } from "@cavevpn/atlas";
import { apiError } from "../../src/bridge/errors";
import { setClock } from "../../src/lib/clock";
import { DemoClock } from "../../src/demo/clock";
import { demoBinding, demoCapabilities, demoExits, demoPreferences, demoProfiles, demoService, demoSnapshot } from "../../src/demo/data";
import type { AgentState, Loadable, Service } from "../../src/state/agent";

const pack = (name: string): string => readFileSync(new URL(`../../../../packages/atlas/pack/${name}`, import.meta.url), "utf8");

export function fullIndex(): GeoIndex {
  const index = new GeoIndex(parseCountries(pack("countries.txt")));
  index.addCities(parseCities(pack("cities.txt")));
  return index;
}

export function freezeTime(): DemoClock {
  const clock = new DemoClock(true);
  setClock(clock);
  return clock;
}

export const loaded = <T>(data: T | null): Loadable<T> => ({ data, error: null, loading: false, at: 0 });

export const knownService = (more: Partial<Preferences> = {}): Service => ({ service: demoService(), preferences: { ...demoPreferences(), ...more }, updates: [], rules: [] });
type PanelState = Pick<AgentState, "link" | "snapshot" | "operations" | "exits" | "profiles" | "gateway" | "capabilities" | "service" | "last">;
export const stateWith = (snapshot: Snapshot | null, more: Partial<PanelState> = {}): PanelState => ({ link: "ready", snapshot, operations: {}, exits: loaded(demoExits()), profiles: loaded(demoProfiles()), gateway: loaded({ binding: demoBinding("active"), offer: null }), capabilities: loaded(demoCapabilities()), service: loaded(knownService()), last: null, ...more });

/** A bridge that a test drives by hand. It answers only what the test gave it. */
export class HandBridge implements Bridge {
  readonly kind = "demo" as const;
  readonly calls: { command: Command; payload: unknown }[] = [];
  private event: (event: AgentEvent) => void = () => undefined;
  private link: (state: LinkState, command?: string | null) => void = () => undefined;
  answers: { [C in Command]?: (payload: RequestOf<C>) => ResponseOf<C> | Promise<ResponseOf<C>> } = {
    "core.snapshot": () => demoSnapshot(),
    "exits.list": () => ({ items: demoExits(), nextCursor: null }),
    "profiles.list": () => ({ items: demoProfiles(), nextCursor: null }),
  };
  async call<C extends Command>(command: C, payload: RequestOf<C>): Promise<ResponseOf<C>> {
    this.calls.push({ command, payload });
    const answer = this.answers[command] as ((payload: RequestOf<C>) => ResponseOf<C> | Promise<ResponseOf<C>>) | undefined;
    if (!answer) throw new AgentError(apiError("NOT_IMPLEMENTED", false));
    return answer(payload);
  }
  count = (command: Command): number => this.calls.filter((c) => c.command === command).length;
  onEvent(listener: (event: AgentEvent) => void): () => void {
    this.event = listener;
    return () => (this.event = () => undefined);
  }
  onLink(listener: (state: LinkState, command?: string | null) => void): () => void {
    this.link = listener;
    return () => (this.link = () => undefined);
  }
  send(snapshot: Snapshot): void {
    this.event({ schemaVersion: 1, streamId: snapshot.streamId, sequence: snapshot.sequence, revision: snapshot.revision, generation: snapshot.generation, operationId: null, event: "connection.state", data: snapshot } as unknown as AgentEvent);
  }
  emit(event: AgentEvent["event"], data: unknown, streamId = "demo-1"): void {
    this.event({ schemaVersion: 1, streamId, sequence: 9, revision: 1, generation: 1, operationId: null, event, data } as unknown as AgentEvent);
  }
  setLink(state: LinkState, command: string | null = null): void {
    this.link(state, command);
  }
  importExitFile = async (): Promise<null> => null;
  inspectExitText = async (): Promise<never> => Promise.reject(new AgentError(apiError("NOT_IMPLEMENTED", false)));
  saveDiagnostics = async (): Promise<boolean> => false;
  openHelp = async (): Promise<void> => undefined;
  setTrayText = async (): Promise<void> => undefined;
  onTrayAction = (): (() => void) => () => undefined;
  onWindowBlur = (): (() => void) => () => undefined;
}

export const settle = async (): Promise<void> => {
  for (let i = 0; i < 12; i++) await Promise.resolve();
};
