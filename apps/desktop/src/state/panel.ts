import type { Exit, Operation, Profile, Snapshot } from "@cavevpn/contracts";
import { asksStrict, cannotPause, strictLacks } from "./abilities";
import { isConfirmed, type AgentState } from "./agent";
import { ACTIVE_STATES, allows, carryingExit, carryingGateway, defaultExit, exitInPlace, isBroken, mismatches, needsIp, runningOperation, usesTunnel, type Mismatch } from "./connection";
import { gapOf, takesExit, viaGateway, type Gap } from "./route";
import { waitsForPermission } from "./status";

export type ActionId =
  | "add-exit"
  | "enable-filters"
  | "disable-filters"
  | "connect"
  | "connect-unverified"
  | "switch"
  | "apply-profile"
  | "clear-selection"
  | "disconnect"
  | "cancel"
  | "resume"
  | "retry"
  | "retry-link"
  | "recovery"
  | "choose-exit"
  | "open-devices"
  | "open-profile"
  | "wait";

/** What the connection panel shows. Made from data only, so every case has a test. */
export interface Panel {
  kind: "offline" | "empty" | "filters" | "ready" | "choose" | "gateway" | "moving" | "permission" | "active" | "change" | "blocked" | "unsure" | "paused";
  main: { action: ActionId; enabled: boolean };
  others: ActionId[];
  profile: Profile | null;
  /** The exit that the main action would use. A way through the gateway has none. */
  chosen: Exit | null;
  /** Only for a profile that goes through the gateway: what this computer calls it, and why the way is not there. */
  gateway: { label: string | null; gap: Gap | null } | null;
  /** The exit that the person picked does not exist any more. */
  gone: boolean;
  /** Only while a place without an exit of its own is picked. The main action then stays inside that place. */
  place: { id: string; exits: number; missing: Mismatch[] } | null;
  /** The exit that carries traffic now. Only from a confirmed snapshot. */
  active: Exit | null;
  /** The exit that the service is on its way to. */
  target: Exit | null;
  /** The same two in one word each: the exit, or the gateway where the way goes through it. */
  through: string | null;
  towards: string | null;
  activeProfile: Profile | null;
  operation: Operation | null;
  mismatches: Mismatch[];
  /** What this computer lacks for the profile. With such a profile nothing starts, and nothing weaker takes its place. */
  lacks: readonly string[];
  /** The profile in force keeps the Internet closed until its protection is back. */
  strict: boolean;
  /** Pause is offered only when the profile itself allows traffic without the VPN. */
  canPause: boolean;
}

export interface PanelInput {
  agent: Pick<AgentState, "link" | "snapshot" | "operations" | "exits" | "profiles" | "gateway" | "capabilities" | "service" | "last">;
  /** What the person picked, by ID. */
  profile: Profile | null;
  exitId: string | null;
  /** A country or a city, with the exits that are in it. An exit that was picked itself comes first. */
  place?: { id: string; exitIds: readonly string[] } | null;
  now: number;
}

/** What the service calls the missing address of the one that says the public IP. */
export const NO_VERIFIER = "exit-ip-verifier";

const byId = <T, K extends keyof T>(items: readonly T[] | null, key: K, id: T[K] | null): T | null => (id === null ? null : (items?.find((item) => item[key] === id) ?? null));

/** After an attempt that failed, "try again" means the same exit and not the usual one. */
function attemptedExit(snapshot: Snapshot | null): string | null {
  if (!snapshot) return null;
  const failed = snapshot.operation?.result === "error" || snapshot.state === "BLOCKED" || snapshot.state === "ERROR";
  return failed ? (snapshot.requestedExitId ?? snapshot.activeExitId) : null;
}

