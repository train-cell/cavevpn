import { AgentError, type AgentEvent, type ApiError, type Bridge, type Capabilities, type ChangePreview, type Command, type Exception, type Exit, type ExitDraft, type LinkState, type MetricSummary, type Operation, type Preferences, type Profile, type RequestOf, type ResponseOf, type ServiceStatus, type Snapshot, type UpdateStatus } from "@cavevpn/contracts";
import { apiError } from "../bridge/errors";
import { asksStrict, cannotPause, strictLacks } from "../state/abilities";
import { ACTIVE_STATES, MOVING_STATES, isBroken, mismatches, needsIp } from "../state/connection";
import { gapOf, takesExit, viaGateway } from "../state/route";
import { rulesOf } from "./advice";
import { contradiction, exitProblem, protects } from "./rules";
import type { DemoClock } from "./clock";
import { DemoGateway, OWN_DEVICE } from "./gateway";
import { inEnglish } from "./names";
import { DemoSpeed, SERVERS, type SpeedChoice, type SpeedEnd, type SpeedPast } from "./speed";
import { wayNow, whyNotNow } from "../state/speed";
import { SCENES, at, demoActions, demoBinding, demoCapabilities, demoExits, demoFilters, demoPreferences, demoProfiles, demoRules, demoService, demoSnapshot, demoUpdates, freshFilters, managedProfile, oldFilters, type ResolverMode, type SceneName, type UpdateMode } from "./data";

export interface DemoOptions {
  scene: SceneName;
  link: LinkState;
  /** The line that would let this account in, for the link "denied". */
  command: string | null;
  /** Answers that fail, by command. */
  fail: Partial<Record<string, ApiError["reasonCode"]>>;
  exits: Exit[] | null;
  gateway: "none" | "pending" | "active";
  onboarding: boolean;
  /** Just installed: nothing is there that a person has to make first. */
  fresh: boolean;
  history: boolean;
  /** History from before, while storing is off. */
  stored: boolean;
  home: string | null;
  /** The language of the invented names. The one of the window is another matter. */
  names: "el" | "en";
  recovery: boolean;
  /** What the service finds in a file or in typed text. The last two are about an exit that is there already. */
  file: "good" | "problems" | "duplicate" | "cancel" | "same" | "unread";
  /** What the build can do about new versions. */
  updates: UpdateMode;
  platform: Capabilities["platform"];
  /** Who brought Unbound, or that it is missing. */
  resolver: ResolverMode;
  /** Whether the service can save anything. */
  storage: ServiceStatus["storage"];
  /** The computer left the network that its rules were given for. */
  moved: boolean;
  /** Nobody has updated the filter lists for weeks. */
  oldLists: boolean;
  /** Milliseconds between two measurements of a running connection. */
  pace: number;
  /** The administrator has put a profile in place. */
  managed: boolean;
  /** What a model on this computer does with a question. */
  model: "off" | "answers" | "slow" | "unusable" | "unreachable";
  /** The server for speed tests that was chosen earlier. */
  speedServer: SpeedChoice;
  /** What was measured earlier. */
  speedPast: SpeedPast;
  /** How a speed test ends. */
  speedEnd: SpeedEnd;
  /** Whether the exit answers when a pause ends, or only after `answerAgain`. */
  pauseEnd: "back" | "away";
  look: Partial<Pick<ResponseOf<"service.status">["preferences"], "language" | "theme" | "reducedMotion">>;
}

/** A refusal as the service words it: the code and what may be shown about it. */
const refusal = (reasonCode: ApiError["reasonCode"], safeParams?: NonNullable<ApiError["safeParams"]>, nextAction: ApiError["nextAction"] = null): AgentError =>
  new AgentError({ ...apiError(reasonCode, false), nextAction, ...(safeParams ? { safeParams } : {}) });

const onOff = (on: boolean): string => (on ? "on" : "off");

type PathSize = NonNullable<ResponseOf<"health.run">["pathSize"]>;
type Handlers = { [C in Command]?: (payload: RequestOf<C>) => ResponseOf<C> | Promise<ResponseOf<C>> };

/** What the service answers without asking which version of the settings the window has seen. */
const READS: ReadonlySet<Command> = new Set(["core.snapshot", "capabilities.get", "operations.get", "profiles.list", "exits.list", "networks.list", "filters.list", "exceptions.list", "personalRules.list", "audit.list", "gateway.inspect", "gatewayAdmin.read", "policy.preview", "dns.explain", "metrics.summary", "speed.results", "diagnostics.preview", "recovery.inspect", "service.status"]);

/** What works without room on the disk: nothing of it is written down, and the way back to the network does not wait for that. */
const UNWRITTEN: ReadonlySet<Command> = new Set(["connection.disconnect", "exits.inspect", "exits.deviceKey", "health.run", "advice.ask", "diagnostics.save", "speed.cancel", "updates.check", "updates.verify", "gatewayAdmin.open", "gatewayAdmin.close", "gatewayAdmin.request"]);

const { gatewayFingerprint: PRINT, devicePublicKey: KEY_DEVICE, deviceFingerprint: PRINT_DEVICE } = demoBinding("active");
const KEY_NEXT = KEY_DEVICE.replace("DEMO", "NEXT");
const PRINT_NEXT = "5C08-E1F4-27BD-903A-6E51-D7C2";

/**
 * Plays the part of the agent in a demo build. It changes nothing on any
 * computer. Its only purpose is to bring the window into each state.
 */
export class DemoAgent implements Bridge {
  readonly kind = "demo";
  /** Every command the window sent, so that a test can prove what it did not send. */
  readonly log: { command: Command; payload: unknown }[] = [];
  readonly tray: unknown[] = [];

  private readonly events = new Set<(event: AgentEvent) => void>();
  private readonly links = new Set<(state: LinkState, command?: string | null) => void>();
  /** The connection that a running change is leaving. */
  private before: Snapshot | null = null;
  private readonly trays = new Set<() => void>();
  private readonly blurs = new Set<() => void>();
  private snapshot: Snapshot;
  private link: LinkState;
  private exits: Exit[];
  private profiles = demoProfiles();
  private filters = demoFilters();
  private preferences: Preferences;
  private rules: ReturnType<typeof demoRules>;
  private updates: UpdateStatus[];
  private actions = demoActions();
  private exceptions: Exception[] = [{ id: "ex-1", domain: "cdn.example.org", includeSubdomains: true, categories: ["ads", "trackers"], createdAt: at(-600), expiresAt: at(3000) }];
  private personal = [{ id: "pr-1", domain: "tracker.example.net", includeSubdomains: true, createdAt: at(-86_400) }];
  private binding: ResponseOf<"gateway.inspect">["binding"];
  private nextKey: ResponseOf<"gateway.inspect">["binding"] = null;
  private count = 100;
  private unheard = false;
  private stored: boolean;
  private script: (() => void)[] = [];
  private nextEnd: (() => void) | null = null;
  private thinking: (() => void) | null = null;
  /** The answers about the packet size, one after the other. The last one stays. */
  sizes: PathSize[] = [{ status: "pending" }, { status: "pass", reasonCode: "PATH_SIZE_FITS", largest: 1420, tunnel: 1420 }];
  readonly gateway: DemoGateway;
  readonly speed: DemoSpeed;
  private approved = false;
  private ending: string | null = null;
  /** The change that goes back by itself when nobody confirms it. */
  private waiting: string | null = null;
  /** The version of an exit that comes back then. */
  private trial: Exit | null = null;
  private network = "net-2";
  private bytes = { rx: 4_200_000, tx: 610_000 };
  private changes = new Map<string, () => void>();

