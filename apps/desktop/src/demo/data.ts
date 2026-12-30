import type { Capabilities, Exit, FilterCategory, GatewayBinding, Preferences, Profile, ResponseOf, ServiceStatus, Snapshot, UpdateStatus } from "@cavevpn/contracts";
import { DEMO_START } from "./clock";

/** Invented data. Names, places and numbers belong to nobody. */
export const at = (seconds: number): string => new Date(DEMO_START + seconds * 1000).toISOString().replace(".000Z", "Z");

const exit = (id: string, label: string, locationId: string | null, more: Partial<Exit> = {}): Exit => ({
  exitId: id,
  label,
  kind: "own-server",
  locationId,
  locationKind: locationId ? "declared" : "unknown",
  transport: "wireguard",
  families: ["ipv4", "ipv6"],
  providesDns: true,
  enabled: true,
  favorite: false,
  health: "up",
  lastCheckedAt: at(-240),
  rttMs: 40,
  exitIpStatus: "verified",
  costNote: null,
  validUntil: null,
  usedByProfileIds: [],
  rank: null,
  rankReason: null,
  ...more,
});

export const demoExits = (): Exit[] => [
  exit("exit-fra", "Φρανκφούρτη 1", "city-de-frankfurt", { rttMs: 41, favorite: true, rank: 1, rankReason: "MEASURED", usedByProfileIds: ["prof-exit", "prof-combined"], costNote: "5 € / μήνα" }),
  exit("exit-ams", "Άμστερνταμ", "city-nl-amsterdam", { rttMs: 46, rank: 2, favorite: true }),
  exit("exit-sto", "Στοκχόλμη", "city-se-stockholm", { rttMs: 63, rank: 3, families: ["ipv4"] }),
  exit("exit-nyc", "New York", "city-us-new-york", { kind: "wireguard-profile", rttMs: 118, exitIpStatus: "observed" }),
  exit("exit-nyc-2", "New York 2", "city-us-new-york", { kind: "wireguard-profile", rttMs: 121, exitIpStatus: "not-configured", providesDns: false }),
  exit("exit-tyo", "Tokyo", "city-jp-tokyo", { kind: "wireguard-profile", rttMs: null, lastCheckedAt: null, health: "unknown", exitIpStatus: "not-configured" }),
  exit("exit-syd", "Sydney", "city-au-sydney", { kind: "wireguard-profile", enabled: false, health: "down", rttMs: null }),
  exit("exit-new", "Reykjavík", "city-is-reykjavik", { rttMs: null, health: "down", exitIpStatus: "not-configured" }),
];

/** A large catalogue, always the same for the same number. */
export function manyExits(count: number, places: readonly { id: string }[]): Exit[] {
  let seed = 7;
  const random = (): number => (seed = (seed * 16807) % 2147483647) / 2147483647;
  const all = Array.from({ length: count }, (_, i) => {
    const place = places[Math.floor(random() * places.length)]!;
    const measured = random() > 0.3;
    return exit(`exit-${String(i).padStart(4, "0")}`, `Server ${String(i + 1).padStart(4, "0")}`, random() > 0.05 ? place.id : null, {
      kind: random() > 0.5 ? "own-server" : "wireguard-profile",
      rttMs: measured ? Math.round(8 + random() * 240) : null,
      health: measured ? "up" : "unknown",
      enabled: random() > 0.04,
      favorite: random() > 0.985,
      providesDns: random() > 0.2,
      families: random() > 0.4 ? ["ipv4", "ipv6"] : ["ipv4"],
    });
  });
  // The service recommends the one that answered fastest.
  const best = all.filter((e) => e.enabled && e.rttMs !== null).sort((a, b) => a.rttMs! - b.rttMs!)[0];
  if (best) Object.assign(best, { rank: 1, rankReason: "MEASURED" } satisfies Partial<Exit>);
  return all;
}

