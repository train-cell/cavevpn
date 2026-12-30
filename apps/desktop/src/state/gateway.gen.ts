// Written by tools/gateway-types.ts from api/gateway-api.schema.json. Do not edit.

/** Every answer with a status of 400 or more. */
export type Problem = {
  schemaVersion: 1;
  reasonCode: "PERMISSION_DENIED" | "POLICY_MANAGED" | "AGENT_UNREACHABLE" | "PROFILE_UNSUPPORTED" | "STALE_REVISION" | "NO_SAFE_EXIT" | "DNS_UNAVAILABLE" | "EXIT_MISMATCH" | "VERIFIER_UNREACHABLE" | "UPDATE_REJECTED" | "RESTORE_CONFLICT" | "STORAGE_FULL" | "INVALID_REQUEST" | "NOT_FOUND" | "CONFLICT" | "BUSY" | "TIMEOUT" | "SCHEMA_UNSUPPORTED" | "NOT_IMPLEMENTED" | "INTERNAL";
  safeParams: {
    /** A fixed word that narrows the reason down. Never text from the system. */
    detail?: string;
  };
  retryable: boolean;
  /** sign-in, give-password, reload, finish-change, try-again or use-console */
  nextAction: string | null;
};

export type Empty = Record<string, never>;

export type Identity = {
  schemaVersion: 1;
  gatewayId: string;
  label: string;
  /** The gateway's code. Compare it with the console before trusting this gateway. */
  code: string;
  state: "setup" | "ready";
};

export type Setup = {
  code: string;
  password: string;
  label?: string;
};

export type Password = {
  password: string;
};

export type NewPassword = {
  next: string;
  current?: string;
};

export type Session = {
  role: string;
  expiresAt: string;
  /** Until then critical actions need no new password. */
  passwordUntil: string;
};

export type SignedIn = {
  role: string;
  expiresAt: string;
  /** Until then critical actions need no new password. */
  passwordUntil: string;
  /** The second secret of the session, told only here. Every request has to bring it. */
  csrfToken: string;
};

export type Finding = {
  status: "pass" | "fail" | "unknown" | "unsupported";
  code?: string;
  at?: string;
  /** The families that still have no right answer of their own. */
  missing?: Array<"ipv4" | "ipv6">;
};

export type Check = {
  name: "tunnel" | "route" | "resolver" | "filters" | "upstream" | "ipv4" | "ipv6" | "address";
  result: Finding;
  required: boolean;
};

/** What the profile promises and what was seen. */
export type Verdict = {
  complete: boolean;
  missing: string[];
  checks: Check[];
};

export type Profile = {
  id: string;
  name: string;
  mode: "HOME_GATEWAY" | "GATEWAY_EXIT" | "DNS_ONLY";
  exitId: string | null;
  filters: Array<"malware" | "phishing" | "trackers" | "ads">;
  combined: boolean;
  inUse: boolean;
  /** unknown means that nobody could look. */
  gate: "open" | "closed" | "unused" | "unknown";
  verdict: Verdict | null;
  queries: number | null;
  blocked: number | null;
};

export type Group = {
  id: string;
  name: string;
  profileId: string;
  devices: number;
  /** No path until the owner decides, because a change that hid more was undone without a person. */
  held: boolean;
};

export type Device = {
  id: string;
  name: string;
  groupId: string;
  status: "invited" | "pending" | "active" | "revoked" | "expired";
  code: string;
  addresses: string[];
  createdAt: string;
  expiresAt: string | null;
  endedAt: string | null;
  /** The device that this invitation gives a new key. */
  replaces?: string;
  /** When the access of a guest ends by itself. Null for everybody else. */
  accessEndsAt: string | null;
  connected: boolean | null;
  lastHandshake: string | null;
  receivedBytes: number | null;
  sentBytes: number | null;
  /** false while a decision is stored but the kernel does not show it yet */
  inForce: boolean | null;
};

/** Everything that has to be seen in the kernel is null when the network helper did not answer. */
export type Status = {
  schemaVersion: 1;
  state: "ready" | "waiting" | "attention" | "unknown";
  gatewayId: string;
  label: string;
  code: string;
  version: string;
  endpoints: string[];
  resolver: string;
  revision: number;
  observedAt: string | null;
  tunnelUp: boolean | null;
  rulesIntact: boolean | null;
  settled: boolean | null;
  unknownDevices: number | null;
  devices: {
    active: number;
    waiting: number;
    connected: number | null;
  };
  profiles: Profile[];
  groups: Group[];
  change: Change | null;
};