  constructor(
    private readonly clock: DemoClock,
    private readonly options: DemoOptions,
  ) {
    this.gateway = new DemoGateway(clock, PRINT_DEVICE);
    this.link = options.link;
    this.snapshot = SCENES[options.scene]();
    this.exits = options.exits ?? demoExits();
    this.updates = demoUpdates(options.updates);
    if (options.fresh) {
      this.exits = options.exits ?? [];
      [this.profiles, this.exceptions, this.personal] = [[], [], []];
      this.filters = freshFilters();
    }
    if (options.oldLists) this.filters = oldFilters();
    if (options.managed) this.profiles = [...this.profiles, managedProfile()];
    this.rules = demoRules(options.moved).filter((rule) => rule.builtin || !options.fresh);
    this.preferences = { ...demoPreferences(), ...(options.model === "off" ? {} : { localModelUrl: "http://127.0.0.1:11434", localModelName: "small-local-model" }), ...options.look, speedServer: SERVERS[options.speedServer], historyEnabled: options.history, onboardingDone: !options.onboarding && !options.fresh, homeLocationId: options.home, ...(options.fresh ? { homeLocationId: null, resolverId: null, exitIpVerifierUrl: null } : {}) };
    this.stored = options.history || options.stored;
    // Nobody is connected through a gateway that was never joined.
    this.binding = options.gateway !== "none" ? demoBinding(options.gateway) : options.scene === "HOME_ACTIVE" ? demoBinding("active") : null;
    this.speed = new DemoSpeed(
      {
        clock,
        way: () => wayNow({ link: this.link, snapshot: this.snapshot }),
        network: () => this.network,
        why: () => whyNotNow({ link: this.link, snapshot: this.snapshot }),
        server: () => this.preferences.speedServer,
        // It changes nothing, so the generation stays.
        operation: () => ({ ...this.operation("speed-test"), generation: this.snapshot.generation }),
        over: (operation, result) => this.over(operation, result),
        emit: (event, data, more) => this.emit(event, data as never, more),
      },
      options.speedPast,
      { how: options.speedEnd },
    );
    clock.every(options.pace, () => this.tick());
    this.watchEnds();
  }

  // Bridge ---------------------------------------------------------------

  async call<C extends Command>(command: C, payload: RequestOf<C>): Promise<ResponseOf<C>> {
    this.log.push({ command, payload });
    await Promise.resolve();
    if (this.link !== "ready" && command !== "core.snapshot") throw this.noLink();
    const code = this.options.fail[command];
    if (code) throw new AgentError(apiError(code));
    const handler = this.handlers[command] as ((payload: RequestOf<C>) => ResponseOf<C> | Promise<ResponseOf<C>>) | undefined;
    if (!handler) throw new AgentError(apiError("NOT_IMPLEMENTED", false));
    if (this.unheard && !READS.has(command)) throw new AgentError(apiError("STALE_REVISION"));
    if (this.options.storage !== "ok" && !READS.has(command) && !UNWRITTEN.has(command)) throw this.options.storage === "full" ? refusal("STORAGE_FULL") : refusal("INTERNAL", { reason: "STORAGE_READ_ONLY" });
    return this.named(structuredClone(await handler(payload)));
  }
  private named<T>(answer: T): T {
    return this.options.names === "en" ? inEnglish(answer) : answer;
  }

  onEvent(listener: (event: AgentEvent) => void): () => void {
    this.events.add(listener);
    return () => this.events.delete(listener);
  }
  onLink(listener: (state: LinkState, command?: string | null) => void): () => void {
    this.links.add(listener);
    return () => this.links.delete(listener);
  }
  async importExitFile(format: "wireguard" | "cavevpn-exit" | "gateway-invite", replaceExitId?: string): Promise<ExitDraft | null> {
    return this.options.file === "cancel" && !this.options.fail["exits.inspect"] ? null : this.inspect(format, replaceExitId);
  }
  /** The text holds a key, so it is not written down here either. */
  async inspectExitText(format: "wireguard" | "cavevpn-exit", text: string, replaceExitId?: string): Promise<ExitDraft> {
    const draft = this.inspect(format, replaceExitId);
    const problems = format === "wireguard" ? [{ field: "Endpoint", code: "INVALID_ENDPOINT", line: 7 }, { field: "PersistentKeepalive", code: "INVALID_NUMBER", line: 9 }] : [{ field: "endpoint", code: "INVALID_ENDPOINT", line: null }, { field: "role", code: "MALFORMED_LINE", line: null }];
    return { ...draft, suggestedLabel: "", hasPresharedKey: text.includes("PresharedKey"), problems: draft.problems.length ? problems : [] };
  }
  private inspect(format: "wireguard" | "cavevpn-exit" | "gateway-invite", replaceExitId?: string): ExitDraft {
    const code = this.options.fail["exits.inspect"];
    if (code) throw new AgentError(apiError(code));
    const bad = this.options.file === "problems";
    const same = (field: string): boolean => this.options.file === "same" || !["server", "serverKey", "presharedKey"].includes(field);
    const fields = ["server", "serverKey", "ownKey", "presharedKey", "addresses", "dns", "networks", "mtu", "keepalive", "expectedIp"] as const;
    return {
      handle: "draft-demo",
      expiresAt: at(600),
      suggestedLabel: "Zürich",
      kind: format === "wireguard" ? "wireguard-profile" : "own-server",
      families: ["ipv4"],
      providesDns: true,
      supportedModes: bad ? [] : ["DIRECT"],
      hasPresharedKey: true,
      warnings: ["IPV6_BLOCKED"],
      problems: bad ? [{ field: "PostUp", code: "FORBIDDEN_DIRECTIVE", line: 6 }, { field: "Endpoint", code: "MISSING", line: null }] : [],
      duplicateOfExitId: this.options.file === "duplicate" ? "exit-ams" : null,
      expectedExitIpDeclared: false,
      ...(replaceExitId && !bad && this.options.file !== "unread" ? { changes: fields.map((field) => ({ field, same: same(field) })) } : {}),
    };
  }
  async saveDiagnostics(): Promise<boolean> {
    return true;
  }
  async openHelp(): Promise<void> {
    // There is no browser to open in a demo.
  }
  async setTrayText(text: unknown): Promise<void> {
    this.tray.push(text);
  }
  onTrayAction(listener: () => void): () => void {
    this.trays.add(listener);
    return () => this.trays.delete(listener);
  }
  onWindowBlur(listener: () => void): () => void {
    this.blurs.add(listener);
    return () => this.blurs.delete(listener);
  }

  // Controls for tests and for the gallery ---------------------------------