const profile = (profileId: string, displayName: string, more: Partial<Profile>): Profile => ({
  profileId,
  displayName,
  routingMode: "DIRECT",
  dnsPolicy: "tunnel",
  failureMode: "strict",
  preferredExitId: null,
  allowedExitIds: [],
  lanAccess: false,
  preset: "none",
  revision: 4,
  autoConnect: { onLogin: false, onUntrustedWifi: false, trustedNetworkIds: [], onlyOnAcPower: false },
  blockWithoutExitIp: false,
  gatewayId: null,
  managed: false,
  ...more,
});

export const demoProfiles = (): Profile[] => [
  profile("prof-exit", "Εξωτερική έξοδος", { preferredExitId: "exit-fra", failureMode: "manual" }),
  profile("prof-combined", "Συνδυασμένη προστασία", { preferredExitId: "exit-fra", preset: "combined", blockWithoutExitIp: true, dnsPolicy: "local-filter" }),
  profile("prof-movie", "Ταινία", { preferredExitId: "exit-ams", preset: "movie" }),
  profile("prof-home", "Σπίτι", { routingMode: "HOME_GATEWAY", dnsPolicy: "gateway", gatewayId: "gw-1", failureMode: "manual" }),
  profile("prof-local", "Τοπικά φίλτρα", { routingMode: "LOCAL_FILTER", dnsPolicy: "local-filter", failureMode: "manual" }),
];

/** The gateway at home that this computer joined, or has only asked to join. */
export const demoBinding = (status: GatewayBinding["status"]): GatewayBinding => ({
  gatewayId: "gw-1",
  label: "Σπίτι",
  status,
  gatewayFingerprint: "630D-CD29-66C4-3366-9112-5448",
  devicePublicKey: "DEMO0000000000000000000000000000000000000000=",
  deviceFingerprint: "A17F-0B52-9E3C-771D-42C8-06EB",
  peerAddresses: [],
  expiresAt: status === "pending" ? at(300) : null,
  group: "Οικογένεια",
});

/** One that the administrator of the computer has put in place. It names no exit, because each person has their own. */
export const managedProfile = (): Profile => profile("managed", "Γραφείο", { managed: true });

export const demoPreferences = (): Preferences => ({
  language: "el",
  theme: "dark",
  reducedMotion: "system",
  launchAtLogin: false,
  closeToTray: true,
  historyEnabled: false,
  updateChecks: false,
  auditLog: true,
  homeLocationId: "city-gr-athens",
  resolverId: "quad9",
  exitIpVerifierUrl: "https://ip.example.org/",
  localModelUrl: null,
  localModelName: null,
  onboardingDone: true,
  notifications: true,
  speedServer: null,
});

export type ResolverMode = "bundled" | "system" | "checking" | "broken" | "none";

const PROGRAMS: Record<ResolverMode, ServiceStatus["resolverProgram"]> = {
  bundled: { origin: "bundled", state: "ready", version: "1.26.3" },
  system: { origin: "system", state: "ready", version: "1.19.2" },
  checking: { origin: "bundled", state: "checking", version: null },
  broken: { origin: "system", state: "broken", version: null },
  none: null,
};

export const demoService = (program: ResolverMode = "bundled"): ServiceStatus => ({ agentVersion: "0.1.0", schemaVersion: 1, platform: "lab", startedAt: at(-3600), installedForUser: true, managedByOther: false, resolver: program === "none" ? "missing" : program === "broken" ? "stopped" : "running", secretStore: "ready", resolverProgram: PROGRAMS[program], storage: "ok" });

/** `moved` plays a computer that left the network its rules were given for. */
export const demoRules = (moved: boolean): ResponseOf<"service.status">["rules"] => [
  { ruleId: "builtin-tunnel-only", source: "this-device", destination: "internet", service: "any", action: "block", expiresAt: null, reason: "TUNNEL_ONLY", builtin: true },
  { ruleId: "builtin-dns", source: "this-device", destination: "internet", service: "dns", action: "block", expiresAt: null, reason: "DNS_ONLY_PROTECTED", builtin: true },
  { ruleId: "builtin-network-basics", source: "this-device", destination: "local-network", service: "dhcp", action: "allow", expiresAt: null, reason: "NETWORK_BASICS", builtin: true },
  { ruleId: "rule-1", source: "this-device", destination: "192.168.1.40/32", service: "printer", action: "allow", expiresAt: at(3 * 3600), reason: "Εκτυπωτής γραφείου", builtin: false, networkId: "net-office", inactiveReason: moved ? "RULE_OTHER_NETWORK" : null },
  ...(moved ? [{ ruleId: "rule-2", source: "this-device", destination: "192.168.1.60/32", service: "cast", action: "allow" as const, expiresAt: null, reason: "Τηλεόραση", builtin: false, networkId: null, inactiveReason: "RULE_NAMES_NO_NETWORK" }] : []),
];

