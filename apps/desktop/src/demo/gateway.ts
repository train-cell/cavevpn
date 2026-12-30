import type { RequestOf } from "@cavevpn/contracts";
import type * as Api from "../state/gateway.gen";
import type { DemoClock } from "./clock";
import { at, demoBinding } from "./data";

type Request = RequestOf<"gatewayAdmin.request">;
export interface Answer {
  status: number;
  body: object;
}

/** The word that the demo gateway takes as its password. It opens nothing real. */
const WORD = "demo";
/** This computer, as the gateway knows it. */
export const OWN_DEVICE = "dev-laptop";
const FRESH_MS = 5 * 60_000;
const NEWS_MS = 1500;
const TRIAL_MS = 60_000;
const PRINT = demoBinding("active").gatewayFingerprint;
/** What the gateway asks the password for when five minutes have passed. */
const CRITICAL = /^(POST \/v1\/(enrollments|devices\/[^/]+\/(revoke|rotate-key)|groups\/[^/]+\/reopen)|DELETE \/v1\/audit|PUT \/v1\/settings)$/;

/** What a change would do, and to which devices. */
interface Plan {
  lines: Api.Line[];
  warnings: string[];
  touches: (d: Api.Device) => boolean;
  apply: () => unknown;
}

const device = (d: Pick<Api.Device, "id" | "name" | "groupId" | "status" | "code"> & Partial<Api.Device>): Api.Device => ({
  addresses: ["10.83.100.33"],
  createdAt: at(-9e5),
  expiresAt: null,
  endedAt: null,
  accessEndsAt: null,
  connected: false,
  lastHandshake: null,
  receivedBytes: 0,
  sentBytes: 0,
  inForce: true,
  ...d,
});

/** Plays the gateway: the same names, the same order of joining, the same refusals. */
export class DemoGateway {
  /** What the next change answers instead, once. */
  refuseNext: { status: number; reasonCode: Api.Problem["reasonCode"]; detail: string } | null = null;
  private passwordUntil = 0;
  private readonly answered = new Map<string, { same: string; answer: Answer }>();
  private readonly events: Api.Audit["events"] = [];
  private readonly notices: Api.Notice[] = [];
  private readonly listeners = new Set<() => void>();
  private devices: Api.Device[];
  private groups = GROUPS;
  private profiles = PROFILES;
  private rules: Api.Rule[] = [{ id: "ru-1", groupId: "family", destination: "192.168.1.40", service: { protocol: "tcp", port: 631 }, reason: "Εκτυπωτής", expiresAt: at(86_400) }];
  private exceptions: Api.Exception[] = [{ id: "ex-1", domain: "shop.example.com", category: "phishing", expiresAt: at(3600) }];
  private blocked = ["casino.example.com"];
  private resolver = "quad9-secured";
  private verifier = "";
  private settings: Api.Settings = { label: "Σπίτι", auditEnabled: true, historyEnabled: true, historyKept: true };
  private revision = 7;
  private made = 0;
  private draft: { change: Api.Change; until: number; apply: () => unknown } | null = null;

  constructor(
    private readonly clock: DemoClock,
    ownCode: string,
  ) {
    const online = { connected: true, lastHandshake: at(-20), receivedBytes: 48_120_331, sentBytes: 9_004_120 };
    this.devices = [
      device({ id: OWN_DEVICE, name: "Φορητός", groupId: "family", status: "active", code: ownCode, expiresAt: at(26e5), ...online }),
      device({ id: "dev-phone", name: "Κινητό", groupId: "family", status: "invited", code: "", createdAt: at(-60), expiresAt: at(240) }),
      device({ id: "dev-tv", name: "Τηλεόραση", groupId: "guests", status: "pending", code: "11C0-90AA-5B1E-7F02-88D3-C4A9", createdAt: at(-200), expiresAt: at(180) }),
      device({ id: "dev-tablet", name: "Παλιό tablet", groupId: "guests", status: "revoked", code: "77E1-02CD-93BA-41F0-6D5E-8B27", createdAt: at(-9e6), endedAt: at(-86_400), connected: null }),
    ];
    this.record("device.revoked", at(-86_400));
    this.record("device.invited", at(-60));
    this.tell("reset");
  }