  pressTray(): void {
    for (const listener of this.trays) listener();
  }
  blur(): void {
    for (const listener of this.blurs) listener();
  }
  setLink(state: LinkState): void {
    this.link = state;
    this.tellLink();
  }
  private tellLink(): void {
    for (const listener of this.links) listener(this.link, this.link === "denied" ? this.options.command : null);
  }
  /** Why nothing is answered while there is no link. */
  private noLink(): AgentError {
    return new AgentError(apiError(this.link === "incompatible" ? "SCHEMA_UNSUPPORTED" : this.link === "denied" ? "PERMISSION_DENIED" : "AGENT_UNREACHABLE"));
  }
  show(scene: SceneName): void {
    this.stop();
    if (scene === "HOME_ACTIVE" && this.binding?.status !== "active") this.join(demoBinding("active"));
    this.push({ ...SCENES[scene](), generation: this.snapshot.generation + 1 });
  }
  /** What this computer knows of the gateway, and the word that tells every window. */
  private join<B extends DemoAgent["binding"]>(binding: B): B {
    this.binding = binding;
    this.emit("exits.changed", {});
    return binding;
  }
  setFailure(command: string, code: ApiError["reasonCode"] | null): void {
    if (code) this.options.fail[command] = code;
    else delete this.options.fail[command];
  }
  /** The disk gets full, or has room again. Nobody tells the window. */
  setStorage(storage: DemoOptions["storage"]): void {
    this.options.storage = storage;
  }
  setExits(change: (exits: Exit[]) => Exit[]): void {
    this.elsewhere({ exits: change });
  }
  /**
   * Another window or program changes something. This window hears of it at
   * once, or, "unheard", only after the service has turned its next wish away.
   */
  elsewhere(change: { exits?: (all: Exit[]) => Exit[]; profiles?: (all: Profile[]) => Profile[] }, unheard = false): void {
    if (change.exits) this.exits = change.exits(this.exits);
    if (change.profiles) this.profiles = change.profiles(this.profiles);
    this.unheard = unheard;
    if (unheard) return;
    if (change.exits) this.emit("exits.changed", {});
    if (change.profiles) this.emit("profiles.changed", {});
  }
  /** The computer goes to another network that it knows. */
  moveTo(networkId: "net-1" | "net-2"): void {
    this.network = networkId;
    this.emit("networks.changed", {});
  }
  /** The exit that was away at the end of a pause is there again, and the service, which never stopped trying, connects. */
  answerAgain(): void {
    this.options.pauseEnd = "back";
    if (this.snapshot.state === "BLOCKED") this.resume();
  }
  emit<E extends AgentEvent["event"]>(event: E, data: Extract<AgentEvent, { event: E }>["data"], more: Partial<AgentEvent> = {}): void {
    const { streamId, sequence, revision, generation } = this.snapshot;
    const message = { schemaVersion: 1, streamId, sequence, revision, generation, operationId: null, ...more, event, data: this.named(structuredClone(data)) } as unknown as AgentEvent;
    for (const listener of [...this.events]) listener(message);
  }
  push(change: Partial<Snapshot>): void {
    this.snapshot = { ...this.snapshot, ...change, sequence: this.snapshot.sequence + 1 };
    this.emit("connection.state", this.snapshot);
  }

  // Behaviour --------------------------------------------------------------

  /** Takes away what has ended and says so, as the service does. */
  private watchEnds(): void {
    this.nextEnd?.();
    const now = this.clock.now();
    const alive = ({ expiresAt }: { expiresAt: string | null }): boolean => expiresAt === null || Date.parse(expiresAt) > now;
    const before = this.exceptions.length + this.rules.length;
    this.exceptions = this.exceptions.filter(alive);
    this.rules = this.rules.filter(alive);
    const ends = [...this.exceptions, ...this.rules].flatMap(({ expiresAt }) => (expiresAt === null ? [] : [Date.parse(expiresAt)]));
    this.nextEnd = ends.length ? this.clock.after(Math.min(...ends) - now, () => this.watchEnds()) : null;
    if (this.exceptions.length + this.rules.length < before && this.link === "ready") this.emit("filters.changed", {});
  }

  /** A model that a person runs. It answers once, or says once why it does not. */
  private think(adviceId: string, model: string, { topic, language }: RequestOf<"advice.ask">): void {
    const how = this.options.model;
    const text = {
      state: { el: "Η εφαρμογή λέει ό,τι έχει ελέγξει η υπηρεσία. Αν κάτι δεν σου ταιριάζει, άνοιξε τις Λεπτομέρειες και δες ποιος έλεγχος λείπει.", en: "The app says what the service has checked. If something looks wrong, open Details and see which check is missing." },
      exits: { el: "Η έξοδος 1 απαντά πιο γρήγορα. Η έξοδος 2 είναι κοντά της και κάνει για εφεδρική.", en: "Exit 1 answers fastest. Exit 2 is close to it and would do as a spare." },
    }[topic][language];
    const [after, reasonCode] = how === "slow" ? [60_000, "MODEL_TOO_SLOW"] : how === "unusable" ? [1500, "MODEL_ANSWER_UNUSABLE"] : how === "unreachable" ? [300, "MODEL_UNREACHABLE"] : [1500, null];
    this.thinking = this.clock.after(after, () => {
      this.thinking = null;
      if (this.link === "ready") this.emit("advice.answered", { adviceId, text: reasonCode ? null : text, model, reasonCode });
    });
  }

  private tick(): void {
    if (this.link !== "ready" || this.snapshot.state !== "EXIT_ACTIVE") return;
    const wave = Math.sin(this.clock.mono() / 9000) + 1.4;
    this.bytes = { rx: this.bytes.rx + Math.round(wave * 2_400_000), tx: this.bytes.tx + Math.round(wave * 280_000) };
    this.emit("metrics.tick", { at: new Date(this.clock.now()).toISOString(), rxBytes: this.bytes.rx, txBytes: this.bytes.tx, handshakeAgeSeconds: Math.round((this.clock.mono() / 1000) % 120) });
    const from = (this.clock.now() - Date.parse(at(0))) / 1000;
    this.push({ evidence: this.snapshot.evidence.map((e) => (e.status === "pass" ? { ...e, checkedAt: at(from), expiresAt: at(from + 90) } : e)) });
  }

  private stop(): void {
    for (const cancel of this.script) cancel();
    this.script = [];
  }

  private operation(type: Operation["type"], stage: Operation["stage"] = "PREFLIGHT"): Operation {
    return { operationId: `op-${(++this.count).toString(16).padStart(18, "0")}`, type, stage, generation: this.snapshot.generation + 1, startedAt: new Date(this.clock.now()).toISOString(), result: "pending" };
  }

  /** A change that is over stays in the snapshot, as in the real service. */
  private over(operation: Operation, result: "ok" | "cancelled" = "ok"): Operation {
    return { ...operation, stage: result === "ok" ? "done" : "cancelled", result, finishedAt: new Date(this.clock.now()).toISOString() };
  }

  /** Stops the change itself. One that was leaving a working connection goes back to it. */
  private cancel(operationId: string): { operationId: string; operation: Operation } {
    const victim = this.snapshot.operation;
    if (victim?.operationId !== operationId) throw new AgentError(apiError("NOT_FOUND", false));
    if (victim.result !== "pending") throw new AgentError({ ...apiError("CONFLICT", false), safeParams: { reason: "ALREADY_OVER" } });
    const own = this.operation("cancel");
    const back = this.before;
    const operation = this.over(victim, "cancelled");
    const { generation } = own;
    this.push({ state: back ? "CONNECTING" : "DISCONNECTING", operation, generation, requestedProfileId: null, requestedExitId: null });
    this.play([
      () => {
        this.push({ ...(back ?? demoSnapshot()), operation, generation, streamId: this.snapshot.streamId, sequence: this.snapshot.sequence });
        this.emit("operation.progress", this.over(own), { operationId: own.operationId });
      },
    ]);
    return { operationId: own.operationId, operation: own };
  }

  /** Real agents take their own time. Here each step takes 350 ms. */
  private play(steps: (() => void)[]): void {
    this.stop();
    this.script = steps.map((step, i) => this.clock.after(350 * (i + 1), step));
  }

  /** What a profile does on the network of now. */
  private here({ autoConnect, lanAccess, preset, routingMode }: Profile): NonNullable<ChangePreview["here"]> {
    const trusted = autoConnect.trustedNetworkIds.includes(this.network);
    const notes = [autoConnect.onUntrustedWifi ? (trusted ? "HERE_TRUSTED" : "HERE_BY_ITSELF") : autoConnect.onLogin ? "HERE_WHEN_YOU_SIGN_IN" : "HERE_ONLY_BY_HAND"];
    if (routingMode !== "LOCAL_FILTER") notes.push(preset === "combined" ? "HERE_LAN_NEVER" : lanAccess && trusted ? "HERE_LAN_OPEN" : "HERE_LAN_CLOSED");
    return { notes, ...(preset === "combined" && !this.preferences.exitIpVerifierUrl ? { missing: ["exit-ip-verifier"] } : {}) };
  }