type Action = ResponseOf<"audit.list">["items"][number];
/** Newest first, as the service sends them. */
export const demoActions = (): Action[] =>
  (
    [
      [4, "connect", "ok"],
      [6, "profile-saved", "ok"],
      [58, "disconnect", "ok"],
      [190, "connect", "error", "NO_HANDSHAKE"],
      [1500, "policy-applied", "taken-back"],
      [1502, "exit-saved", "ok"],
      [2900, "filter-updated", "ok"],
      [4300, "recovery", "ok", null, "administrator"],
    ] as const satisfies readonly (readonly [minutes: number, kind: Action["kind"], result: Action["result"], reasonCode?: string | null, role?: Action["role"]])[]
  ).map(([minutes, kind, result, reasonCode, role], n): Action => ({ at: at(-60 * minutes), kind, role: role ?? "user", result, reasonCode: reasonCode ?? null, revision: 19 - n }));

export type UpdateMode = "off" | "idle" | "ready" | "nokey" | "system";
export const demoUpdates = (mode: UpdateMode): UpdateStatus[] =>
  (["app", "service", "atlas", "filters"] as const).map((channel) => {
    const base: UpdateStatus = { channel, currentVersion: channel === "service" ? "0.1.0" : channel === "filters" ? "2026.12.28" : "unknown", state: "disabled", availableVersion: null, signatureOk: null, reasonCode: "CONSENT_REQUIRED", sourceUrl: null, lastCheckedAt: null, requiresDisconnect: channel === "service" };
    if (mode === "nokey") return { ...base, reasonCode: "SIGNING_KEY_MISSING" };
    if (mode === "system") return { ...base, reasonCode: "NOT_MANAGED_HERE" };
    if (mode === "ready" && channel === "service") return { ...base, state: "ready", availableVersion: "0.2.0", signatureOk: true, reasonCode: null, lastCheckedAt: at(-60) };
    return mode === "off" ? base : { ...base, state: "idle", reasonCode: null };
  });

const category = (name: FilterCategory["category"], more: Partial<FilterCategory>): FilterCategory => ({
  category: name,
  enabled: true,
  listState: "bundled",
  source: "Cave VPN baseline",
  license: "CC0-1.0",
  version: "2026.12.28",
  hash: null,
  ruleCount: 120,
  lastGoodFetch: at(-86_400),
  reasonCode: null,
  availableSources: [{ sourceId: `${name}-main`, name: "StevenBlack hosts", license: "MIT", url: "https://github.com/StevenBlack/hosts", approxRules: 130_000 }],
  ...more,
});

export const demoFilters = (): ResponseOf<"filters.list"> => ({
  categories: [category("ads", { ruleCount: 128 }), category("trackers", { ruleCount: 96 }), category("phishing", { enabled: false, listState: "needs-download", version: null, ruleCount: null, lastGoodFetch: null, source: null, license: null }), category("malware", { enabled: false, listState: "failed", reasonCode: "TIMEOUT", version: null, ruleCount: null, lastGoodFetch: null, source: null, license: null })],
  resolverId: "quad9",
  answeredBy: "local",
  providers: [
    { resolverId: "quad9", name: "Quad9", policyUrl: "https://quad9.net/privacy", sees: ["REQUESTED_NAMES", "ADDRESS_THE_REQUEST_COMES_FROM"] },
    { resolverId: "mullvad", name: "Mullvad DNS", policyUrl: "https://mullvad.net/privacy", sees: ["REQUESTED_NAMES", "ADDRESS_THE_REQUEST_COMES_FROM"] },
  ],
});

