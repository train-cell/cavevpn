import type { Capabilities, Profile, ServiceStatus } from "@cavevpn/contracts";
import type { Lang } from "@cavevpn/ui";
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

/**
 * What the computer lacks for strict protection: nothing, a list of names, or
 * null while the service has not said. Unknown is never taken for a yes.
 */
export function strictLacks(capabilities: Capabilities | null): readonly string[] | null {
  const item = capabilities?.items.find((i) => i.name === "strict-killswitch");
  if (!item) return null;
  if (item.supported) return [];
  return item.requirements?.length ? item.requirements : [item.name];
}

export interface ResolverProgram {
  origin: "bundled" | "system";
  state: "ready" | "checking" | "broken";
  version: string | null;
}

/** An older service names the program only after it answered, so it has no state of its own there. */
export function resolverProgram(service: Pick<ServiceStatus, "resolverProgram">): ResolverProgram | null {
  const program: (Omit<ResolverProgram, "state"> & { state?: ResolverProgram["state"] }) | null = service.resolverProgram;
  return program && { origin: program.origin, version: program.version, state: program.state ?? "ready" };
}
