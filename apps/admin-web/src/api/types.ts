// Written by scripts/write-types.mjs from api/gateway-api.schema.json.

export type Problem = {
  schemaVersion: 1;
  reasonCode: "PERMISSION_DENIED" | "POLICY_MANAGED" | "AGENT_UNREACHABLE" | "PROFILE_UNSUPPORTED" | "STALE_REVISION" | "NO_SAFE_EXIT" | "DNS_UNAVAILABLE" | "EXIT_MISMATCH" | "VERIFIER_UNREACHABLE" | "UPDATE_REJECTED" | "RESTORE_CONFLICT" | "STORAGE_FULL" | "INVALID_REQUEST" | "NOT_FOUND" | "CONFLICT" | "BUSY" | "TIMEOUT" | "SCHEMA_UNSUPPORTED" | "NOT_IMPLEMENTED" | "INTERNAL";
  safeParams: {
    detail?: string;
  };
  retryable: boolean;
  nextAction: string | null;
};

export type Empty = Record<string, never>;

export type Identity = {
  schemaVersion: 1;
  gatewayId: string;
  label: string;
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
  passwordUntil: string;
};

export type SignedIn = {
  role: string;
  expiresAt: string;
  passwordUntil: string;
  csrfToken: string;
};

export type Finding = {
  status: "pass" | "fail" | "unknown" | "unsupported";
  code?: string;
  at?: string;
  missing?: ("ipv4" | "ipv6")[];
};

export type Check = {
  name: "tunnel" | "route" | "resolver" | "filters" | "upstream" | "ipv4" | "ipv6" | "address";
  result: Finding;
  required: boolean;
};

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
  filters: ("malware" | "phishing" | "trackers" | "ads")[];
  combined: boolean;
  inUse: boolean;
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
  replaces?: string;
  accessEndsAt: string | null;
  connected: boolean | null;
  lastHandshake: string | null;
  receivedBytes: number | null;
  sentBytes: number | null;
  inForce: boolean | null;
};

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
  modes: ({
    mode: "HOME_GATEWAY" | "GATEWAY_EXIT" | "DNS_ONLY";
    showsHomeAddress: boolean;
    needs: string[];
    filters: ("malware" | "phishing" | "trackers" | "ads")[];
    families: ("v4" | "v6")[];
  })[];
  combined: {
    needs: string[];
    exceptions: boolean;
  };
  maxProfiles: number;
  maxDevices: number;
  exceptionCategories: ("malware" | "phishing" | "trackers" | "ads")[];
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
  fingerprint: string;
};

export type NewDevice = {
  name?: string;
  groupId?: string;
  stayMinutes?: number;
  replaces?: string;
};

export type Enrollment = {
  device: Device;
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
  families: ("v4" | "v6")[];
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
  category: string;
  match: string;
  exceptionId: string;
  canExcept: boolean;
};

export type Resolvers = {
  resolvers: {
    id: string;
    name: string;
    tlsName: string;
    policy: string;
  }[];
};

export type ChangeRequest = {
  kind: "profile.create" | "profile.update" | "profile.delete" | "group.create" | "group.delete" | "group.profile" | "device.group" | "rule.add" | "rule.remove" | "exception.add" | "exception.remove" | "block.add" | "block.remove" | "resolver.set" | "verifier.set";
  profileId?: string;
  groupId?: string;
  deviceId?: string;
  name?: string;
  mode?: "HOME_GATEWAY" | "GATEWAY_EXIT" | "DNS_ONLY";
  exitId?: string;
  filters?: ("malware" | "phishing" | "trackers" | "ads")[];
  combined?: boolean;
  ruleId?: string;
  destination?: string;
  service?: Service;
  reason?: string;
  exceptionId?: string;
  domain?: string;
  category?: "malware" | "phishing" | "trackers" | "ads";
  minutes?: number;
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
  affected?: string[];
  expiresAt: string;
  needsConfirmation: boolean;
};

export type Change = {
  preview: Preview;
  stage: "previewed" | "applying" | "waiting" | "confirmed" | "rolled-back" | "failed";
  reason: string;
  remainingMs: number;
  appliedAt: string | null;
  settledAt: string | null;
};

export type CurrentChange = {
  change: Change | null;
};

export type Metrics = {
  window: "session" | "24h" | "7d";
  resolutionSeconds: number;
  historyEnabled: boolean;
  sessionStartedAt: string | null;
  lastSampleAt: string | null;
  series: ({
    name: string;
    unit: string;
    labels: Record<string, string>;
    points: ({
      at: string;
      value: number | null;
    })[];
    sampleCount: number;
    available: boolean;
    reasonCode: string | null;
  })[];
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
  events: {
    at: string;
    code: string;
    params: Record<string, never>;
  }[];
};

export type Audit = {
  events: ({
    at: string;
    type: string;
    role: string;
    result: string;
    revision: number | null;
  })[];
  next: string | null;
  keptDays: number;
};

export type Settings = {
  label: string;
  auditEnabled: boolean;
  historyEnabled: boolean;
  historyKept: boolean;
};

export type NewSettings = {
  label?: string;
  auditEnabled?: boolean;
  historyEnabled?: boolean;
};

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
  expired: number;
};

export type BackupCheck = {
  sameGateway: boolean;
  devices: number;
  doubts: ({
    code: string;
    file: DeviceFact;
    now: DeviceFact | null;
  })[];
  renamed: ({
    kind: "group" | "profile";
    now: string;
    file: string;
  })[];
};

export type DeviceFact = {
  id: string;
  name: string;
  group: string;
  address: string;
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
  filters: ("malware" | "phishing" | "trackers" | "ads")[];
  combined: boolean;
  resolver: string;
  gate: "open" | "closed" | "held" | "unknown";
  verdict: Verdict | null;
  at: string;
};