  /** As the real one: a change needs a key, a success is remembered, and a refusal frees the key for another try. */
  answer(request: Request): Answer {
    const { method, path, body, idempotencyKey: key } = request;
    if (method === "GET" || path.startsWith("/v1/session")) return this.handle(request);
    if (CRITICAL.test(`${method} ${path}`) && this.clock.now() >= this.passwordUntil) return refused(403, "PERMISSION_DENIED", "password-again");
    if (!key || !/^[A-Za-z0-9_-]{8,64}$/.test(key)) return refused(422, "INVALID_REQUEST", "idempotency-key");
    const same = JSON.stringify([method, path, body ?? null]);
    const before = this.answered.get(key);
    if (before) return before.same === same ? before.answer : refused(409, "CONFLICT", "idempotency-key");
    const answer = this.handle(request);
    if (answer.status < 300) this.answered.set(key, { same, answer });
    return answer;
  }

  /** What happened after `after`. As the service of the app: nothing new is an answer as well, a moment later. */
  async news(after: unknown): Promise<Answer> {
    const from = after ? this.notices.findIndex((n) => n.id === after) + 1 : this.notices.length;
    if (after && from === this.notices.length) {
      await new Promise<void>((done) => {
        const wake = (): void => {
          this.listeners.delete(wake);
          stop();
          done();
        };
        const stop = this.clock.after(NEWS_MS, wake);
        this.listeners.add(wake);
      });
    }
    return done({ events: this.notices.slice(from), last: this.notices.at(-1)!.id } satisfies Api.Notices);
  }

  private tell(topic: Api.Notice["topic"]): void {
    this.notices.push({ id: `ev-${this.notices.length}`, topic, at: this.time() });
    for (const wake of [...this.listeners]) wake();
  }

  private time(after = 0): string {
    return new Date(this.clock.now() + after).toISOString();
  }

  private handle({ method, path, body }: Request): Answer {
    const read = method === "GET" ? this.read(path) : null;
    if (read) return done(read);
    switch (`${method} ${path}`) {
      case "POST /v1/session":
      case "POST /v1/session/password":
        if (body?.["password"] !== WORD) return refused(403, "PERMISSION_DENIED", "password");
        this.passwordUntil = this.clock.now() + FRESH_MS;
        if (path === "/v1/session") this.record("session.started", this.time());
        return done({ ...this.session(), csrfToken: "example" } satisfies Api.SignedIn, 201);
      case "DELETE /v1/session":
      case "PUT /v1/session/password":
        return done({} satisfies Api.Empty);
      case "PUT /v1/settings":
        this.settings = { ...this.settings, ...(body as Api.NewSettings) };
        this.record("settings.changed", this.time());
        this.tell("settings");
        return done(this.settings);
      case "DELETE /v1/audit":
        this.events.length = 0;
        this.record("audit.deleted", this.time());
        return done({} satisfies Api.Empty);
      case "DELETE /v1/metrics/history":
        this.settings = { ...this.settings, historyKept: this.settings.historyEnabled };
        this.record("history.deleted", this.time());
        this.tell("settings");
        return done({} satisfies Api.Empty);
      case "POST /v1/enrollments":
        return this.invite(body as unknown as Api.NewDevice);
      case "POST /v1/changes/preview":
        return this.preview(body as unknown as Api.ChangeRequest);
      case "POST /v1/filters/explain":
        return this.explain(body as unknown as Api.Question);
    }
    const [, kind, id, verb] = /^\/v1\/(devices|enrollments|changes|groups|profiles)\/([^/]+)(?:\/([a-z-]+))?$/.exec(path) ?? [];
    if (kind === "changes") return this.change(id!, method === "GET" ? "read" : verb);
    if (kind === "groups" && method === "PUT") {
      this.groups = this.groups.map((g) => (g.id === id ? { ...g, name: String(body?.["name"]) } : g));
      this.tell("policy");
      return done(this.counted().find((g) => g.id === id)!);
    }
    if (kind === "profiles" && verb === "check") return done(this.profiles.find((p) => p.id === id)!);
    if (kind !== "devices" && kind !== "enrollments") return refused(404, "NOT_FOUND", "route");
    const target = this.devices.find((d) => d.id === id);
    if (!target) return refused(404, "NOT_FOUND", kind === "devices" ? "device" : "enrollment");
    if (method === "GET") return done(this.enrollment(target));
    if (this.refuseNext) {
      const { status, reasonCode, detail } = this.refuseNext;
      this.refuseNext = null;
      return refused(status, reasonCode, detail);
    }
    if (method === "PUT") return this.put({ ...target, name: String(body?.["name"]) });
    if (method === "DELETE") {
      this.devices = this.devices.filter((d) => d !== target);
      this.tell("devices");
      return done({} satisfies Api.Empty);
    }
    if (verb === "confirm" || verb === "rotate-key") {
      if (target.status !== (verb === "confirm" ? "invited" : "active")) return refused(409, "CONFLICT", verb === "confirm" ? "enrollment-over" : "device-not-active");
      const { publicKey, fingerprint } = body as unknown as Api.DeviceKey;
      if (typeof publicKey !== "string" || typeof fingerprint !== "string") return refused(422, "INVALID_REQUEST", "body");
      if (fingerprint.replace(/-/g, "") === "0".repeat(24)) return refused(422, "INVALID_REQUEST", "code-differs");
      this.record(verb === "confirm" ? "device.approved" : "device.key", this.time());
      return this.put({ ...target, status: "pending", code: fingerprint, connected: false, expiresAt: this.time(FRESH_MS) });
    }
    if (verb === "revoke") {
      this.record("device.revoked", this.time());
      return this.put({ ...target, status: "revoked", connected: false, endedAt: this.time() });
    }
    return refused(404, "NOT_FOUND", "route");
  }