  /** While the administrator has a profile here, one that protects less is refused, with the field that is in the way. */
  private checkLimit(profile: Profile): void {
    const floor = this.profiles.find((p) => p.managed);
    if (!floor || profile.managed) return;
    const field =
      profile.routingMode === "LOCAL_FILTER" ? "routingMode"
      : floor.dnsPolicy === "local-filter" && profile.dnsPolicy !== "local-filter" ? "dnsPolicy"
      : floor.failureMode === "strict" && profile.failureMode !== "strict" ? "failureMode"
      : !floor.lanAccess && profile.lanAccess ? "lanAccess"
      : floor.blockWithoutExitIp && !profile.blockWithoutExitIp ? "blockWithoutExitIp"
      : null;
    if (field) throw new AgentError({ ...apiError("POLICY_MANAGED", false), safeParams: { field } });
  }

  private uses({ profileId }: Profile): boolean {
    return [this.snapshot.activeProfileId, this.snapshot.requestedProfileId].includes(profileId);
  }

  /** Everything that the service looks at before it stores or reviews a profile. */
  private checkProfile(profile: Profile): void {
    const refuse = (field: string, rule: string): AgentError => refusal("PROFILE_UNSUPPORTED", { field, rule, missing: [rule] });
    const wrong = contradiction(profile);
    if (wrong) throw refuse(...wrong);
    this.checkLimit(profile);
    const problem = exitProblem(profile, this.exits);
    if (problem === "not-allowed") throw refuse("preferredExitId", "PREFERRED_NOT_ALLOWED");
    if (problem) throw refusal("NOT_FOUND", { field: "allowedExitIds" });
  }

  /** The exit for a profile. One that was named is never replaced, and only one route takes any. */
  private pick(profile: Profile, asked: string | null): Exit | null {
    if (profile.routingMode !== "DIRECT") {
      if (asked !== null) throw refusal("INVALID_REQUEST", { reason: "ROUTE_HAS_NO_EXIT" });
      return null;
    }
    const lacks = (exit: Exit): string[] => mismatches(exit, profile, this.clock.now());
    const wanted = asked ?? profile.preferredExitId;
    if (wanted !== null) {
      const exit = this.exits.find((e) => e.exitId === wanted);
      if (!exit) throw refusal("NOT_FOUND");
      if (lacks(exit).length) throw refusal("NO_SAFE_EXIT", { missing: lacks(exit) });
      return exit;
    }
    const best = this.exits.filter((e) => !lacks(e).length).sort((a, b) => (a.rank ?? Infinity) - (b.rank ?? Infinity) || 0)[0];
    if (!best) throw refusal("NO_SAFE_EXIT", { missing: this.exits.length ? [...new Set(this.exits.flatMap(lacks))].sort() : ["no-exit"] });
    return best;
  }

  /** How the next attempts end. The service knows it only after it tried, so it ends the attempt and not the request. */
  attemptsEnd(reasonCode: string | null): void {
    this.ending = reasonCode;
  }
  private endOf(profile: Profile): string | null {
    if (this.ending) return this.ending;
    const gap = gapOf(profile, { data: { binding: this.binding, offer: null }, error: null, loading: false, at: null });
    return gap && (gap === "pending" ? "GATEWAY_PENDING" : gap === "ended" ? "GATEWAY_ENDED" : "NOT_FOUND");
  }

  /** An attempt that ends badly leaves the computer without a connection, and says why. */
  private failed(operation: Operation, reasonCode: string): void {
    this.stop();
    const over: Operation = { ...this.over(operation), stage: "failed", result: "error", reasonCode };
    this.push({ ...demoSnapshot(), operation: over, generation: operation.generation, streamId: this.snapshot.streamId, sequence: this.snapshot.sequence });
  }

  /** The exit in use has new details. They are tried, and without a word from the person the old ones come back. */
  private exchange(old: Exit): void {
    const changeId = `chg-${++this.count}`;
    const operation = this.operation("policy-apply", "TUNNELING");
    const { generation } = operation;
    const running = this.snapshot;
    [this.waiting, this.trial] = [changeId, old];
    this.push({ state: "CONNECTING", operation, generation });
    this.play([
      () => {
        this.push({ ...running, operation: this.over(operation), generation, sequence: this.snapshot.sequence, exitIp: { status: "not-configured", checkedAt: null } });
        this.emit("policy.pending", { changeId, expiresAt: new Date(this.clock.now() + 60_000).toISOString(), remainingSeconds: 60 });
        this.clock.after(60_000, () => this.waiting === changeId && this.giveBack(changeId, old));
      },
    ]);
  }

  private giveBack(changeId: string, old: Exit): ReturnType<DemoAgent["done"]> {
    this.waiting = this.trial = null;
    this.exits = this.exits.map((e) => (e.exitId === old.exitId ? old : e));
    this.emit("policy.settled", { changeId, outcome: "rolled-back" });
    this.emit("exits.changed", {});
    return this.done("policy-rollback");
  }

  private connect(profileId: string, exitId: string | null, type: "connect" | "switch"): { operationId: string; operation: Operation } {
    const profile = this.profiles.find((p) => p.profileId === profileId);
    if (!profile) throw refusal("NOT_FOUND");
    this.checkLimit(profile);
    if (profile.dnsPolicy === "local-filter" && this.filters.resolverId === null) throw refusal("PROFILE_UNSUPPORTED", { missing: ["dns-provider"] }, "resolver.setUpstream");
    if (needsIp(profile) && !this.preferences.exitIpVerifierUrl) throw refusal("PROFILE_UNSUPPORTED", { missing: ["exit-ip-verifier"] });
    const target = this.pick(profile, exitId);
    const atHome = viaGateway(profile);
    const broken = this.endOf(profile);
    const lacks = asksStrict(profile) ? (strictLacks(demoCapabilities(this.options.platform)) ?? []) : [];
    if (lacks.length) throw new AgentError({ ...apiError("PROFILE_UNSUPPORTED", false), safeParams: { missing: lacks } });
    const operation = this.operation(type);
    const requested = { requestedProfileId: profileId, requestedExitId: atHome ? null : (target?.exitId ?? null), desired: profile.routingMode === "LOCAL_FILTER" ? "LOCAL_FILTERS" : profile.routingMode } as const;
    const stage = (next: Operation["stage"], change: Partial<Snapshot>): (() => void) => () => this.push({ operation: { ...operation, stage: next }, ...change });
    const generation = operation.generation;
    this.before = ACTIVE_STATES.includes(this.snapshot.state) ? this.snapshot : null;
    if (profile.routingMode === "LOCAL_FILTER") {
      this.push({ ...requested, generation, state: "CHECKING", operation });
      this.play([() => this.push({ ...SCENES.LOCAL_FILTERS(), operation: this.over(operation), generation, streamId: this.snapshot.streamId, sequence: this.snapshot.sequence })]);
    } else {
      this.push({ ...requested, generation, state: "CONNECTING", operation, reasonCode: null });
      this.play([
        stage("GUARDED", { checks: { ...SCENES.CONNECTING().checks } }),
        stage("TUNNELING", {}),
        // How to reach the gateway is asked only now, so what is wrong with it ends the attempt and not the request.
        ...(broken ? [() => this.failed(operation, broken)] : []),
        stage("VERIFYING", { state: "CHECKING", checks: SCENES.CHECKING().checks }),
        () => {
          const home = profile.routingMode === "HOME_GATEWAY";
          const done = SCENES[home ? "HOME_ACTIVE" : "EXIT_ACTIVE"]();
          const from = (this.clock.now() - Date.parse(at(0))) / 1000;
          this.push({
            ...done,
            ...requested,
            operation: this.over(operation),
            generation,
            streamId: this.snapshot.streamId,
            sequence: this.snapshot.sequence,
            activeProfileId: profileId,
            activeExitId: atHome ? null : target!.exitId,
            exitIp: { status: target?.exitIpStatus === "verified" ? "verified" : target?.exitIpStatus === "observed" ? "observed" : "not-configured", checkedAt: at(from) },
            evidence: done.evidence.map((e) => (e.status === "pass" ? { ...e, checkedAt: at(from), expiresAt: at(from + 90) } : e)),
          });
        },
      ]);
    }
    return { operationId: operation.operationId, operation };
  }

