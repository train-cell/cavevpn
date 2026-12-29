import type { GatewayBinding, Profile } from "@cavevpn/contracts";
import { reasonText, type Lang, type ReasonText } from "@cavevpn/ui";
import { say, texts } from "../lib/text";
import type { AgentState } from "./agent";

type Way = Pick<Profile, "routingMode">;

/** Only on this route does a person choose an exit. The service refuses one that is named for any other. */
export const takesExit = (profile: Way | null | undefined): boolean => profile?.routingMode === "DIRECT";

/**
 * Through the gateway at home, with or without an exit behind it. Which exit
 * that is, the gateway decides. It is never one of the exits of this computer.
 */
export const viaGateway = (profile: Way | null | undefined): boolean => profile?.routingMode === "HOME_GATEWAY" || profile?.routingMode === "GATEWAY_EXIT";

/** The profile that "home" means: the one that leaves there, or another one through the same gateway. */
export function profileThrough(profiles: readonly Profile[] | null, binding: GatewayBinding): Profile | null {
  const through = (profiles ?? []).filter((p) => viaGateway(p) && p.gatewayId === binding.gatewayId);
  return through.find((p) => p.routingMode === "HOME_GATEWAY") ?? through[0] ?? null;
}

/** Why the way through the gateway is not there. "unread" means that the service has not said yet. */
export type Gap = "unread" | "none" | "pending" | "ended" | "other";

/** What stops a profile that goes through the gateway. Null when nothing does, and for every other profile. */
export function gapOf(profile: Pick<Profile, "routingMode" | "gatewayId"> | null, gateway: AgentState["gateway"]): Gap | null {
  if (!profile || !viaGateway(profile)) return null;
  if (gateway.data === null) return "unread";
  const { binding } = gateway.data;
  if (!binding) return "none";
  if (binding.status === "pending") return "pending";
  if (binding.status !== "active") return "ended";
  return binding.gatewayId === profile.gatewayId ? null : "other";
}

const T = texts({
  other: ["Το προφίλ περνά από άλλη πύλη, όχι από αυτή που έχεις τώρα", "The profile goes through another gateway, not the one you have now"],
  otherText: ["Άνοιξε το προφίλ και διάλεξε την τωρινή.", "Open the profile and choose the present one."],
});
const REASON = { none: "NO_GATEWAY", pending: "GATEWAY_PENDING", ended: "GATEWAY_ENDED" } as const;

/** The words of the service, so that this window says before the attempt what the service would say after it. */
export function gapText(gap: Exclude<Gap, "unread">, lang: Lang): ReasonText {
  const t = say(T, lang);
  return gap === "other" ? { title: t("other"), next: t("otherText") } : reasonText(REASON[gap], lang);
}