export type Capabilities = {
  schemaVersion: 1;
  version: string;
  modes: Array<{
    mode: "HOME_GATEWAY" | "GATEWAY_EXIT" | "DNS_ONLY";
    showsHomeAddress: boolean;
    needs: string[];
    filters: Array<"malware" | "phishing" | "trackers" | "ads">;
    families: Array<"v4" | "v6">;
  }>;
  combined: {
    needs: string[];
    exceptions: boolean;
  };
  maxProfiles: number;
  maxDevices: number;
  exceptionCategories: Array<"malware" | "phishing" | "trackers" | "ads">;
  confirmSeconds: number;
  passkeys: boolean;
};

export type Notice = {
  id: string;
  topic: "devices" | "policy" | "change" | "health" | "identity" | "settings" | "reset";
  at: string;
};

export type Notices = {
  events: Notice[];
  last: string;
};

export type Devices = {
  devices: Device[];
  observedAt: string | null;
};

export type Name = {
  name: string;
};

export type DeviceKey = {
  publicKey: string;
  /** The code of the key as the device shows it. It has to match. */
  fingerprint: string;
};

/** Either a name and a group for a new device, or the device that gets a new key. */
export type NewDevice = {
  name?: string;
  groupId?: string;
  /** Makes the device a guest, whose access ends by itself after so many minutes. */
  stayMinutes?: number;
  /** The identifier of an active device. Its old key works until it has answered with the new one, and then ends for good. */
  replaces?: string;
};

export type Enrollment = {
  device: Device;
  /** Addresses and public keys only. Reading it is not enough to join. */
  invite: string;
  gatewayCode: string;
};

export type Groups = {
  revision: number;
  groups: Group[];
};

export type Profiles = {
  revision: number;
  profiles: Profile[];
};

export type Exit = {
  id: string;
  label: string;
  ownServer: boolean;
  code: string;
  endpoint: string;
  families: Array<"v4" | "v6">;
  expected: string[];
  seen: {
    observedAt: string;
    v4?: string;
    v6?: string;
    code4?: string;
    code6?: string;
  } | null;
  validUntil: string | null;
  profiles: string[];
};

export type Exits = {
  exits: Exit[];
  /** The address the owner chose to ask, or empty. */
  verifier: string;
};

export type Service = {
  protocol: "tcp" | "udp";
  port: number;
};

export type Rule = {
  id: string;
  groupId: string;
  destination: string;
  service: Service;
  reason: string;
  expiresAt: string | null;
};

export type Exception = {
  id: string;
  domain: string;
  category: "malware" | "phishing" | "trackers" | "ads";
  expiresAt: string;
};

export type Policy = {
  revision: number;
  rules: Rule[];
  exceptions: Exception[];
  blocked: string[];
  resolver: string;
  verifier: string;
  dedicated: boolean;
  management: Service[];
  drops: Record<string, number> | null;
};

export type Filter = {
  category: "malware" | "phishing" | "trackers" | "ads";
  state: "ready" | "needs-download";
  rules: number;
  source: string;
  license: string;
  version: string;
  hash: string;
  updatedAt?: string;
};

export type Filters = {
  filters: Filter[];
  observedAt: string;
};

export type Question = {
  domain: string;
  profileId: string;
};

export type Explanation = {
  profileId: string;
  blocked: boolean;
  /** The filter that decided, own for the owner's list, or empty. */
  category: string;
  match: string;
  exceptionId: string;
  canExcept: boolean;
};

export type Resolvers = {
  resolvers: Array<{
    id: string;
    name: string;
    tlsName: string;
    policy: string;
  }>;
};

/** Each kind accepts only its own fields. */
export type ChangeRequest = {
  kind: "profile.create" | "profile.update" | "profile.delete" | "group.create" | "group.delete" | "group.profile" | "device.group" | "rule.add" | "rule.remove" | "exception.add" | "exception.remove" | "block.add" | "block.remove" | "resolver.set" | "verifier.set";
  profileId?: string;
  groupId?: string;
  deviceId?: string;
  name?: string;
  mode?: "HOME_GATEWAY" | "GATEWAY_EXIT" | "DNS_ONLY";
  exitId?: string;
  filters?: Array<"malware" | "phishing" | "trackers" | "ads">;
  combined?: boolean;
  ruleId?: string;
  /** One private address, never a range. */
  destination?: string;
  service?: Service;
  reason?: string;
  exceptionId?: string;
  domain?: string;
  category?: "malware" | "phishing" | "trackers" | "ads";
  minutes?: number;
  /** Says that a rule has no end. A rule needs this or minutes. */
  permanent?: true;
  resolverId?: string;
  url?: string;
};