  private read(path: string): object | null {
    switch (path) {
      case "/v1/identity":
        return { schemaVersion: 1, gatewayId: "gw-1", label: this.settings.label, code: PRINT, state: "ready" } satisfies Api.Identity;
      case "/v1/session":
        return this.session() satisfies Api.Session;
      case "/v1/devices":
        return { devices: this.devices, observedAt: this.time() } satisfies Api.Devices;
      case "/v1/groups":
        return { revision: this.revision, groups: this.counted() } satisfies Api.Groups;
      case "/v1/profiles":
        return { revision: this.revision, profiles: this.profiles } satisfies Api.Profiles;
      case "/v1/audit":
        return { events: [...this.events].reverse(), next: null, keptDays: 7 } satisfies Api.Audit;
      case "/v1/settings":
        return this.settings;
      case "/v1/status":
        return this.status();
      case "/v1/capabilities":
        return CAPABILITIES;
      case "/v1/policy":
        return { revision: this.revision, rules: this.rules, exceptions: this.exceptions, blocked: this.blocked, resolver: this.resolver, verifier: this.verifier, dedicated: true, management: [{ protocol: "tcp", port: 22 }], drops: DROPS } satisfies Api.Policy;
      case "/v1/exits":
        return { exits: [], verifier: this.verifier } satisfies Api.Exits;
      case "/v1/filters":
        return { filters: FILTERS, observedAt: this.time() } satisfies Api.Filters;
      case "/v1/resolvers":
        return RESOLVERS;
      case "/v1/metrics/summary":
        return this.metrics();
      case "/v1/changes/current":
        return { change: this.shown() } satisfies Api.CurrentChange;
    }
    return null;
  }

  private session(): Api.Session {
    return { role: "admin", expiresAt: this.time(15 * 60_000), passwordUntil: new Date(this.passwordUntil).toISOString() };
  }

  private counted(): Api.Group[] {
    return this.groups.map((g) => ({ ...g, devices: this.devices.filter((d) => d.groupId === g.id && d.status === "active").length }));
  }

  private status(): Api.Status {
    const active = this.devices.filter((d) => d.status === "active");
    return {
      schemaVersion: 1,
      state: this.draft?.change.stage === "waiting" ? "waiting" : "ready",
      gatewayId: "gw-1",
      label: this.settings.label,
      code: PRINT,
      version: "0.1.0",
      endpoints: ["192.168.1.2:51820"],
      resolver: this.resolver,
      revision: this.revision,
      observedAt: this.time(),
      tunnelUp: true,
      rulesIntact: true,
      settled: true,
      unknownDevices: 0,
      devices: { active: active.length, waiting: this.devices.filter((d) => d.status === "invited" || d.status === "pending").length, connected: active.filter((d) => d.connected).length },
      profiles: this.profiles,
      groups: this.counted(),
      change: this.shown(),
    };
  }

