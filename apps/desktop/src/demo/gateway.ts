import type { RequestOf } from "@cavevpn/contracts";
import type * as Api from "../state/gateway.gen";
import type { DemoClock } from "./clock";
import { at } from "./data";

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

const device = (d: Pick<Api.Device, "id" | "name" | "groupId" | "status" | "code"> & Partial<Api.Device>): Api.Device => ({
  addresses: ["10.83.100.33"],
  createdAt: at(-9e5),
  expiresAt: null,
  endedAt: null,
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
  private devices: Api.Device[];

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
  }

  /** As the real one: a change needs a key, a success is remembered, and a refusal frees the key for another try. */
  answer(request: Request): Answer {
    const { method, path, body, idempotencyKey: key } = request;
    if (method === "GET" || path.startsWith("/v1/session")) return this.handle(request);
    if (path.endsWith("/revoke") && this.clock.now() >= this.passwordUntil) return refused(403, "PERMISSION_DENIED", "password-again");
    if (!key || !/^[A-Za-z0-9_-]{8,64}$/.test(key)) return refused(422, "INVALID_REQUEST", "idempotency-key");
    const same = JSON.stringify([method, path, body ?? null]);
    const before = this.answered.get(key);
    if (before) return before.same === same ? before.answer : refused(409, "CONFLICT", "idempotency-key");
    const answer = this.handle(request);
    if (answer.status < 300) this.answered.set(key, { same, answer });
    return answer;
  }

  private handle({ method, path, body }: Request): Answer {
    const now = this.clock.now();
    const route = `${method} ${path}`;
    if (route === "POST /v1/session" || route === "POST /v1/session/password") {
      if (body?.["password"] !== WORD) return refused(403, "PERMISSION_DENIED", "password");
      this.passwordUntil = now + FRESH_MS;
      if (path === "/v1/session") this.record("session.started", new Date(now).toISOString());
      return done({ role: "admin", expiresAt: new Date(now + 15 * 60_000).toISOString(), passwordUntil: new Date(this.passwordUntil).toISOString(), csrfToken: "example" } satisfies Api.SignedIn, 201);
    }
    if (route === "DELETE /v1/session") return done({} satisfies Api.Empty);
    if (route === "GET /v1/devices") return done({ devices: this.devices, observedAt: new Date(now).toISOString() } satisfies Api.Devices);
    if (route === "GET /v1/groups") return done({ revision: 7, groups: GROUPS.map((g) => ({ ...g, devices: this.devices.filter((d) => d.groupId === g.id && d.status === "active").length })) } satisfies Api.Groups);
    if (route === "GET /v1/profiles") return done({ revision: 7, profiles: PROFILES } satisfies Api.Profiles);
    if (route === "GET /v1/audit") return done({ events: [...this.events].reverse(), next: null, keptDays: 7 } satisfies Api.Audit);

    const [, kind, id, verb] = /^\/v1\/(devices|enrollments)\/([^/]+)(?:\/(revoke|confirm))?$/.exec(path) ?? [];
    const target = this.devices.find((d) => d.id === id);
    if (!kind) return refused(404, "NOT_FOUND", "route");
    if (!target) return refused(404, "NOT_FOUND", kind === "devices" ? "device" : "enrollment");
    if (this.refuseNext) {
      const { status, reasonCode, detail } = this.refuseNext;
      this.refuseNext = null;
      return refused(status, reasonCode, detail);
    }
    if (verb === "confirm" && method === "POST") {
      if (target.status !== "invited") return refused(409, "CONFLICT", "enrollment-over");
      const { publicKey, fingerprint } = body as unknown as Api.DeviceKey;
      if (typeof publicKey !== "string" || typeof fingerprint !== "string") return refused(422, "INVALID_REQUEST", "body");
      if (fingerprint.replace(/-/g, "") === "0".repeat(24)) return refused(422, "INVALID_REQUEST", "code-differs");
      this.record("device.approved", new Date(now).toISOString());
      return this.put({ ...target, status: "pending", code: fingerprint, expiresAt: new Date(now + FRESH_MS).toISOString() });
    }
    if (verb === "revoke" && method === "POST") {
      this.record("device.revoked", new Date(now).toISOString());
      return this.put({ ...target, status: "revoked", connected: false, endedAt: new Date(now).toISOString() });
    }
    if (kind === "enrollments" && method === "DELETE") {
      this.devices = this.devices.filter((d) => d !== target);
      return done({} satisfies Api.Empty);
    }
    return refused(404, "NOT_FOUND", "route");
  }

  private put(next: Api.Device): Answer {
    this.devices = this.devices.map((d) => (d.id === next.id ? next : d));
    return done(next);
  }

  private record(type: string, when: string): void {
    this.events.push({ at: when, type, role: "admin", result: "ok", revision: null });
  }
}

const done = (body: object, status = 200): Answer => ({ status, body });
const refused = (status: number, reasonCode: Api.Problem["reasonCode"], detail: string): Answer => ({ status, body: { schemaVersion: 1, reasonCode, safeParams: { detail }, retryable: reasonCode === "BUSY", nextAction: detail === "password-again" ? "give-password" : null } satisfies Api.Problem });

const GROUPS: Omit<Api.Group, "devices">[] = [
  { id: "family", name: "Οικογένεια", profileId: "home", held: false },
  { id: "guests", name: "Επισκέπτες", profileId: "dns", held: false },
];
const profile = (p: Pick<Api.Profile, "id" | "name" | "mode">): Api.Profile => ({ exitId: null, filters: ["malware", "phishing"], combined: false, inUse: true, gate: "open", verdict: null, queries: null, blocked: null, ...p });
const PROFILES: Api.Profile[] = [profile({ id: "home", name: "Σπίτι", mode: "HOME_GATEWAY" }), profile({ id: "dns", name: "Μόνο φίλτρα", mode: "DNS_ONLY" })];