/** The lists that come with the service, before anybody has chosen who answers the rest. */
/** Lists that nobody has updated for weeks: one that was downloaded and one that came with the app. */
export const oldFilters = (): ResponseOf<"filters.list"> => {
  const filters = demoFilters();
  return { ...filters, categories: filters.categories.map((c) => (c.category === "ads" ? { ...c, lastGoodFetch: at(-45 * 86_400), oldSince: at(-15 * 86_400) } : c.category === "trackers" ? { ...c, lastGoodFetch: null, oldSince: at(-3 * 86_400) } : c)) };
};
export const freshFilters = (): ResponseOf<"filters.list"> => ({ ...demoFilters(), resolverId: null, answeredBy: "system" });

const ability = (name: string, verified: boolean, requirements: string[] = [], reasonCode: string | null = requirements.length ? "MISSING_REQUIREMENT" : null): Capabilities["items"][number] => ({
  name,
  supported: requirements.length === 0,
  configured: requirements.length === 0,
  verified,
  lastCheckedAt: verified ? at(-60) : null,
  reasonCode,
  requirements,
});
/** The names are those of the real adapters. A Mac cannot load a guard before its network, so it has no strict protection. */
export const demoCapabilities = (platform: Capabilities["platform"] = "lab", program: ResolverMode = "bundled"): Capabilities => ({
  schemaVersion: 1,
  platform,
  items: [
    ability("wireguard", true),
    ability("firewall-guard", true),
    ability("hold-until-verified", true),
    platform.startsWith("macos") ? ability("strict-killswitch", false, ["guard-before-network"]) : ability("strict-killswitch", true),
    ability("dns", true),
    program === "none" ? { ...ability("local-filters", false, [], "DNS_PROGRAM_MISSING"), supported: false } : ability("local-filters", true),
    ability("ipv4-egress", true),
    ability("ipv6-egress", false, [], "VERIFIER_UNREACHABLE"),
    ability("lan-exceptions", false),
  ],
});

const none: Snapshot["checks"] = { tunnel: "unknown", dns: "unknown", egressV4: "unknown", egressV6: "unknown", block: "unknown" };
const good: Snapshot["checks"] = { tunnel: "pass", dns: "pass", egressV4: "pass", egressV6: "pass", block: "pass" };

function proof(checks: Snapshot["checks"], from = -8, life = 90): Snapshot["evidence"] {
  const names = ["tunnel", "dns", "egressV4", "egressV6", "block"] as const;
  const list: Snapshot["evidence"] = names.map((check) => ({ check, status: checks[check], checkedAt: checks[check] === "pass" || checks[check] === "fail" ? at(from) : null, expiresAt: checks[check] === "pass" ? at(from + life) : null, reasonCode: null }));
  if (checks.tunnel === "pass") list.push({ check: "route", status: "pass", checkedAt: at(from), expiresAt: at(from + life), reasonCode: null });
  return list;
}

export const demoSnapshot = (more: Partial<Snapshot> = {}): Snapshot => ({
  schemaVersion: 1,
  streamId: "demo-1",
  sequence: 1,
  revision: 19,
  generation: 1,
  state: "OFF",
  desired: "OFF",
  activeProfileId: null,
  requestedProfileId: null,
  activeExitId: null,
  requestedExitId: null,
  checks: none,
  evidence: [],
  exitIp: { status: "not-configured", checkedAt: null },
  filtersActive: [],
  operation: null,
  reasonCode: null,
  pausedUntil: null,
  pendingConfirmation: null,
  ...more,
});

const both: Snapshot["filtersActive"] = ["ads", "trackers"];
const running = { activeProfileId: "prof-exit", requestedProfileId: "prof-exit", activeExitId: "exit-fra", requestedExitId: "exit-fra", desired: "DIRECT", filtersActive: both } as const;
const connecting = (stage: "PREFLIGHT" | "TUNNELING" | "VERIFYING", reasonCode: string | null = null): Snapshot["operation"] => ({ operationId: "op-demo-1", type: "connect", stage, generation: 1, startedAt: at(-4), result: "pending", reasonCode });