  private metrics(): Api.Metrics {
    const times = Array.from({ length: 30 }, (_, i) => this.time((i - 30) * 10_000));
    const series = (name: string, unit: string, value: (i: number) => number, labels: Record<string, string> = {}): Api.Metrics["series"][number] => ({ name, unit, labels, points: times.map((t, i) => ({ at: t, value: value(i) })), sampleCount: 30, available: true, reasonCode: null });
    return {
      window: "session",
      resolutionSeconds: 10,
      historyEnabled: this.settings.historyEnabled,
      sessionStartedAt: at(-86_400),
      lastSampleAt: times.at(-1)!,
      series: [
        series("vpn_transfer_bytes_total", "bytes", (i) => 180_000 + i * 900, { direction: "rx", leg: "local" }),
        series("vpn_transfer_bytes_total", "bytes", (i) => 42_000 + i * 200, { direction: "tx", leg: "local" }),
        series("vpn_firewall_drops_total", "packets", (i) => i % 3),
        series("vpn_memory_bytes", "bytes", () => 41_000_000),
        series("vpn_process_cpu_seconds_total", "seconds", () => 0.02),
      ],
      latency: { p50Ms: 11, p95Ms: 38, sampleCount: 412, enough: true },
      dns: { queries: 1840, blocked: 231, blockedRatio: 231 / 1840, available: true },
      events: [],
    };
  }

  /** A device answers with the key that was approved. One that changed its key takes the place of its old line. */
  arrived(code: string): boolean {
    const made = this.devices.find((d) => d.status === "pending" && d.code === code);
    if (!made) return false;
    const { replaces, ...rest } = made;
    this.devices = this.devices.filter((d) => d.id !== replaces);
    this.record(replaces ? "device.key" : "device.joined", this.time());
    this.devices = this.devices.map((d) => (d === made ? { ...rest, id: replaces ?? made.id, status: "active", expiresAt: null } : d));
    this.tell("devices");
    return true;
  }

  private invite({ name, groupId, stayMinutes, replaces }: Api.NewDevice): Answer {
    const old = this.devices.find((d) => d.id === replaces);
    if (old) {
      if (this.devices.some((d) => d.replaces === old.id && (d.status === "invited" || d.status === "pending"))) return refused(409, "CONFLICT", "key-change-open");
      return this.offer({ name: old.name, groupId: old.groupId, accessEndsAt: old.accessEndsAt, replaces: old.id });
    }
    if (!name?.trim() || !groupId) return refused(422, "INVALID_REQUEST", "name");
    return this.offer({ name, groupId, accessEndsAt: stayMinutes ? this.time(stayMinutes * 60_000) : null });
  }

  private offer(who: Pick<Api.Device, "name" | "groupId" | "accessEndsAt" | "replaces">): Answer {
    const n = ++this.made;
    const made = device({ id: `dev-new-${n}`, ...who, status: "invited", code: "", addresses: [`10.83.100.${40 + n}`, `fd83:100::${28 + n}`], createdAt: this.time(), expiresAt: this.time(FRESH_MS) });
    this.devices = [...this.devices, made];
    this.record("device.invited", this.time());
    this.tell("devices");
    return done(this.enrollment(made), 201);
  }

  private enrollment(of: Api.Device): Api.Enrollment {
    return { device: of, invite: inviteFor(of, this.settings.label), gatewayCode: PRINT };
  }

  private explain({ domain, profileId }: Api.Question): Answer {
    const free = this.exceptions.find((e) => e.domain === domain);
    const own = this.blocked.includes(domain);
    const listed = /^(ads|phishing|malware|trackers)\./.exec(domain)?.[1] ?? "";
    return done({ profileId, blocked: (own || listed !== "") && !free, category: own ? "own" : listed, match: own || listed ? domain : "", exceptionId: free?.id ?? "", canExcept: listed !== "" && listed !== "malware" } satisfies Api.Explanation);
  }

  // One change at a time: seen, on trial, and then kept or gone.

