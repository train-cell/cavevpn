import type { Exit, Operation, Profile, Snapshot } from "@cavevpn/contracts";
import { isConfirmed, type AgentState } from "./agent";
import { ACTIVE_STATES, carryingExit, defaultExit, mismatches, runningOperation, usesTunnel, type Mismatch } from "./connection";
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
  | "wait";

/** What the connection panel shows. Made from data only, so every case has a test. */
export interface Panel {
  kind: "offline" | "empty" | "filters" | "ready" | "choose" | "moving" | "permission" | "active" | "change" | "blocked" | "unsure" | "paused";
  main: { action: ActionId; enabled: boolean };
  others: ActionId[];
  profile: Profile | null;
  /** The exit that the main action would use. */
  chosen: Exit | null;
  /** The exit that carries traffic now. Only from a confirmed snapshot. */
  active: Exit | null;
  activeProfile: Profile | null;
  operation: Operation | null;
  mismatches: Mismatch[];
  /** Pause is offered only when the profile itself allows traffic without the VPN. */
  canPause: boolean;
}

export interface PanelInput {
  agent: Pick<AgentState, "link" | "snapshot" | "operations" | "exits" | "profiles">;
  /** What the person picked, by ID. */
  profile: Profile | null;
  exitId: string | null;
  now: number;
}

const byId = <T, K extends keyof T>(items: readonly T[] | null, key: K, id: T[K] | null): T | null => (id === null ? null : (items?.find((item) => item[key] === id) ?? null));

/** After an attempt that failed, "try again" means the same exit and not the usual one. */
function attemptedExit(snapshot: Snapshot | null): string | null {
  if (!snapshot) return null;
  const failed = snapshot.operation?.result === "error" || snapshot.state === "BLOCKED" || snapshot.state === "ERROR";
  return failed ? (snapshot.requestedExitId ?? snapshot.activeExitId) : null;
}

export function panelOf({ agent, profile, exitId, now }: PanelInput): Panel {
  const exits = agent.exits.data ?? [];
  const snapshot: Snapshot | null = isConfirmed(agent) ? agent.snapshot : null;
  const tunnel = usesTunnel(profile);
  const chosen = tunnel ? (byId(exits, "exitId", exitId) ?? (exitId === null ? (byId(exits, "exitId", attemptedExit(snapshot)) ?? defaultExit(exits, profile, now)) : null)) : null;
  const activeProfile = snapshot ? byId(agent.profiles.data, "profileId", snapshot.activeProfileId) : null;
  const base: Panel = {
    kind: "ready",
    main: { action: "connect", enabled: true },
    others: [],
    profile,
    chosen,
    active: byId(exits, "exitId", carryingExit(agent)),
    activeProfile,
    operation: runningOperation(agent),
    mismatches: profile && chosen ? mismatches(chosen, profile, now) : [],
    canPause: snapshot !== null && ACTIVE_STATES.includes(snapshot.state) && activeProfile?.failureMode === "manual" && activeProfile.preset !== "combined",
  };

  if (!snapshot) {
    return agent.link === "connecting" || agent.link === "ready"
      ? { ...base, kind: "offline", main: { action: "wait", enabled: false } }
      : { ...base, kind: "offline", main: { action: "retry-link", enabled: true }, others: ["recovery"] };
  }

  if (base.operation) {
    const stoppable = base.operation.type !== "disconnect" && base.operation.type !== "recovery-restore" && base.operation.stage !== "COMMITTING";
    return { ...base, kind: waitsForPermission(base.operation) ? "permission" : "moving", main: { action: stoppable ? "cancel" : "wait", enabled: stoppable } };
  }

  switch (snapshot.state) {
    case "CONNECTING":
    case "CHECKING":
    case "DISCONNECTING":
    case "RECOVERING":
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
      if (otherProfile && !tunnel) return { ...change, main: { action: "apply-profile", enabled: true }, others: ["clear-selection"] };
      if (otherExit || (otherProfile && chosen)) {
        return { ...change, main: { action: otherProfile ? "apply-profile" : "switch", enabled: base.mismatches.length === 0 }, others: ["clear-selection"] };
      }
      if (otherProfile) return { ...change, main: { action: "choose-exit", enabled: true }, others: ["clear-selection"] };
      return { ...base, kind: "active", main: { action: "disconnect", enabled: true } };
    }
    case "OFF":
    case "LOCAL_FILTERS":
      break;
  }

  const filtersOn = snapshot.state === "LOCAL_FILTERS";
  if (profile && !tunnel) return { ...base, kind: "filters", main: { action: filtersOn ? "disable-filters" : "enable-filters", enabled: true } };
  const others: ActionId[] = filtersOn ? ["disable-filters"] : [];
  // An unread list is not an empty one.
  if (agent.exits.data === null) return { ...base, main: { action: "connect", enabled: false }, others };
  if (exits.length === 0) return { ...base, kind: "empty", main: { action: "add-exit", enabled: true }, others: filtersOn ? others : ["enable-filters"] };
  if (!profile || !chosen) return { ...base, kind: "choose", main: { action: "choose-exit", enabled: true }, others };
  const unverified = profile.blockWithoutExitIp === true && chosen.exitIpStatus === "not-configured";
  return { ...base, main: { action: unverified ? "connect-unverified" : "connect", enabled: base.mismatches.length === 0 }, others };
}