/** Every state that the window must be able to show, ready to load by name. */
const found = (evidence: Snapshot["evidence"], check: Snapshot["evidence"][number]["check"], reasonCode: string): Snapshot["evidence"] => evidence.map((e) => (e.check === check ? { ...e, checkedAt: e.checkedAt ?? at(-8), reasonCode } : e));

export const SCENES = {
  OFF: () => demoSnapshot(),
  LOCAL_FILTERS: () => demoSnapshot({ state: "LOCAL_FILTERS", desired: "LOCAL_FILTERS", activeProfileId: "prof-local", requestedProfileId: "prof-local", filtersActive: both, checks: { ...none, dns: "pass" }, evidence: proof({ ...none, dns: "pass" }) }),
  PAUSED: () => demoSnapshot({ ...running, activeProfileId: null, activeExitId: null, state: "PAUSED", pausedUntil: at(5 * 60 - 48), filtersActive: [] }),
  RECOVERING: () => demoSnapshot({ state: "RECOVERING", reasonCode: null, checks: { ...none, block: "pass" }, evidence: proof({ ...none, block: "pass" }) }),
  DISCONNECTING: () => demoSnapshot({ ...running, state: "DISCONNECTING", desired: "OFF", requestedProfileId: null, requestedExitId: null, operation: { operationId: "op-demo-2", type: "disconnect", stage: "DISCONNECTING", generation: 1, startedAt: at(-1), result: "pending" } }),
  CONNECTING: () => demoSnapshot({ ...running, activeProfileId: null, activeExitId: null, state: "CONNECTING", checks: { ...none, block: "pass", tunnel: "pending" }, evidence: proof({ ...none, block: "pass" }), operation: connecting("TUNNELING") }),
  CHECKING: () => demoSnapshot({ ...running, activeProfileId: null, activeExitId: null, state: "CHECKING", checks: { ...good, dns: "pending", egressV4: "pending", egressV6: "pending" }, evidence: proof({ ...none, tunnel: "pass", block: "pass" }), operation: connecting("VERIFYING") }),
  // A way through the gateway has no exit of its own. Only the profile and the state say where it leads.
  HOME_ACTIVE: () => demoSnapshot({ ...running, activeProfileId: "prof-home", requestedProfileId: "prof-home", state: "HOME_ACTIVE", desired: "HOME_GATEWAY", activeExitId: null, requestedExitId: null, checks: good, evidence: proof(good) }),
  EXIT_ACTIVE: () => demoSnapshot({ ...running, state: "EXIT_ACTIVE", checks: good, evidence: proof(good), exitIp: { status: "verified", checkedAt: at(-8) } }),
  DEGRADED: () => demoSnapshot({ ...running, state: "DEGRADED", checks: good, evidence: proof(good), exitIp: { status: "stale", checkedAt: at(-900) }, reasonCode: "VERIFIER_UNREACHABLE" }),
  BLOCKED: () => demoSnapshot({ ...running, state: "BLOCKED", activeExitId: null, checks: { ...good, tunnel: "fail", egressV4: "fail", egressV6: "fail" }, evidence: proof({ ...good, tunnel: "fail", egressV4: "fail", egressV6: "fail" }), reasonCode: "NO_SAFE_EXIT" }),
  // The exit went away under an open connection.
  lost: () => demoSnapshot({ ...running, state: "BLOCKED", activeExitId: null, checks: { ...good, tunnel: "fail", egressV4: "fail", egressV6: "fail" }, evidence: proof({ ...good, tunnel: "fail", egressV4: "fail", egressV6: "fail" }), reasonCode: "TUNNEL_LOST" }),
  ERROR: () => demoSnapshot({ ...running, state: "ERROR", activeExitId: null, checks: { ...none, dns: "fail", block: "unknown" }, evidence: proof({ ...none, dns: "fail" }), reasonCode: "DNS_UNAVAILABLE" }),
  // The first seconds after a restart: the block of the last run is there, and nobody has tried it yet.
  restart: () => demoSnapshot({ ...running, activeProfileId: null, activeExitId: null, requestedProfileId: "prof-movie", requestedExitId: "exit-ams", state: "RECOVERING", operation: { ...connecting("PREFLIGHT")!, startedAt: at(-2) } }),
  // Another program removed the guard. It is back already, and that moment still has to be told.
  tampered: () => demoSnapshot({ ...running, state: "ERROR", checks: { ...good, block: "fail" }, evidence: proof({ ...good, block: "fail" }), reasonCode: "GUARD_TAMPERED" }),
  // Another program took the tunnel. Nobody lost the exit, and the service makes the tunnel again.
  changed: () => demoSnapshot({ ...running, state: "BLOCKED", activeExitId: null, checks: { ...good, tunnel: "fail", egressV4: "fail", egressV6: "fail" }, evidence: found(proof({ ...good, tunnel: "fail", egressV4: "fail", egressV6: "fail" }), "tunnel", "TUNNEL_CHANGED"), reasonCode: "TUNNEL_LOST" }),
  // A computer that cannot hold applications back, with an exit that is gone. The guard still keeps everything in the tunnel.
  gone: () => demoSnapshot({ ...running, state: "DEGRADED", checks: { ...good, tunnel: "fail", egressV4: "fail", egressV6: "unsupported" }, evidence: found(proof({ ...good, tunnel: "fail", egressV4: "fail", egressV6: "unsupported" }), "tunnel", "NO_HANDSHAKE"), reasonCode: "NO_HANDSHAKE" }),
  // The tunnel works, and nobody can tell what goes beside it, because connections from before are still there. The service calls that limited and not an error.
  unproven: () => demoSnapshot({ ...running, state: "DEGRADED", checks: { ...good, block: "unknown" }, evidence: found(proof({ ...good, block: "unknown" }), "block", "OLDER_CONNECTIONS_AROUND"), reasonCode: "BLOCK_NOT_CONFIRMED" }),
  // Nothing leaks, and no page over IPv6 opens, because the exit has not answered there.
  quiet: () => demoSnapshot({ ...running, state: "EXIT_ACTIVE", checks: good, evidence: proof(good).map((e) => (e.check === "egressV6" ? { ...e, reasonCode: "FAMILY_NOT_ANSWERED" } : e)), exitIp: { status: "verified", checkedAt: at(-8) } }),
  // A check of its own, for example because the exit went silent. No operation of the person runs.
  recheck: () => demoSnapshot({ ...running, state: "CHECKING", checks: { ...good, tunnel: "pending" }, evidence: proof({ ...good, tunnel: "pending" }), reasonCode: "TUNNEL_SILENT" }),
  permission: () => demoSnapshot({ ...running, activeProfileId: null, activeExitId: null, state: "CONNECTING", operation: { ...connecting("TUNNELING", "PERMISSION_PENDING")!, stage: "PREFLIGHT" } }),
  silent: () => demoSnapshot({ requestedExitId: "exit-new", operation: { operationId: "op-demo-4", type: "connect", stage: "failed", generation: 1, startedAt: at(-20), finishedAt: at(-2), result: "error", reasonCode: "NO_HANDSHAKE" } }),
  denied: () => demoSnapshot({ operation: { operationId: "op-demo-3", type: "connect", stage: "failed", generation: 1, startedAt: at(-20), finishedAt: at(-2), result: "error", reasonCode: "PERMISSION_DENIED" } }),
  pending: () => demoSnapshot({ ...running, state: "EXIT_ACTIVE", checks: good, evidence: proof(good), exitIp: { status: "verified", checkedAt: at(-8) }, pendingConfirmation: { changeId: "chg-demo", expiresAt: at(45), remainingSeconds: 45 } }),
  "last-known": () => demoSnapshot({ ...running, state: "EXIT_ACTIVE", streamId: "last-known", sequence: 0, checks: none, evidence: [], exitIp: { status: "verified", checkedAt: at(-600) } }),
} as const satisfies Record<string, () => Snapshot>;
export type SceneName = keyof typeof SCENES;