  private preview(q: Api.ChangeRequest): Answer {
    if (this.draft?.change.stage === "waiting") return refused(409, "BUSY", "change-waiting");
    const plan = this.plan(q);
    if ("status" in plan) return plan;
    const moved = this.devices.filter((d) => d.status === "active" && plan.touches(d));
    const preview: Api.Preview = {
      changeId: `ch-${++this.made}`,
      kind: "profile",
      draftHash: "example",
      baseRevision: this.revision,
      lines: plan.lines,
      warnings: plan.warnings,
      affectedDevices: moved.length,
      ...(moved.length > 0 ? { affected: moved.map((d) => d.id) } : {}),
      expiresAt: this.time(FRESH_MS),
      needsConfirmation: moved.length > 0,
    };
    this.draft = { change: { preview, stage: "previewed", reason: "", remainingMs: 0, appliedAt: null, settledAt: null }, until: 0, apply: plan.apply };
    return done(preview, 201);
  }

  private plan(q: Api.ChangeRequest): Answer | Plan {
    const id = `new-${this.made + 1}`;
    const line = (path: string, before: string | null, after: string | null, risk: Api.Line["risk"] = "none"): Api.Line => ({ path, before, after, risk });
    const profileOf = (group: string | undefined): string => this.groups.find((g) => g.id === group)?.profileId ?? "";
    const plan = (lines: Api.Line[], apply: () => void, touches: Plan["touches"] = () => false, ...warnings: string[]): Plan => ({ lines, apply, touches, warnings });
    switch (q.kind) {
      case "device.group": {
        const d = this.devices.find((x) => x.id === q.deviceId)!;
        return plan([line(`devices/${d.id}/group`, d.groupId, q.groupId!, "interrupts-traffic")], () => this.put({ ...d, groupId: q.groupId! }), (x) => x.id === d.id, "open-connections-end");
      }
      case "group.create":
        return plan([line(`groups/${id}/name`, null, q.name!), line(`groups/${id}/profile`, null, q.profileId!)], () => (this.groups = [...this.groups, { id, name: q.name!, profileId: q.profileId!, held: false }]));
      case "group.delete":
        if (this.devices.some((d) => d.groupId === q.groupId && ["active", "invited", "pending"].includes(d.status))) return refused(409, "CONFLICT", "group-has-devices");
        return plan([line(`groups/${q.groupId}/profile`, profileOf(q.groupId), null)], () => (this.groups = this.groups.filter((g) => g.id !== q.groupId)));
      case "group.profile":
        return plan([line(`groups/${q.groupId}/profile`, profileOf(q.groupId), q.profileId!, "interrupts-traffic")], () => (this.groups = this.groups.map((g) => (g.id === q.groupId ? { ...g, profileId: q.profileId! } : g))), (d) => d.groupId === q.groupId, "open-connections-end");
      case "profile.create": {
        const next: Api.Profile = { ...PROFILES[0]!, id, name: q.name!, mode: q.mode!, filters: q.filters!, inUse: false, gate: "unused" };
        return plan([line(`profiles/${id}/name`, null, q.name!), line(`profiles/${id}/path`, null, q.mode!), line(`profiles/${id}/filters`, null, q.filters!.join(" "))], () => (this.profiles = [...this.profiles, next]));
      }
      case "profile.update": {
        const old = this.profiles.find((p) => p.id === q.profileId)!;
        const next: Api.Profile = { ...old, name: q.name ?? old.name, mode: q.mode ?? old.mode, filters: q.filters ?? old.filters };
        const traffic = [
          ...(next.mode === old.mode ? [] : [line(`profiles/${old.id}/path`, old.mode, next.mode, "interrupts-traffic")]),
          ...(next.filters.join() === old.filters.join() ? [] : [line(`profiles/${old.id}/filters`, old.filters.join(" "), next.filters.join(" "), old.filters.some((f) => !next.filters.includes(f)) ? "reduces-protection" : "none")]),
        ];
        return plan([...(next.name === old.name ? [] : [line(`profiles/${old.id}/name`, old.name, next.name)]), ...traffic], () => (this.profiles = this.profiles.map((p) => (p.id === old.id ? next : p))), (d) => traffic.length > 0 && profileOf(d.groupId) === old.id);
      }
      case "profile.delete":
        if (this.groups.some((g) => g.profileId === q.profileId)) return refused(409, "CONFLICT", "profile-in-use");
        return plan([line(`profiles/${q.profileId}/path`, this.profiles.find((p) => p.id === q.profileId)!.mode, null)], () => (this.profiles = this.profiles.filter((p) => p.id !== q.profileId)));
      case "rule.add": {
        if (!/^192\.168\.1\.\d{1,3}$/.test(q.destination ?? "")) return refused(422, "INVALID_REQUEST", "destination");
        if (Boolean(q.minutes) === Boolean(q.permanent)) return refused(422, "INVALID_REQUEST", "minutes");
        const rule: Api.Rule = { id, groupId: q.groupId!, destination: q.destination!, service: q.service!, reason: q.reason!, expiresAt: q.minutes ? this.time(q.minutes * 60_000) : null };
        return plan([line(`rules/${id}`, null, ruleText(rule), "reduces-protection")], () => (this.rules = [...this.rules, rule]), (d) => d.groupId === q.groupId, "local-device-becomes-reachable", ...(q.minutes ? [] : ["rule-stays-until-you-end-it"]));
      }
      case "rule.remove": {
        const rule = this.rules.find((r) => r.id === q.ruleId)!;
        return plan([line(`rules/${rule.id}`, ruleText(rule), null, "interrupts-traffic")], () => (this.rules = this.rules.filter((r) => r !== rule)), (d) => d.groupId === rule.groupId);
      }
      case "exception.add": {
        const next: Api.Exception = { id, domain: q.domain!, category: q.category!, expiresAt: this.time(q.minutes! * 60_000) };
        return plan([line(`exceptions/${id}`, null, exceptionText(next), "reduces-protection")], () => (this.exceptions = [...this.exceptions, next]), undefined, "exception-applies-to-every-profile");
      }
      case "exception.remove": {
        const old = this.exceptions.find((e) => e.id === q.exceptionId)!;
        return plan([line(`exceptions/${old.id}`, exceptionText(old), null)], () => (this.exceptions = this.exceptions.filter((e) => e !== old)));
      }
      case "block.add":
        return plan([line(`blocked/${q.domain}`, null, q.domain!)], () => (this.blocked = [...this.blocked, q.domain!].sort()));
      case "block.remove":
        return plan([line(`blocked/${q.domain}`, q.domain!, null, "reduces-protection")], () => (this.blocked = this.blocked.filter((d) => d !== q.domain)));
      case "resolver.set":
        return plan([line("resolver", this.resolver, q.resolverId!)], () => (this.resolver = q.resolverId!), () => true);
      case "verifier.set":
        return plan([line("verifier", this.verifier, q.url!)], () => (this.verifier = q.url!));
    }
  }

