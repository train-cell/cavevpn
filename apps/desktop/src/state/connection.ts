import type { Exit, Operation, Profile, Snapshot } from "@cavevpn/contracts";
import { isConfirmed, type AgentState } from "./agent";
import { gapOf, takesExit, viaGateway } from "./route";

/** Why an exit cannot be used with a profile. Each one has a text. */
export type Mismatch = "disabled" | "expired" | "not-allowed" | "takes-no-exit" | "no-dns" | "no-expected-ip";

export const usesTunnel = (profile: Pick<Profile, "routingMode"> | null | undefined): boolean => Boolean(profile && profile.routingMode !== "LOCAL_FILTER");

/** Nothing leaves before the public address was seen. That needs a service that says it, on every route. */
export const needsIp = (profile: Pick<Profile, "preset" | "blockWithoutExitIp"> | null | undefined): boolean => profile?.blockWithoutExitIp === true || profile?.preset === "combined";

/** Everything that stops this pair. The agent checks again before it connects. */
export function mismatches(exit: Exit, profile: Profile, now: number): Mismatch[] {
  if (!takesExit(profile)) return ["takes-no-exit"];
  const found: Mismatch[] = [];
  if (!exit.enabled) found.push("disabled");
  if (exit.validUntil && Date.parse(exit.validUntil) <= now) found.push("expired");
  if (profile.allowedExitIds.length > 0 && !profile.allowedExitIds.includes(exit.exitId)) found.push("not-allowed");
  if (profile.dnsPolicy === "tunnel" && !exit.providesDns) found.push("no-dns");
  // Without an address to compare with, no answer could be right. The service refuses it also when the person would go on without the check.
  if (needsIp(profile) && exit.exitIpStatus === "not-configured") found.push("no-expected-ip");
  return found;
}

const PASSING: readonly Mismatch[] = ["disabled", "expired", "no-expected-ip"];
/** The profile accepts the exit. One that cannot be used only for now stays the answer, and the panel says why. */
export const allows = (exit: Exit, profile: Profile, now: number): boolean => mismatches(exit, profile, now).every((one) => PASSING.includes(one));

/**
 * The exit that one press should use when nothing was used or chosen yet:
 * the one of the profile, then the one the agent recommends, then the only one,
 * also with what it lacks, because there is no other to choose.
 * Without any of these the person chooses. Nothing is guessed. A preferred exit
 * that cannot be used now is still the answer: the reason is said, and no exit
 * in another country takes its place.
 */
export function defaultExit(exits: readonly Exit[], profile: Profile | null, now: number): Exit | null {
  if (!profile || !takesExit(profile)) return null;
  const preferred = exits.find((exit) => exit.exitId === profile.preferredExitId);
  if (preferred) return preferred;
  const usable = exits.filter((exit) => mismatches(exit, profile, now).length === 0);
  return recommended(usable) ?? (usable.length === 1 ? usable[0]! : exits.length === 1 ? exits[0]! : null);
}

/** The same inside one place that the person chose: the best there, or the only one with what it lacks. */
export function exitInPlace(exits: readonly Exit[], profile: Profile | null, now: number): Exit | null {
  if (!profile || !takesExit(profile)) return null;
  const usable = exits.filter((exit) => mismatches(exit, profile, now).length === 0);
  const ranked = usable.filter((exit) => exit.rank !== null).sort((a, b) => a.rank! - b.rank!);
  return usable.find((exit) => exit.exitId === profile.preferredExitId) ?? ranked[0] ?? (usable.length === 1 ? usable[0]! : exits.length === 1 ? exits[0]! : null);
}

/** Only the agent ranks exits, because only it has measured them. */
export function recommended(exits: readonly Exit[]): Exit | null {
  return exits.find((exit) => exit.rank === 1) ?? null;
}

export function defaultProfile(state: Pick<AgentState, "profiles" | "exits" | "gateway" | "snapshot">, remembered: string | null, now: number): Profile | null {
  const profiles = state.profiles.data ?? [];
  const byId = (id: string | null | undefined): Profile | undefined => profiles.find((p) => p.profileId === id);
  const running = byId(state.snapshot?.requestedProfileId) ?? byId(state.snapshot?.activeProfileId);
  if (running) return running;
  const last = byId(remembered);
  if (last) return last;
  const exits = state.exits.data ?? [];
  // Without any exit the panel still speaks about one, and offers the filters apart from it.
  const works = (p: Profile): boolean => {
    if (viaGateway(p)) return gapOf(p, state.gateway) === null;
    const exit = defaultExit(exits, p, now);
    return exit !== null && mismatches(exit, p, now).length === 0;
  };
  return profiles.find(works) ?? profiles.find(takesExit) ?? profiles.find(usesTunnel) ?? profiles[0] ?? null;
}

