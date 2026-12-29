import type { Exit, GatewayBinding, Profile } from "@cavevpn/contracts";
import { asksStrict } from "./abilities";
import { usesTunnel } from "./connection";
import { takesExit, viaGateway, type Gap } from "./route";

export type ProfileField = "displayName" | "routingMode" | "dnsPolicy" | "failureMode" | "preferredExitId" | "lanAccess" | "blockWithoutExitIp";
export type Issue = "name" | "gateway" | "gateway-pending" | "gateway-ended" | "gateway-other" | "dns-gateway" | "dns-route" | "dns-combined" | "dns-tunnel" | "dns-tunnel-local" | "exit" | "exit-allowed" | "combined" | "movie" | "strict" | "strict-tunnel";

/**
 * Each problem belongs to one field, so it is shown next to that field. The
 * service refuses the same pairs of settings, so none of them gets that far.
 * `lacks` is what the computer has not got for strict protection. A profile that
 * asks for it stays as it is until the person changes it. `gap` is what stops
 * the way through the gateway.
 */
export function profileIssues(profile: Profile, exits: readonly Exit[], gap: Gap | null, lacks: readonly string[] | null): Partial<Record<ProfileField, Issue>> {
  const issues: Partial<Record<ProfileField, Issue>> = {};
  const exit = exits.find((e) => e.exitId === profile.preferredExitId) ?? null;
  const home = viaGateway(profile);
  if (!profile.displayName.trim()) issues.displayName = "name";
  if (gap) issues.routingMode = gap === "none" || gap === "unread" ? "gateway" : `gateway-${gap}`;
  if (profile.preset === "combined" && (profile.routingMode === "LOCAL_FILTER" || profile.routingMode === "HOME_GATEWAY")) issues.routingMode ??= "combined";
  if (profile.preset === "movie" && !usesTunnel(profile)) issues.routingMode ??= "movie";
  if (asksStrict(profile) && lacks?.length) issues.failureMode = "strict";
  else if (profile.failureMode === "strict" && !usesTunnel(profile)) issues.failureMode = "strict-tunnel";
  if (home && profile.dnsPolicy !== "gateway") issues.dnsPolicy = "dns-route";
  if (profile.dnsPolicy === "gateway" && !home) issues.dnsPolicy = "dns-gateway";
  if (profile.dnsPolicy === "tunnel" && !usesTunnel(profile)) issues.dnsPolicy = "dns-tunnel-local";
  if (takesExit(profile)) {
    if (profile.preset === "combined" && profile.dnsPolicy !== "local-filter") issues.dnsPolicy ??= "dns-combined";
    if (profile.dnsPolicy === "tunnel" && exit && !exit.providesDns) issues.dnsPolicy ??= "dns-tunnel";
    if (profile.preferredExitId && !exit) issues.preferredExitId = "exit";
    else if (exit && profile.allowedExitIds.length > 0 && !profile.allowedExitIds.includes(exit.exitId)) issues.preferredExitId = "exit-allowed";
  }
  return issues;
}

/** Combined protection fixes these. The editor shows them locked, and saving writes them. */
export const COMBINED_LOCKS = { failureMode: "strict", lanAccess: false, blockWithoutExitIp: true } as const satisfies Partial<Profile>;

/** Who can answer names on a route. Where only one can, there is nothing to choose. */
export const dnsOf = (profile: Pick<Profile, "routingMode" | "preset">): readonly Profile["dnsPolicy"][] =>
  viaGateway(profile) ? ["gateway"] : takesExit(profile) && profile.preset !== "combined" ? ["local-filter", "tunnel"] : ["local-filter"];

/** On these routes websites see an address that this computer can compare with the expected one. */
export const showsExitIp = (profile: Pick<Profile, "routingMode">): boolean => takesExit(profile) || profile.routingMode === "GATEWAY_EXIT";

/** What the route and the type leave no choice about. */
function fitted(profile: Profile): Profile {
  const dns = dnsOf(profile);
  return {
    ...profile,
    ...(dns.includes(profile.dnsPolicy) ? {} : { dnsPolicy: dns.at(-1)! }),
    ...(takesExit(profile) ? {} : { preferredExitId: null, allowedExitIds: [] }),
    ...(profile.preset === "combined" ? COMBINED_LOCKS : showsExitIp(profile) ? {} : { blockWithoutExitIp: false }),
  };
}

/** Movie changes how often things are measured. It never changes a safety field. */
export const withPreset = (profile: Profile, preset: Profile["preset"]): Profile => fitted({ ...profile, preset });

/**
 * Another route. A way through the gateway belongs to the gateway that this
 * computer has joined, and no other way names one. Back on the route that is
 * saved, everything that depends on it is again as it was saved.
 */
export function withRoute(profile: Profile, routingMode: Profile["routingMode"], binding: GatewayBinding | null, saved: Profile): Profile {
  if (routingMode === saved.routingMode) {
    const { dnsPolicy, preferredExitId, allowedExitIds, blockWithoutExitIp = false, gatewayId = null } = saved;
    return fitted({ ...profile, routingMode, dnsPolicy, preferredExitId, allowedExitIds, blockWithoutExitIp, gatewayId });
  }
  return fitted({ ...profile, routingMode, gatewayId: viaGateway({ routingMode }) ? (binding?.gatewayId ?? null) : null });
}

/** A field that is not there says the same as one that is empty or off. */
export function sameProfile(a: Profile, b: Profile): boolean {
  const plain = (p: Profile): string => JSON.stringify(Object.entries(p).filter(([, value]) => value !== null && value !== undefined && value !== false).sort(([x], [y]) => (x < y ? -1 : 1)));
  return plain(a) === plain(b);
}