  private resume(): { operationId: string; operation: Operation } {
    const { requestedProfileId, activeProfileId, requestedExitId, activeExitId } = this.snapshot;
    this.snapshot = { ...this.snapshot, pausedUntil: null };
    if (this.options.pauseEnd === "away") return this.closed(this.operation("resume"));
    return this.connect(requestedProfileId ?? activeProfileId ?? "prof-exit", requestedExitId ?? activeExitId, "connect");
  }

  /** Nobody answers after a pause. Traffic stops, and the service goes on trying. */
  private closed(operation: Operation): { operationId: string; operation: Operation } {
    const { generation } = operation;
    const { requestedProfileId, requestedExitId } = this.snapshot;
    this.push({ state: "CONNECTING", operation, generation, reasonCode: null });
    this.play([
      () => {
        const over: Operation = { ...this.over(operation), stage: "failed", result: "error", reasonCode: "TUNNEL_LOST" };
        this.push({ ...SCENES.lost(), activeProfileId: null, requestedProfileId, requestedExitId, operation: over, generation, streamId: this.snapshot.streamId, sequence: this.snapshot.sequence });
      },
    ]);
    return { operationId: operation.operationId, operation };
  }

  private rest(operation: Operation, change: Partial<Snapshot> = {}): { operationId: string; operation: Operation } {
    this.push({ state: "DISCONNECTING", operation, generation: operation.generation, requestedProfileId: null, requestedExitId: null });
    this.play([() => this.push({ ...demoSnapshot(), ...change, operation: this.over(operation), generation: operation.generation, streamId: this.snapshot.streamId, sequence: this.snapshot.sequence })]);
    return { operationId: operation.operationId, operation };
  }

  /** Says at once that the work has begun. The result comes as an event, as in the real service. */
  private update(channel: UpdateStatus["channel"], now: UpdateStatus["state"], then: Partial<UpdateStatus>): UpdateStatus {
    const put = (change: Partial<UpdateStatus>): UpdateStatus => {
      const next = { ...this.updates.find((u) => u.channel === channel)!, reasonCode: null, ...change };
      this.updates = this.updates.map((u) => (u.channel === channel ? next : u));
      return next;
    };
    this.clock.after(700, () => this.emit("updates.changed", put(then)));
    return put({ state: now });
  }

  private done(type: Operation["type"]): { operationId: string; operation: Operation } {
    const operation: Operation = { ...this.operation(type), stage: "done", result: "ok" };
    return { operationId: operation.operationId, operation };
  }

  private summary(window: MetricSummary["window"]): MetricSummary {
    const step = window === "session" ? 5 : window === "24h" ? 300 : 3600;
    const online = this.snapshot.state === "EXIT_ACTIVE";
    const has = window === "session" ? online : this.stored;
    const reasonCode = has ? null : window === "session" ? "NO_SESSION" : "HISTORY_OFF";
    const count = window === "session" ? 72 : window === "24h" ? 288 : 168;
    const series = (direction: "rx" | "tx", size: number): MetricSummary["series"][number] => {
      const points = Array.from({ length: count }, (_, i) => ({
        at: at((i - count) * step),
        // Holes, as they happen in life: a pause, and a counter that started again.
        value: (i > 27 && i < 33) || i === 52 ? null : Math.round(size * step * (0.55 + 0.45 * Math.sin(i / 6 + size)) * (i % 17 > 12 ? 1.8 : 1)),
      }));
      return { name: "vpn_transfer_bytes_total", unit: "bytes", labels: { direction, leg: "exit" }, points: has ? points : [], sampleCount: has ? count - 6 : 0, available: has, reasonCode };
    };
    return {
      window,
      resolutionSeconds: step,
      historyEnabled: this.preferences.historyEnabled,
      sessionStartedAt: online ? at(-72 * 5) : null,
      lastSampleAt: has ? at(-step) : null,
      series: [series("rx", 820_000), series("tx", 120_000), { name: "vpn_dns_queries_total", unit: "count", labels: {}, points: [], sampleCount: 0, available: has, reasonCode }],
      latency: has ? { p50Ms: 42, p95Ms: 71, sampleCount: 64, enough: true } : { p50Ms: null, p95Ms: null, sampleCount: 3, enough: false },
      dns: has ? { queries: 1840, blocked: 212, blockedRatio: 212 / 1840, available: true } : { queries: null, blocked: null, blockedRatio: null, available: false },
      events: online
        ? [
            { at: at(-360), code: "CONNECTED", params: { seconds: 2.4 } },
            { at: at(-220), code: "PROTECTION_LIMITED", params: { reasonCode: "VERIFIER_UNREACHABLE" } },
            { at: at(-195), code: "PROTECTION_RESTORED", params: {} },
            { at: at(-90), code: "PROTECTION_UNCONFIRMED", params: { reasonCode: "GUARD_TAMPERED" } },
            { at: at(-89), code: "PROTECTION_RESTORED", params: {} },
          ]
        : [],
    };
  }