  /** The change that somebody has to see: on trial, or just over. */
  private shown(): Api.Change | null {
    const draft = this.draft;
    if (!draft || draft.change.stage === "previewed") return null;
    return { ...draft.change, remainingMs: draft.change.stage === "waiting" ? Math.max(0, draft.until - this.clock.now()) : 0 };
  }

  private end(stage: "confirmed" | "rolled-back", reason: string): void {
    const draft = this.draft!;
    draft.change = { ...draft.change, stage, reason, settledAt: this.time() };
    if (stage === "confirmed") {
      draft.apply();
      this.revision++;
    }
    this.record(stage === "confirmed" ? "change.confirmed" : "change.undone", this.time());
    this.tell("policy");
  }

  private change(id: string, verb: string | undefined): Answer {
    const draft = this.draft;
    if (draft?.change.preview.changeId !== id) return refused(404, "NOT_FOUND", "change");
    if (verb === "apply") {
      if (draft.change.stage !== "previewed") return refused(409, "CONFLICT", "change-used");
      draft.change = { ...draft.change, stage: "waiting", appliedAt: this.time() };
      draft.until = this.clock.now() + TRIAL_MS;
      this.record("change.applied", this.time(), "waiting");
      if (!draft.change.preview.needsConfirmation) this.end("confirmed", "admin");
      else {
        // The gateway counts the minute itself, whoever looks.
        this.clock.after(TRIAL_MS, () => this.draft === draft && draft.change.stage === "waiting" && this.end("rolled-back", "timeout"));
        this.tell("change");
      }
    } else if (verb === "confirm" || verb === "rollback") {
      if (draft.change.stage !== "waiting") return refused(409, "CONFLICT", "change-over");
      this.end(verb === "confirm" ? "confirmed" : "rolled-back", "admin");
    }
    return done(this.shown() ?? draft.change);
  }