const CONNECTION_TYPES: readonly Operation["type"][] = ["connect", "disconnect", "switch", "pause", "resume", "recovery-restore"];

/** What was last asked of the connection, with its newest stage. The console names the same one. */
export function newestOperation(state: Pick<AgentState, "link" | "snapshot" | "operations">): Operation | null {
  if (!isConfirmed(state)) return null;
  const own = state.snapshot.operation;
  return own ? (state.operations[own.operationId] ?? own) : null;
}

/** The same while it is still running. */
export function runningOperation(state: Pick<AgentState, "link" | "snapshot" | "operations">): Operation | null {
  const newest = newestOperation(state);
  return newest && newest.result === "pending" && CONNECTION_TYPES.includes(newest.type) ? newest : null;
}

export const ACTIVE_STATES: readonly Snapshot["state"][] = ["HOME_ACTIVE", "EXIT_ACTIVE", "DEGRADED"];
/**
 * An own server that has never answered. The usual reason is that nobody
 * confirmed its setup in time, so the server went back to its earlier state.
 */
export const neverAnswered = (exit: Exit): boolean => exit.kind === "own-server" && exit.rttMs === null && !["verified", "observed"].includes(exit.exitIpStatus);

/** The exit that carries traffic now. Never while paused, blocked or unconfirmed. */
export const carryingExit = (state: Pick<AgentState, "link" | "snapshot">): string | null => (isConfirmed(state) && ACTIVE_STATES.includes(state.snapshot.state) ? state.snapshot.activeExitId : null);

/** The gateway that carries traffic now, when the way goes through one. It has no exit that this computer knows. */
export function carryingGateway(state: Pick<AgentState, "link" | "snapshot" | "profiles">): string | null {
  if (!isConfirmed(state) || !ACTIVE_STATES.includes(state.snapshot.state)) return null;
  const active = state.profiles.data?.find((p) => p.profileId === state.snapshot!.activeProfileId);
  return viaGateway(active) ? (active?.gatewayId ?? null) : null;
}

/**
 * A check that failed and that the connection cannot do without. The service
 * works on it by itself then, and until that is over it refuses a pause.
 */
export function isBroken(snapshot: Snapshot): boolean {
  const failed = (check: Snapshot["evidence"][number]["check"]): boolean => snapshot.evidence.some((e) => e.check === check && e.status === "fail");
  const { egressV4, egressV6 } = snapshot.checks;
  return failed("tunnel") || failed("route") || failed("dns") || ((egressV4 === "fail" || egressV6 === "fail") && egressV4 !== "pass" && egressV6 !== "pass");
}

/** The tunnel works, and nobody can tell whether something goes beside it. A guard that is known not to hold is another matter. */
export const isUpUnproven = (snapshot: Snapshot): boolean =>
  (snapshot.state === "DEGRADED" || snapshot.state === "ERROR") && snapshot.reasonCode === "BLOCK_NOT_CONFIRMED" && snapshot.activeProfileId !== null && snapshot.checks.block === "unknown" && snapshot.checks.tunnel === "pass" && !isBroken(snapshot);

export const MOVING_STATES: readonly Snapshot["state"][] = ["CONNECTING", "CHECKING", "DISCONNECTING", "RECOVERING"];

/** Local proof that has run out and that the agent has not renewed. */
export function expiredEvidence(snapshot: Snapshot, now: number): Snapshot["evidence"] {
  return snapshot.evidence.filter((e) => e.status === "pass" && e.check !== "exitIp" && e.expiresAt !== null && Date.parse(e.expiresAt) < now);
}

/**
 * What a check that passed still has to say, for example that nothing leaks but
 * the exit has not answered yet. Only a pass without such a note is green.
 */
export function noteOnPass(snapshot: Snapshot, check: Snapshot["evidence"][number]["check"]): string | null {
  const proof = snapshot.evidence.find((e) => e.check === check);
  return proof?.status === "pass" ? (proof.reasonCode ?? null) : null;
}

/** Time of the oldest local proof that still holds. That is how fresh the whole state is. */
export function lastProof(snapshot: Snapshot): string | null {
  const times = snapshot.evidence.filter((e) => e.status === "pass" && e.checkedAt !== null).map((e) => e.checkedAt!);
  return times.length ? times.reduce((a, b) => (Date.parse(a) < Date.parse(b) ? a : b)) : null;
}
