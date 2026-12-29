import type { Capabilities, Profile } from "@cavevpn/contracts";
import type { Lang } from "@cavevpn/ui";
import type { AgentState } from "./agent";
import { usesTunnel } from "./connection";

const NAMES = {
  wireguard: ["Σήραγγα WireGuard", "WireGuard tunnel"],
  "firewall-guard": ["Αποκλεισμός διαρροών", "Leak block"],
  "hold-until-verified": ["Έλεγχος εξόδου πριν τη χρήση", "Checking an exit before use"],
  "strict-killswitch": ["Αυστηρή προστασία", "Strict protection"],
  "hostile-routes": ["Άμυνα σε ξένες διαδρομές", "Defence against foreign routes"],
  dns: ["Αλλαγή DNS", "Changing the DNS"],
  "local-filters": ["Τοπικά φίλτρα DNS", "Local DNS filters"],
  "ipv4-egress": ["Έξοδος IPv4", "IPv4 exit"],
  "ipv6-egress": ["Έξοδος IPv6", "IPv6 exit"],
  "lan-exceptions": ["Εξαιρέσεις τοπικού δικτύου", "Exceptions for the local network"],
  "traffic-counters": ["Μέτρηση κίνησης", "Traffic counters"],
} as const;

/** The name a person knows. One that is new to this app is shown as the service wrote it. */
export const abilityName = (name: string, lang: Lang): string => (Object.hasOwn(NAMES, name) ? NAMES[name as keyof typeof NAMES][lang === "el" ? 0 : 1] : name);

/** Strict protection keeps the Internet closed, also while the computer starts. Combined protection includes it. */
export const asksStrict = (profile: Pick<Profile, "routingMode" | "failureMode" | "preset"> | null | undefined): boolean => Boolean(profile && usesTunnel(profile) && (profile.failureMode === "strict" || profile.preset === "combined"));

/** The service refuses to pause these. They promise that nothing leaves without the VPN, or without an address that was confirmed. */
export const cannotPause = (profile: Pick<Profile, "routingMode" | "failureMode" | "preset" | "blockWithoutExitIp">): boolean => asksStrict(profile) || (usesTunnel(profile) && profile.blockWithoutExitIp === true);

/**
 * What the computer lacks for strict protection: nothing, a list of names, or
 * null while the service has not said. Unknown is never taken for a yes.
 */
export const strictLacks = (capabilities: Capabilities | null): readonly string[] | null => lacksFor("strict-killswitch", capabilities);

/**
 * Whether local filters can run here, or null while the service has not said.
 * It takes two answers: what the system allows, and whether the program that
 * answers names is there. The packages for macOS and Windows do not bring it.
 */
export function canFilter({ capabilities, service }: Pick<AgentState, "capabilities" | "service">): boolean | null {
  const lacks = lacksFor("local-filters", capabilities.data);
  if (!lacks || !service.data) return null;
  return lacks.length === 0 && service.data.service.resolverProgram !== null;
}

function lacksFor(name: string, capabilities: Capabilities | null): readonly string[] | null {
  const item = capabilities?.items.find((i) => i.name === name);
  if (!item) return null;
  if (item.supported) return [];
  return item.requirements?.length ? item.requirements : [item.name];
}