export function panelOf({ agent, profile, exitId, place = null, now }: PanelInput): Panel {
  const exits = agent.exits.data ?? [];
  const snapshot: Snapshot | null = isConfirmed(agent) ? agent.snapshot : null;
  const named = takesExit(profile);
  const here = place && exitId === null && named ? exits.filter((exit) => place.exitIds.includes(exit.exitId)) : null;
  const usual = (): Exit | null => {
    if (!profile) return null;
    const all = here ?? exits;
    const again = (id: string | null): Exit | null => {
      const exit = byId(all, "exitId", id);
      return exit && (here ? mismatches(exit, profile, now).length === 0 : allows(exit, profile, now)) ? exit : null;
    };
    // The preferred exit of the profile gives way only to one that the person picked.
    const goesOn = agent.last?.picked || !byId(all, "exitId", profile.preferredExitId);
    return again(attemptedExit(snapshot)) ?? (goesOn ? again(agent.last?.exitId ?? null) : null) ?? (here ? exitInPlace(here, profile, now) : defaultExit(exits, profile, now));
  };
  // One that the person picked stays on the screen, also when the profile takes none. Then the panel says so.
  const chosen = !usesTunnel(profile) ? null : exitId === null ? usual() : byId(exits, "exitId", exitId);
  // What stops every exit of the place. When one of them would do, nothing is missing.
  const reasons = here && profile ? here.map((exit) => mismatches(exit, profile, now)) : [];
  const missing = reasons.every((found) => found.length > 0) ? [...new Set(reasons.flat())] : [];
  const activeProfile = snapshot ? byId(agent.profiles.data, "profileId", snapshot.activeProfileId) : null;
  const requestedProfile = snapshot ? byId(agent.profiles.data, "profileId", snapshot.requestedProfileId) : null;
  const active = byId(exits, "exitId", carryingExit(agent));
  const target = byId(exits, "exitId", snapshot?.requestedExitId ?? null);
  const binding = agent.gateway.data?.binding ?? null;
  const gatewayOf = (p: Profile | null): string | null => (binding && viaGateway(p) && binding.gatewayId === p?.gatewayId ? binding.label : null);
  const gap = gapOf(profile, agent.gateway);
  const base: Panel = {
    kind: "ready",
    main: { action: "connect", enabled: true },
    others: [],
    profile,
    chosen,
    gateway: viaGateway(profile) ? { label: gap === "other" ? null : (binding?.label ?? null), gap } : null,
    gone: exitId !== null && agent.exits.data !== null && byId(exits, "exitId", exitId) === null,
    place: here && place ? { id: place.id, exits: here.length, missing } : null,
    active,
    target,
    through: active?.label ?? (carryingGateway(agent) ? gatewayOf(activeProfile) : null),
    towards: target?.label ?? gatewayOf(requestedProfile),
    activeProfile,
    operation: runningOperation(agent),
    mismatches: profile && chosen ? mismatches(chosen, profile, now) : [],
    // Before the service has said what it can do, it refuses by itself.
    lacks: [...(asksStrict(profile) ? (strictLacks(agent.capabilities.data) ?? []) : []), ...(needsIp(profile) && agent.service.data?.preferences.exitIpVerifierUrl === null ? [NO_VERIFIER] : [])],
    strict: asksStrict(snapshot ? byId(agent.profiles.data, "profileId", snapshot.requestedProfileId ?? snapshot.activeProfileId) : null),
    canPause: snapshot !== null && ACTIVE_STATES.includes(snapshot.state) && !isBroken(snapshot) && activeProfile !== null && !cannotPause(activeProfile),
  };

  const fits = base.mismatches.length === 0 && base.lacks.length === 0 && gap === null;
  // Without the gateway there is nothing to connect to. The way to it is on another page, so the main action leads there.
  const toGateway: Panel["main"] | null = gap === null || gap === "unread" ? null : { action: gap === "other" ? "open-profile" : "open-devices", enabled: true };

  if (!snapshot) {
    return agent.link === "connecting" || agent.link === "ready"
      ? { ...base, kind: "offline", main: { action: "wait", enabled: false } }
      : { ...base, kind: "offline", main: { action: "retry-link", enabled: true }, others: ["recovery"] };
  }

  // After a restart the service first looks whether the block still holds. To
  // cancel that would leave the Internet closed, so the way out is to disconnect.
  const recovering: Panel = { ...base, kind: "moving", main: { action: "disconnect", enabled: true }, others: ["recovery"] };
  if (snapshot.state === "RECOVERING" && base.operation?.type === "connect") return recovering;

  if (base.operation) {
    const stoppable = base.operation.type !== "disconnect" && base.operation.type !== "recovery-restore" && base.operation.stage !== "COMMITTING";
    return { ...base, kind: waitsForPermission(base.operation) ? "permission" : "moving", main: { action: stoppable ? "cancel" : "wait", enabled: stoppable } };
  }

  switch (snapshot.state) {
    case "RECOVERING":
      return recovering;
    case "CONNECTING":
    case "CHECKING":
      // The service works on its own here, for example after standby. Nobody has to wait for it to be able to leave.
      return { ...base, kind: "moving", main: { action: "disconnect", enabled: true } };
    case "DISCONNECTING":
      return { ...base, kind: "moving", main: { action: "wait", enabled: false } };
    case "BLOCKED":
      return { ...base, kind: "blocked", main: { action: "retry", enabled: Boolean(snapshot.requestedProfileId ?? snapshot.activeProfileId ?? profile) }, others: ["recovery", "disconnect"] };
    case "ERROR":
      return { ...base, kind: "unsure", main: { action: "retry", enabled: Boolean(snapshot.requestedProfileId ?? snapshot.activeProfileId ?? profile) }, others: ["recovery", "disconnect"] };
    case "PAUSED":
      return { ...base, kind: "paused", main: { action: "resume", enabled: true }, others: ["disconnect"] };
    case "HOME_ACTIVE":
    case "EXIT_ACTIVE":
    case "DEGRADED": {
      const otherProfile = profile !== null && snapshot.activeProfileId !== null && profile.profileId !== snapshot.activeProfileId;
      const otherExit = chosen !== null && exitId !== null && chosen.exitId !== snapshot.activeExitId;
      const change: Panel = { ...base, kind: "change", canPause: false };
      if (otherProfile && !named && !chosen) return { ...change, main: toGateway ?? { action: "apply-profile", enabled: fits }, others: ["clear-selection"] };
      if (otherExit || (otherProfile && chosen)) {
        return { ...change, main: { action: otherProfile ? "apply-profile" : "switch", enabled: fits }, others: ["clear-selection"] };
      }
      if (otherProfile) return { ...change, main: { action: "choose-exit", enabled: true }, others: ["clear-selection"] };
      return { ...base, kind: "active", main: { action: "disconnect", enabled: true } };
    }
    case "OFF":
    case "LOCAL_FILTERS":
      break;
  }

  const filtersOn = snapshot.state === "LOCAL_FILTERS";
  if (profile && !usesTunnel(profile)) return { ...base, kind: "filters", main: { action: filtersOn ? "disable-filters" : "enable-filters", enabled: true } };
  // Only the service that says the address is silent. The exit itself may be right, and that is for the person to decide.
  const silent = fits && needsIp(profile) && snapshot.operation?.result === "error" && snapshot.operation.reasonCode === "VERIFIER_UNREACHABLE";
  const others: ActionId[] = [...(silent ? (["connect-unverified"] as const) : []), ...(filtersOn ? (["disable-filters"] as const) : [])];
  if (base.gateway) {
    const lead = chosen ? null : toGateway;
    return { ...base, kind: lead ? "gateway" : "ready", main: lead ?? { action: "connect", enabled: fits }, others };
  }
  // An unread list is not an empty one.
  if (agent.exits.data === null) return { ...base, main: { action: "connect", enabled: false }, others };
  if (exits.length === 0) {
    // Where filters cannot run there is no profile for them, and the button would lead nowhere.
    const canFilter = agent.profiles.data?.some((p) => !usesTunnel(p)) ?? false;
    return { ...base, kind: "empty", main: { action: "add-exit", enabled: true }, others: filtersOn ? ["disable-filters"] : canFilter ? ["enable-filters"] : [] };
  }
  if (!profile || !chosen) return { ...base, kind: "choose", main: { action: "choose-exit", enabled: true }, others: filtersOn ? ["disable-filters"] : [] };
  return { ...base, main: { action: "connect", enabled: fits }, others };
}
