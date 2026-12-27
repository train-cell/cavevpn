import type { Exit, GatewayBinding, Profile } from "@cavevpn/contracts";
import { usesTunnel } from "./connection";

export type ProfileField = "displayName" | "routingMode" | "dnsPolicy" | "failureMode" | "preferredExitId" | "lanAccess" | "blockWithoutExitIp";
export type Issue = "name" | "gateway" | "dns-gateway" | "dns-no-gateway" | "dns-tunnel" | "dns-tunnel-local" | "exit" | "exit-allowed" | "exit-gateway" | "exit-external" | "combined";

/** Each problem belongs to one field, so it is shown next to that field. */
export function profileIssues(profile: Profile, exits: readonly Exit[], gateway: GatewayBinding | null): Partial<Record<ProfileField, Issue>> {
  const issues: Partial<Record<ProfileField, Issue>> = {};
  const exit = exits.find((e) => e.exitId === profile.preferredExitId) ?? null;
  const viaGateway = profile.routingMode === "HOME_GATEWAY" || profile.routingMode === "GATEWAY_EXIT";
  if (!profile.displayName.trim()) issues.displayName = "name";
  if (viaGateway && gateway?.status !== "active") issues.routingMode = "gateway";
  if (profile.preset === "combined" && (profile.routingMode === "LOCAL_FILTER" || profile.routingMode === "HOME_GATEWAY")) issues.routingMode ??= "combined";
  if (profile.dnsPolicy === "gateway" && !viaGateway) issues.dnsPolicy = "dns-gateway";
  if (profile.dnsPolicy === "tunnel" && !usesTunnel(profile)) issues.dnsPolicy = "dns-tunnel-local";
  if (profile.dnsPolicy === "tunnel" && exit && !exit.providesDns) issues.dnsPolicy = "dns-tunnel";
  if (usesTunnel(profile)) {
    if (profile.preferredExitId && !exit) issues.preferredExitId = "exit";
    else if (exit && profile.allowedExitIds.length > 0 && !profile.allowedExitIds.includes(exit.exitId)) issues.preferredExitId = "exit-allowed";
    else if (exit && profile.routingMode === "HOME_GATEWAY" && exit.kind !== "home-gateway") issues.preferredExitId = "exit-gateway";
    else if (exit && profile.routingMode !== "HOME_GATEWAY" && exit.kind === "home-gateway") issues.preferredExitId = "exit-external";
  }
  return issues;
}

/** Combined protection fixes these. The editor shows them locked, and saving writes them. */
export const COMBINED_LOCKS = { failureMode: "strict", lanAccess: false, blockWithoutExitIp: true } as const satisfies Partial<Profile>;

/** Movie changes how often things are measured. It never changes a safety field. */
export function withPreset(profile: Profile, preset: Profile["preset"]): Profile {
  return preset === "combined" ? { ...profile, preset, ...COMBINED_LOCKS } : { ...profile, preset };
}

/** Fields that only exist on this side of the wire never leave it. */
export function sameProfile(a: Profile, b: Profile): boolean {
  const plain = (p: Profile): string => JSON.stringify(Object.entries(p).sort(([x], [y]) => (x < y ? -1 : 1)));
  return plain(a) === plain(b);
}