  private readonly handlers: Handlers = {
    "core.snapshot": () => {
      queueMicrotask(() => this.tellLink());
      this.unheard = false;
      if (this.options.scene === "last-known") return this.snapshot;
      if (this.link !== "ready") throw this.noLink();
      return this.snapshot;
    },
    "capabilities.get": () => demoCapabilities(this.options.platform, this.options.resolver),
    "profiles.list": () => ({ items: this.profiles, nextCursor: null }),
    "exits.list": ({ cursor }) => {
      // Pages, as the agent sends them, so that paging is always exercised.
      const from = cursor ? Number(cursor) : 0;
      const next = from + 200;
      return { items: this.exits.slice(from, next), nextCursor: next < this.exits.length ? String(next) : null };
    },
    "favorites.set": ({ exitId, favorite }) => {
      if (!this.exits.some((e) => e.exitId === exitId)) throw refusal("NOT_FOUND");
      this.exits = this.exits.map((e) => (e.exitId === exitId ? { ...e, favorite } : e));
      return { revision: 20 };
    },
    "preferences.patch": (patch) => {
      const refuse = (field: string): AgentError => new AgentError({ ...apiError("INVALID_REQUEST", false), safeParams: { field } });
      if (patch.localModelUrl && !/^http:\/\/(127(\.\d{1,3}){3}|\[::1\])(:[1-9]\d{0,4})?\/?$/.test(patch.localModelUrl)) throw refuse("localModelUrl");
      if (patch.localModelName && !/^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,99}$/.test(patch.localModelName)) throw refuse("localModelName");
      const { speedServer } = patch;
      if (speedServer && (speedServer.kind === "cloudflare" ? speedServer.url !== SERVERS.cloudflare!.url : !/^https:\/\/[^/?#@\s]+\/[^?#\s]*$/.test(speedServer.url))) throw refuse("speedServer");
      return (this.preferences = { ...this.preferences, ...patch });
    },
    "advice.ask": (request) => {
      const profile = request.profileId ? this.profiles.find((p) => p.profileId === request.profileId) : null;
      if (profile === undefined) throw new AgentError(apiError("NOT_FOUND", false));
      if (request.topic === "exits" && profile && !takesExit(profile)) throw refusal("INVALID_REQUEST", { reason: "ROUTE_HAS_NO_EXIT" });
      if (this.thinking) throw new AgentError(apiError("BUSY"));
      const { rules, exitIds } = rulesOf(request, this.snapshot, this.exits, profile, this.clock.now());
      const adviceId = `advice-${++this.count}`;
      const model = this.preferences.localModelUrl && this.preferences.localModelName;
      const waiting = Boolean(model) && !(request.topic === "exits" && !exitIds.length);
      if (waiting) this.think(adviceId, model!, request);
      return { adviceId, rules, exitIds, waiting, reasonCode: waiting ? null : model ? "NO_SAFE_EXIT" : "MODEL_OFF" };
    },
    "networks.list": () => ({ items: [{ networkId: "net-1", label: "Γραφείο", kind: "wifi", current: this.network === "net-1" }, { networkId: "net-2", label: null, kind: "wifi", current: this.network === "net-2" }] }),
    "profiles.save": ({ profile }) => {
      const old = this.profiles.find((p) => p.profileId === profile.profileId);
      if (old?.managed) throw refusal("POLICY_MANAGED");
      this.checkProfile(profile);
      if (old && old.revision !== profile.revision) throw refusal("STALE_REVISION", { revision: old.revision });
      if (old && this.uses(old) && protects(old) !== protects(profile)) throw refusal("CONFLICT", { reason: "PROFILE_IN_USE" }, "policy.preview");
      const saved = { ...profile, revision: profile.revision + 1 };
      this.profiles = old ? this.profiles.map((p) => (p === old ? saved : p)) : [...this.profiles, saved];
      this.emit("profiles.changed", {});
      return saved;
    },
    "profiles.clone": ({ profileId, displayName }) => {
      const old = this.profiles.find((p) => p.profileId === profileId);
      if (!old) throw refusal("NOT_FOUND");
      // Two profiles that start by themselves would compete with each other.
      const autoConnect = { ...old.autoConnect, onLogin: false, onUntrustedWifi: false };
      const copy = { ...old, profileId: `prof-${++this.count}`, displayName, revision: 1, managed: false, autoConnect };
      this.checkLimit(copy);
      this.profiles = [...this.profiles, copy];
      return copy;
    },
    "profiles.remove": ({ profileId }) => {
      const old = this.profiles.find((p) => p.profileId === profileId);
      if (!old) throw refusal("NOT_FOUND");
      if (old.managed) throw refusal("POLICY_MANAGED");
      if (this.uses(old)) throw refusal("CONFLICT", { reason: "PROFILE_IN_USE" });
      this.profiles = this.profiles.filter((p) => p !== old);
      return { revision: 20 };
    },
    "filters.list": () => this.filters,
    "filters.setCategory": ({ category, enabled }) => {
      if (enabled && !["bundled", "downloaded"].includes(this.filters.categories.find((c) => c.category === category)?.listState ?? "")) throw refusal("CONFLICT", { reason: "LIST_NEEDED" }, "filters.update");
      this.filters = { ...this.filters, categories: this.filters.categories.map((c) => (c.category === category ? { ...c, enabled } : c)) };
      return this.filters.categories.find((c) => c.category === category)!;
    },
    "resolver.setUpstream": ({ resolverId }) => {
      if (!this.filters.providers.some((p) => p.resolverId === resolverId)) throw refusal("NOT_FOUND");
      this.filters = { ...this.filters, resolverId };
      this.emit("filters.changed", {});
      return { revision: 20 };
    },
    "filters.update": ({ category }) => {
      this.filters = { ...this.filters, categories: this.filters.categories.map((c) => (c.category === category ? { ...c, listState: "downloaded", version: "2026.12.29", ruleCount: 130_412, lastGoodFetch: at(0), source: "StevenBlack hosts", license: "MIT", reasonCode: null } : c)) };
      return this.done("filter-update");
    },
    "exceptions.list": () => ({ items: this.exceptions }),
    "exceptions.add": ({ domain, includeSubdomains, categories, minutes }) => {
      const now = this.clock.now();
      const item = { id: `ex-${++this.count}`, domain, includeSubdomains, categories, createdAt: new Date(now).toISOString(), expiresAt: new Date(now + minutes * 60_000).toISOString() };
      this.exceptions = [...this.exceptions, item];
      this.watchEnds();
      return item;
    },
    "exceptions.remove": ({ id }) => {
      this.exceptions = this.exceptions.filter((e) => e.id !== id);
      return { revision: 20 };
    },
    "personalRules.list": () => ({ items: this.personal }),
    "personalRules.add": ({ domain, includeSubdomains }) => {
      if (this.personal.some((rule) => rule.domain === domain)) throw refusal("CONFLICT", { reason: "ALREADY_THERE" });
      const item = { id: `pr-${++this.count}`, domain, includeSubdomains, createdAt: new Date(this.clock.now()).toISOString() };
      this.personal = [...this.personal, item];
      return item;
    },
    "personalRules.remove": ({ id }) => {
      this.personal = this.personal.filter((e) => e.id !== id);
      return { revision: 20 };
    },
    "dns.explain": ({ name }) => {
      const exception = this.exceptions.find((e) => name === e.domain || (e.includeSubdomains && name.endsWith(`.${e.domain}`)));
      const own = this.personal.find((e) => name === e.domain || (e.includeSubdomains && name.endsWith(`.${e.domain}`)));
      const listed = !own && /^(ads?|track)/.test(name);
      const blocked = !exception && (own !== undefined || listed);
      const rule = own ? (name === own.domain ? name : `*.${own.domain}`) : name;
      const list = blocked && listed;
      return { name, decision: blocked ? "blocked" : "allowed", category: blocked ? (own ? "personal" : "ads") : null, matchedRule: blocked ? rule : null, listSource: list ? "Cave VPN baseline" : null, listVersion: list ? "2026.12.28" : null, exceptionId: exception?.id ?? null, policyRevision: 19, resolver: "local", reasonCodes: [] };
    },
    "gateway.inspect": ({ invite }) => ({ binding: this.binding, next: this.nextKey, offer: invite ? { gatewayId: "gw-1", label: "Σπίτι", gatewayFingerprint: PRINT, expiresAt: at(900) } : null }),
    "gateway.enroll": ({ label, invite }) => {
      if (this.binding?.status === "active") {
        if (!invite.startsWith("cavevpn-invite:") || invite.length < 100) throw refusal("CONFLICT", { reason: "GATEWAY_JOINED" }); // none of this gateway
        this.approved = false;
        return (this.nextKey = { ...this.binding, label, status: "pending", devicePublicKey: KEY_NEXT, deviceFingerprint: PRINT_NEXT, expiresAt: at(300) });
      }
      return this.join({ gatewayId: "gw-1", label, status: "pending", gatewayFingerprint: PRINT, devicePublicKey: KEY_DEVICE, deviceFingerprint: PRINT_DEVICE, peerAddresses: [], expiresAt: at(300), group: "Οικογένεια" });
    },
    "gateway.confirm": () => {
      if (!this.binding) throw refusal("NOT_FOUND");
      if (this.nextKey) {
        if (this.snapshot.desired === "HOME_GATEWAY" || this.snapshot.desired === "GATEWAY_EXIT") throw refusal("CONFLICT", { reason: "GATEWAY_IN_USE" });
        const { deviceFingerprint, devicePublicKey } = this.nextKey;
        if (this.gateway.arrived(deviceFingerprint) || this.approved) {
          this.nextKey = null;
          return this.join({ ...this.binding, deviceFingerprint, devicePublicKey });
        }
      }
      if (this.approved) return this.join({ ...this.binding, status: "active", expiresAt: at(30 * 86_400) });
      // A gateway says nothing to a key that it does not know. By the next try the owner has approved it.
      this.approved = true;
      throw new AgentError({ ...apiError("TIMEOUT"), safeParams: { reason: "GATEWAY_SILENT" }, retryable: true });
    },
    "gateway.leave": () => {
      if (!this.binding) throw refusal("NOT_FOUND");
      const running = this.profiles.find((p) => p.profileId === this.snapshot.activeProfileId);
      if (running && viaGateway(running)) throw refusal("CONFLICT", { reason: "GATEWAY_IN_USE" });
      this.join(null);
      return { revision: 20 };
    },
    "gatewayAdmin.open": () => ({ sessionId: "adm-1", expiresAt: at(1800) }),
    "gatewayAdmin.close": () => ({}),
    "gatewayAdmin.read": async ({ sessionId, path, query }) => {
      const { status, body } = path === "/v1/events/next" ? await this.gateway.news(query?.["after"]) : this.gateway.answer({ sessionId, method: "GET", path, ...(query ? { body: query } : {}) });
      return { status, body: body as Record<string, unknown> };
    },
    "gatewayAdmin.request": (request) => {
      if (request.method !== "GET" && !request.idempotencyKey) throw new AgentError({ ...apiError("INVALID_REQUEST"), safeParams: { reason: "WISH_KEY_MISSING" } });
      const { status, body } = this.gateway.answer(request);
      if (status === 200 && request.path === `/v1/devices/${OWN_DEVICE}/revoke`) {
        this.binding = { ...this.binding!, status: "revoked" };
        this.emit("exits.changed", {});
      }
      // As the agent does: the window never gets to see the request token.
      return { status, body: Object.fromEntries(Object.entries(body).filter(([name]) => name !== "csrfToken")) };
    },
    "updates.check": ({ channel }) => this.update(channel, "checking", { state: "available", availableVersion: "0.2.0", lastCheckedAt: at(0), sourceUrl: "https://example.org/cavevpn/stable" }),
    "updates.verify": ({ channel }) => this.update(channel, "verifying", { state: "ready", signatureOk: true }),
    "updates.install": ({ channel, allowDisconnect }) => {
      const update = this.updates.find((u) => u.channel === channel)!;
      if (update.requiresDisconnect && !allowDisconnect && this.snapshot.state !== "OFF") throw new AgentError({ ...apiError("BUSY"), safeParams: { reason: "ACTIVE_CONNECTION" }, nextAction: "choose-time" });
      this.update(channel, "installing", { state: "idle", currentVersion: update.availableVersion ?? update.currentVersion, availableVersion: null, signatureOk: null });
      return this.done("update-install");
    },
    "exits.deviceKey": () => ({ handle: "key-demo", publicKey: KEY_DEVICE, fingerprint: PRINT_DEVICE, expiresAt: at(900) }),
    "exits.save": ({ handle, label, locationId, locationKind, costNote, addressKind, replaceExitId }) => {
      const old = this.exits.find((e) => e.exitId === replaceExitId);
      if (replaceExitId && !old) throw new AgentError(apiError("NOT_FOUND", false));
      const { activeExitId, requestedExitId, state, operation } = this.snapshot;
      const inUse = old !== undefined && handle !== undefined && [activeExitId, requestedExitId].includes(old.exitId);
      if (inUse && (activeExitId !== old.exitId || !ACTIVE_STATES.includes(state) || isBroken(this.snapshot) || operation?.result === "pending")) throw refusal("CONFLICT", { reason: "EXIT_IN_USE" });
      if ((inUse && this.waiting) || (old && this.trial?.exitId === old.exitId)) throw refusal("CONFLICT", { reason: "WAITS_FOR_CONFIRMATION" });
      const others = new Set(this.exits.filter((e) => e !== old).map((e) => e.label));
      const wanted = label;
      for (let n = 2; others.has(label); n++) label = `${wanted} (${n})`;
      // Nothing is known yet about a server that has just been named.
      const unknown = { rank: null, rankReason: null, rttMs: null, lastCheckedAt: null, health: "unknown", exitIpStatus: "not-configured", families: ["ipv4"] } satisfies Partial<Exit>;
      const saved: Exit = { ...(old ?? { ...demoExits()[0]!, exitId: `exit-${++this.count}`, favorite: false, usedByProfileIds: [] }), ...(old && !handle ? {} : unknown), label, locationId, locationKind, costNote: costNote ?? null, addressKind: addressKind ?? null };
      this.exits = [...this.exits.filter((e) => e.exitId !== saved.exitId), saved];
      if (inUse) this.exchange(old);
      return saved;
    },
    "exits.confirmIp": ({ exitId }) => {
      if (!this.exits.some((e) => e.exitId === exitId)) throw refusal("NOT_FOUND");
      if (this.snapshot.activeExitId !== exitId) throw refusal("CONFLICT", { reason: "NO_ADDRESS_SEEN" }, "health.run");
      this.exits = this.exits.map((e) => (e.exitId === exitId ? { ...e, exitIpStatus: "verified" } : e));
      this.push({ exitIp: { status: "verified", checkedAt: at(0) } });
      return this.exits.find((e) => e.exitId === exitId)!;
    },
    "exits.measure": () => {
      if (!this.exits.some((e) => e.enabled)) throw refusal("CONFLICT", { reason: "NOTHING_TO_MEASURE" });
      this.exits = this.exits.map((e, i) => (e.enabled ? { ...e, rttMs: 20 + ((i * 37) % 180), health: "up", lastCheckedAt: at(0) } : e));
      this.emit("exits.changed", {});
      return this.done("exit-measure");
    },
    "exits.remove": ({ exitId, dryRun }) => {
      if (!this.exits.some((e) => e.exitId === exitId)) throw new AgentError(apiError("NOT_FOUND", false));
      if (!dryRun && [this.snapshot.activeExitId, this.snapshot.requestedExitId].includes(exitId)) throw refusal("CONFLICT", { reason: "EXIT_IN_USE" });
      const affectedProfileIds = this.profiles.filter((p) => p.preferredExitId === exitId || p.allowedExitIds.includes(exitId)).map((p) => p.profileId);
      if (!dryRun) {
        this.exits = this.exits.filter((e) => e.exitId !== exitId);
        this.profiles = this.profiles.map((p) => (p.preferredExitId === exitId ? { ...p, preferredExitId: null } : p));
      }
      return { removed: !dryRun, affectedProfileIds };
    },
    "connection.connect": ({ profileId, exitId }) => this.connect(profileId, exitId ?? null, "connect"),
    "connection.switch": ({ exitId, profileId }) => {
      const running = this.snapshot.activeProfileId ?? this.snapshot.requestedProfileId;
      if (!running) throw refusal("CONFLICT", { reason: "NOT_CONNECTED" });
      return this.connect(profileId ?? running, exitId, "switch");
    },
    "connection.cancel": ({ operationId }) => this.cancel(operationId),
    "connection.disconnect": () => this.rest(this.operation("disconnect", "DISCONNECTING")),
    "connection.pause": ({ minutes }) => {
      if (!this.snapshot.activeProfileId) throw refusal("CONFLICT", { reason: "NOT_CONNECTED" });
      if ([...MOVING_STATES, "BLOCKED"].includes(this.snapshot.state) || isBroken(this.snapshot)) throw new AgentError(apiError("BUSY"));
      const profile = this.profiles.find((p) => p.profileId === this.snapshot.activeProfileId);
      if (profile && cannotPause(profile)) throw refusal("CONFLICT", { reason: "STRICT_CANNOT_PAUSE" });
      this.stop();
      const { activeProfileId, activeExitId } = this.snapshot;
      const pausedUntil = new Date(this.clock.now() + minutes * 60_000).toISOString();
      // Nothing carries the traffic now. What comes back afterwards is what was asked for.
      this.push({ state: "PAUSED", operation: null, pausedUntil, activeProfileId: null, activeExitId: null, requestedProfileId: activeProfileId, requestedExitId: activeExitId });
      // The service ends a pause by itself, whether a window is open or not.
      this.clock.after(minutes * 60_000, () => {
        if (this.snapshot.state === "PAUSED" && this.snapshot.pausedUntil === pausedUntil) this.resume();
      });
      return this.done("pause");
    },
    "connection.resume": () => {
      if (this.snapshot.state !== "PAUSED") throw refusal("CONFLICT", { reason: "NOT_PAUSED" });
      return this.resume();
    },
    "policy.preview": ({ kind, profile, rule, removeRuleId, resolverId }) => {
      const changeId = `chg-${++this.count}`;
      const lines: ResponseOf<"policy.preview">["lines"] = [];
      const warnings: string[] = [];
      let here: ChangePreview["here"];
      if (profile) {
        here = this.here(profile);
        this.checkProfile(profile);
        const old = this.profiles.find((p) => p.profileId === profile.profileId)!;
        const label = (id: string | null): string => this.exits.find((e) => e.exitId === id)?.label ?? "";
        const say = (p: typeof profile): [string, string][] => [
          ["displayName", p.displayName],
          ["routingMode", p.routingMode],
          ["dnsPolicy", p.dnsPolicy],
          ["failureMode", p.failureMode],
          ["preferredExitId", label(p.preferredExitId)],
          ["allowedExitIds", p.allowedExitIds.map(label).join(", ")],
          ["lanAccess", onOff(p.lanAccess)],
          ["preset", p.preset],
          ["blockWithoutExitIp", onOff(p.blockWithoutExitIp === true)],
          ["autoConnect.onLogin", onOff(p.autoConnect.onLogin)],
          ["autoConnect.onUntrustedWifi", onOff(p.autoConnect.onUntrustedWifi)],
          ["autoConnect.trustedNetworkIds", String(p.autoConnect.trustedNetworkIds.length)],
          ["autoConnect.onlyOnAcPower", onOff(p.autoConnect.onlyOnAcPower)],
        ];
        // The networks are only counted, and one can take the place of another.
        const gained = (from: typeof profile, to: typeof profile): boolean => to.autoConnect.trustedNetworkIds.some((id) => !from.autoConnect.trustedNetworkIds.includes(id));
        const trusts = gained(old, profile);
        const networks = "autoConnect.trustedNetworkIds";
        const before = new Map(say(old));
        for (const [path, after] of say(profile)) {
          if (path === networks ? trusts || gained(profile, old) : before.get(path) !== after) lines.push({ path, before: before.get(path)!, after, risk: (path === "lanAccess" && profile.lanAccess) || (path === "failureMode" && profile.failureMode === "manual") || (path === networks && trusts) ? "reduces-protection" : "none" });
        }
        if (this.snapshot.state === "PAUSED") warnings.push("AFTER_THE_PAUSE");
        this.changes.set(changeId, () => (this.profiles = this.profiles.map((p) => (p.profileId === profile.profileId ? { ...profile, revision: profile.revision + 1 } : p))));
      } else if (rule) {
        const service = rule.service === "custom-port" ? `${rule.protocol ?? "tcp"}/${rule.port ?? 0}` : rule.service;
        lines.push({ path: "rules", before: "", after: `${rule.destination} ${service}`, risk: "reduces-protection" });
        warnings.push("ONLY_ON_THIS_NETWORK", ...(rule.minutes ? [] : ["RULE_HAS_NO_END"]));
        this.changes.set(changeId, () => (this.rules = [...this.rules, { ruleId: changeId, source: rule.source, destination: rule.destination, service, action: rule.action, expiresAt: rule.minutes ? new Date(this.clock.now() + rule.minutes * 60_000).toISOString() : null, reason: rule.reason, builtin: false, networkId: "net-1", inactiveReason: null }]));
      } else if (removeRuleId) {
        const old = this.rules.find((r) => r.ruleId === removeRuleId);
        lines.push({ path: "rules", before: old ? `${old.destination} ${old.service}` : "", after: "", risk: "none" });
        this.changes.set(changeId, () => (this.rules = this.rules.filter((r) => r.ruleId !== removeRuleId)));
      } else if (resolverId) {
        const name = (id: string | null): string => this.filters.providers.find((r) => r.resolverId === id)?.name ?? "";
        lines.push({ path: "resolver", before: name(this.filters.resolverId), after: name(resolverId), risk: "none" });
        this.changes.set(changeId, () => (this.filters = { ...this.filters, resolverId }));
      }
      return { changeId, kind, draftHash: "demo", baseRevision: 19, lines, warnings, ...(here ? { here } : {}), affectedDevices: 1, expiresAt: new Date(this.clock.now() + 300_000).toISOString(), needsConfirmation: kind !== "resolver" };
    },
    "policy.apply": ({ changeId }) => {
      const change = this.changes.get(changeId);
      if (!change) throw refusal("NOT_FOUND", { reason: "PREVIEW_EXPIRED" });
      this.changes.delete(changeId);
      change();
      this.waiting = changeId;
      this.watchEnds();
      this.emit("policy.pending", { changeId, expiresAt: new Date(this.clock.now() + 60_000).toISOString(), remainingSeconds: 60 });
      this.emit("profiles.changed", {});
      this.emit("filters.changed", {});
      return this.done("policy-apply");
    },
    "policy.confirm": ({ changeId }) => {
      if ((this.waiting ?? this.snapshot.pendingConfirmation?.changeId) !== changeId) throw refusal("NOT_FOUND", { reason: "NOTHING_TO_CONFIRM" });
      this.waiting = this.trial = null;
      this.emit("policy.settled", { changeId, outcome: "confirmed" });
      return { revision: 20 };
    },
    "policy.rollback": ({ changeId }) => {
      if (this.trial) return this.giveBack(changeId, this.trial);
      this.emit("policy.settled", { changeId, outcome: "rolled-back" });
      return this.done("policy-rollback");
    },
    "health.run": ({ checks, revealExitIp }) => ({
      snapshot: this.snapshot,
      exitIpV4: revealExitIp ? "203.0.113.24" : null,
      exitIpV6: revealExitIp ? "2001:db8::24" : null,
      ...(checks.includes("pathSize") ? { pathSize: this.sizes.length > 1 ? this.sizes.shift()! : this.sizes[0]! } : {}),
    }),
    "metrics.summary": ({ window }) => this.summary(window),
    "speed.run": () => this.speed.run(),
    "speed.cancel": () => {
      this.speed.cancel();
      return {};
    },
    "speed.results": () => this.speed.read(),
    "audit.list": ({ cursor, limit }) => {
      const from = Number(cursor ?? 0);
      const to = from + (limit ?? 100);
      return { items: this.actions.slice(from, to), nextCursor: to < this.actions.length ? String(to) : null };
    },
    // Deleting and storing are two separate things, as in the product.
    "history.clear": ({ scope }) => {
      if (scope !== "metrics") this.actions = [];
      if (scope !== "audit") {
        this.stored = false;
        this.speed.clear();
      }
      return { cleared: scope === "all" ? ["metrics", "audit"] : [scope] };
    },
    "diagnostics.preview": () => ({ previewId: "diag-1", expiresAt: at(900), fields: [{ name: "system", value: "lab" }, { name: "state", value: this.snapshot.state }], excluded: ["ip-addresses", "domains", "keys", "network-names", "file-paths", "server-names", "locations"], byteSize: 412 }),
    "recovery.inspect": () =>
      this.options.recovery
        ? {
            needed: true,
            pendingOperations: [{ ...this.operation("connect", "TUNNELING"), startedAt: at(-900) }],
            ownedResources: [
              { id: "nft-table-inet-cavevpn", kind: "firewall", state: "owned", recommendedAction: "restore" },
              { id: "resolver-link-wlan0", kind: "dns", state: "changed-by-other", recommendedAction: "ask" },
            ],
            conflicts: ["RESTORE_CONFLICT"],
            guardActive: true,
          }
        : { needed: false, pendingOperations: [], ownedResources: [], conflicts: [], guardActive: this.snapshot.checks.block === "pass" },
    "recovery.restore": () => {
      this.options.recovery = false;
      return this.done("recovery-restore");
    },
    "service.status": () => ({ service: { ...demoService(this.options.resolver), storage: this.options.storage }, preferences: this.preferences, updates: this.updates, rules: this.rules }),
  };
}