  private put(next: Api.Device): Answer {
    this.devices = this.devices.map((d) => (d.id === next.id ? next : d));
    this.tell("devices");
    return done(next);
  }

  private record(type: string, when: string, result = "ok"): void {
    this.events.push({ at: when, type, role: "admin", result, revision: null });
  }
}

const done = (body: object, status = 200): Answer => ({ status, body });
const refused = (status: number, reasonCode: Api.Problem["reasonCode"], detail: string): Answer => ({ status, body: { schemaVersion: 1, reasonCode, safeParams: { detail }, retryable: reasonCode === "BUSY", nextAction: detail === "password-again" ? "give-password" : null } satisfies Api.Problem });

const ruleText = (r: Api.Rule): string => `${r.groupId} ${r.destination} ${r.service.protocol}/${r.service.port} ${r.expiresAt ?? "open-ended"}`;
const exceptionText = (e: Api.Exception): string => `${e.category} ${e.domain} ${e.expiresAt}`;

/** Only public values, in the form that the real gateway gives. The key belongs to nobody, and nobody checks the sum. */
function inviteFor(d: Api.Device, label: string): string {
  const content = { schemaVersion: 1, enrollmentId: d.id, gatewayId: "gw-1", label, group: "Οικογένεια", gatewayKey: `${"D".repeat(42)}E=`, endpoints: ["192.168.1.2:51820"], addresses: d.addresses, dns: ["10.83.100.1", "fd83:100::1"], confirm: "10.83.100.1:7880", mtu: 1420, expiresAt: d.expiresAt };
  const raw = String.fromCharCode(0, 0, 0, 0, ...new TextEncoder().encode(JSON.stringify(content)));
  return `cavevpn-invite:${btoa(raw).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "")}`;
}

const GROUPS: Omit<Api.Group, "devices">[] = [
  { id: "family", name: "Οικογένεια", profileId: "home", held: false },
  { id: "guests", name: "Επισκέπτες", profileId: "dns", held: false },
];
const profile = (p: Pick<Api.Profile, "id" | "name" | "mode">): Api.Profile => ({ exitId: null, filters: ["malware", "phishing"], combined: false, inUse: true, gate: "open", verdict: null, queries: null, blocked: null, ...p });
const PROFILES: Api.Profile[] = [profile({ id: "home", name: "Σπίτι", mode: "HOME_GATEWAY" }), profile({ id: "dns", name: "Μόνο φίλτρα", mode: "DNS_ONLY" })];
const CAPABILITIES: Api.Capabilities = {
  schemaVersion: 1,
  version: "0.1.0",
  modes: (["HOME_GATEWAY", "DNS_ONLY"] as const).map((mode) => ({ mode, showsHomeAddress: true, needs: [], filters: ["malware", "phishing", "trackers", "ads"], families: ["v4", "v6"] })),
  combined: { needs: ["exit", "malware"], exceptions: false },
  maxProfiles: 30,
  maxDevices: 223,
  exceptionCategories: ["phishing", "trackers", "ads"],
  confirmSeconds: 60,
  passkeys: false,
};
const LISTS: readonly [Api.Filter["category"], number][] = [["malware", 41_208], ["phishing", 28_112], ["trackers", 6_410], ["ads", 98_233]];
const FILTERS: Api.Filter[] = LISTS.map(([category, rules]) => ({ category, state: "ready", rules, source: "example", license: "CC0-1.0", version: "1", hash: "example", updatedAt: at(-86_400) }));
const RESOLVERS: Api.Resolvers = {
  resolvers: [
    { id: "quad9-secured", name: "Quad9", tlsName: "dns.quad9.net", policy: "https://quad9.net/privacy/policy/" },
    { id: "mullvad-dns", name: "Mullvad DNS", tlsName: "dns.mullvad.net", policy: "https://mullvad.net/en/help/dns-over-https-and-dns-over-tls" },
  ],
};
const DROPS = { drop_spoofed: 0, drop_neighbour: 14, drop_private: 3, drop_dns: 52, drop_closed: 0, drop_input: 7, drop_other: 1 };