export type Line = {
  path: string;
  before: string | null;
  after: string | null;
  risk: "none" | "reduces-protection" | "interrupts-traffic";
};

export type Preview = {
  changeId: string;
  kind: "profile" | "firewall-rule" | "filters" | "resolver" | "exit";
  draftHash: string;
  baseRevision: number;
  lines: Line[];
  warnings: string[];
  affectedDevices: number;
  /** The same devices by their identifiers. A change from before an update has only the number. */
  affected?: string[];
  expiresAt: string;
  needsConfirmation: boolean;
};

export type Change = {
  preview: Preview;
  stage: "previewed" | "applying" | "waiting" | "confirmed" | "rolled-back" | "failed";
  reason: string;
  /** From the helper's own clock. */
  remainingMs: number;
  appliedAt: string | null;
  settledAt: string | null;
};

export type CurrentChange = {
  change: Change | null;
};

export type Metrics = {
  window: "session" | "24h" | "7d";
  /** The usual distance between two samples. */
  resolutionSeconds: number;
  historyEnabled: boolean;
  sessionStartedAt: string | null;
  lastSampleAt: string | null;
  series: Array<{
    name: string;
    unit: string;
    labels: Record<string, string>;
    points: Array<{
      at: string;
      /** null is a gap, not zero */
      value: number | null;
    }>;
    sampleCount: number;
    available: boolean;
    reasonCode: string | null;
  }>;
  latency: {
    p50Ms: number | null;
    p95Ms: number | null;
    sampleCount: number;
    enough: boolean;
  };
  dns: {
    queries: number | null;
    blocked: number | null;
    blockedRatio: number | null;
    available: boolean;
  };
  events: Array<{
    at: string;
    code: string;
    params: Record<string, never>;
  }>;
};

export type Audit = {
  events: Array<{
    at: string;
    type: string;
    role: string;
    result: string;
    revision: number | null;
  }>;
  next: string | null;
  keptDays: number;
};

export type Settings = {
  label: string;
  auditEnabled: boolean;
  historyEnabled: boolean;
  /** Whether numbers of the past are on the disk, also when history is off. */
  historyKept: boolean;
};

export type NewSettings = {
  label?: string;
  auditEnabled?: boolean;
  historyEnabled?: boolean;
};

/** A file for cavectl restore. It holds no private key and no password. */
export type Backup = {
  sha256: string;
  backup: Record<string, unknown>;
};

export type Code = {
  purpose: "setup" | "recovery";
  code: string;
  minutes: number;
};

export type Restored = {
  preview: Preview;
  sameGateway: boolean;
  devices: number;
  /** Devices that came back without access and have to be invited again. */
  expired: number;
};

export type BackupCheck = {
  sameGateway: boolean;
  devices: number;
  /** Devices whose key this gateway does not have now, or has with another entry, name, group or address. They come back as expired unless the owner names them. */
  doubts: Array<{
    code: string;
    file: DeviceFact;
    /** Null when no device has the key now. */
    now: DeviceFact | null;
  }>;
  /** Groups and profiles that exist now and would get another name. */
  renamed: Array<{
    kind: "group" | "profile";
    now: string;
    file: string;
  }>;
};

export type DeviceFact = {
  id: string;
  name: string;
  /** The name the group has now, when it exists now. */
  group: string;
  address: string;
  /** When the access of a guest ends, else empty. */
  ends: string;
};

export type SelfCode = {
  code: string;
};

export type Self = {
  schemaVersion: 1;
  gateway: string;
  code: string;
  device: string;
  deviceCode: string;
  status: string;
  expiresAt: string | null;
  group: string;
  mode: string;
  filters: Array<"malware" | "phishing" | "trackers" | "ads">;
  combined: boolean;
  resolver: string;
  gate: "open" | "closed" | "held" | "unknown";
  verdict: Verdict | null;
  at: string;
};
