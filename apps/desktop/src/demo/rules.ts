import type { Exit, Profile } from "@cavevpn/contracts";
import { takesExit, viaGateway } from "../state/route";

/**
 * Two wishes in one profile that cannot both be kept, with the field that is in
 * the way. The words and their order are those of the service, and one file
 * plays both, so that the demo never allows more than it.
 */
export function contradiction(p: Profile): [field: keyof Profile, rule: string] | null {
  const local = p.routingMode === "LOCAL_FILTER";
  const direct = takesExit(p);
  const gateway = viaGateway(p);
  const combined = p.preset === "combined";
  if (local && p.failureMode === "strict") return ["failureMode", "STRICT_NEEDS_TUNNEL"];
  if ((local && p.dnsPolicy !== "local-filter") || (direct && p.dnsPolicy === "gateway") || (gateway && p.dnsPolicy !== "gateway")) return ["dnsPolicy", "DNS_DOES_NOT_FIT_ROUTE"];
  if (local && p.preset !== "none") return ["preset", "PRESET_NEEDS_TUNNEL"];
  if (p.routingMode === "HOME_GATEWAY" && combined) return ["preset", "COMBINED_NEEDS_EXIT"];
  if (gateway && !p.gatewayId) return ["gatewayId", "GATEWAY_MISSING"];
  if (!gateway && p.gatewayId) return ["gatewayId", "GATEWAY_DOES_NOT_FIT_ROUTE"];
  if (combined && p.failureMode !== "strict") return ["failureMode", "COMBINED_IS_STRICT"];
  if (combined && p.lanAccess) return ["lanAccess", "COMBINED_HAS_NO_LAN"];
  if (combined && direct && p.dnsPolicy !== "local-filter") return ["dnsPolicy", "COMBINED_NEEDS_FILTERS"];
  return null;
}

/** The exits that a profile names have to be there, and the preferred one has to be allowed. */
export function exitProblem(p: Profile, exits: readonly Exit[]): "unknown" | "not-allowed" | null {
  if (p.preferredExitId && p.allowedExitIds.length && !p.allowedExitIds.includes(p.preferredExitId)) return "not-allowed";
  return [...p.allowedExitIds, ...(p.preferredExitId ? [p.preferredExitId] : [])].every((id) => exits.some((e) => e.exitId === id)) ? null : "unknown";
}

/** The part of a profile that decides what is protected. While it is in use, that changes only after a review. */
export function protects({ displayName: _name, revision: _revision, managed: _managed, autoConnect, ...rest }: Profile): string {
  // The networks count only where the local network is open in them.
  const kept = { ...rest, trustedNetworkIds: rest.lanAccess ? autoConnect.trustedNetworkIds : null };
  return JSON.stringify(Object.entries(kept).filter(([, value]) => value !== null && value !== undefined && value !== false).sort(([a], [b]) => (a < b ? -1 : 1)));
}
