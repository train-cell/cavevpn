import type { Exit, Profile, Snapshot } from "@cavevpn/contracts";
import type { Lang } from "@cavevpn/ui";
import { say, texts } from "../lib/text";
import { isConfirmed, type AgentState } from "./agent";
import { expiredEvidence, isUpUnproven, noteOnPass } from "./connection";
import type { StatusTone } from "./status";

export interface Fact {
  id: "exit" | "dns" | "ipv6" | "block";
  label: string;
  value: string;
  tone: StatusTone;
}

const T = texts({
  exit: ["Τρέχουσα έξοδος", "Current exit"],
  dns: ["DNS", "DNS"],
  ipv6: ["IPv6", "IPv6"],
  block: ["Αποκλεισμός", "Leak block"],
  unknown: ["Άγνωστο", "Unknown"],
  noVpn: ["Χωρίς VPN", "No VPN"],
  homeIp: ["Οικιακή IP", "Home IP"],
  gatewayExit: ["Αυτή που ορίζει η πύλη", "The one the gateway sets"],
  nothing: ["Καμία κίνηση", "No traffic"],
  checking: ["Σε έλεγχο", "Checking"],
  unnamed: ["Έξοδος χωρίς όνομα", "Unnamed exit"],
  dnsPass: ["Προστατευμένο", "Protected"],
  dnsAnswers: ["Απαντά", "Answers"],
  ipv6Pass: ["Μέσα από την έξοδο", "Through the exit"],
  ipv6Home: ["Μέσα από την πύλη", "Through the gateway"],
  quiet: ["Μέσα στη σήραγγα, χωρίς απάντηση ακόμη", "Inside the tunnel, no answer yet"],
  overdue: ["Έλεγχος σε αναμονή", "Check overdue"],
  ipv6None: ["Δεν το δίνει η έξοδος", "Not offered by the exit"],
  ipv6NoneHome: ["Δεν το δίνει η πύλη", "Not offered by the gateway"],
  blockPass: ["Ενεργός", "On"],
  blockOff: ["Ανενεργός", "Off"],
  notChecked: ["Χωρίς έλεγχο", "Not checked"],
  failed: ["Δεν επιβεβαιώθηκε", "Not confirmed"],
  unsupported: ["Δεν υποστηρίζεται", "Not supported"],
});

/**
 * States in which a passed check may look like protection. In any other one it
 * is only a detail: a green sign beside "no traffic", "paused" or "not
 * confirmed" would be read as "I am protected".
 */
export const PROTECTS: ReadonlySet<Snapshot["state"]> = new Set(["LOCAL_FILTERS", "CONNECTING", "CHECKING", "HOME_ACTIVE", "EXIT_ACTIVE", "DEGRADED"]);

const PROOF = { dns: "dns", ipv6: "egressV6", block: "block" } as const;
type Check = Snapshot["checks"]["dns"];

/** The four facts under the main action. Without a confirmed snapshot each one is unknown. */
export function factsOf(state: Pick<AgentState, "link" | "snapshot">, active: Exit | null, now: number, lang: Lang): Fact[] {
  const t = say(T, lang);
  const fact = (id: Fact["id"], value: string, tone: StatusTone): Fact => ({ id, label: t(id), value, tone });
  if (!isConfirmed(state)) return (["exit", "dns", "ipv6", "block"] as const).map((id) => fact(id, t("unknown"), "unknown"));
  const { snapshot } = state;
  const { checks } = snapshot;
  // A proof that ran out is not a proof, so nothing stays green because of it.
  const old = new Set(expiredEvidence(snapshot, now).map((e) => e.check));
  // Behind the gateway there may be an exit, but it is not one of this computer, and nobody here knows its name.
  const gateway = snapshot.state === "HOME_ACTIVE" ? "HOME_GATEWAY" : snapshot.activeExitId === null && snapshot.desired.includes("GATEWAY") ? snapshot.desired : null;
  const home = gateway === "HOME_GATEWAY";
  const way = (): string => (home ? t("homeIp") : gateway ? t("gatewayExit") : (active?.label ?? t("unnamed")));
  const resting = snapshot.state === "OFF" || snapshot.state === "LOCAL_FILTERS" || snapshot.state === "PAUSED";
  const check = (id: keyof typeof PROOF, value: Check, pass: string): Fact => {
    if (value === "pass" && snapshot.state === "BLOCKED") return id === "block" ? fact(id, pass, "blocked") : fact(id, t("nothing"), "blocked");
    if (value === "pass" && !PROTECTS.has(snapshot.state)) return fact(id, id === "dns" ? t("dnsAnswers") : pass, "neutral");
    if (value === "pass" && old.has(PROOF[id])) return fact(id, t("overdue"), "warn");
    if (value === "pass" && noteOnPass(snapshot, PROOF[id])) return fact(id, id === "ipv6" ? t("quiet") : id === "dns" ? t("dnsAnswers") : pass, "neutral");
    if (value === "pass") return fact(id, pass, "ok");
    if (value === "fail") return fact(id, t("failed"), "error");
    if (value === "pending") return fact(id, t("checking"), "wait");
    if (value === "unsupported") return fact(id, id === "ipv6" ? t(gateway ? "ipv6NoneHome" : "ipv6None") : t("unsupported"), "neutral");
    return fact(id, resting ? t("notChecked") : t("unknown"), resting ? "neutral" : "unknown");
  };
  // The exit carries traffic only when it answered, over whichever family.
  const passed = (["egressV4", "egressV6"] as const).filter((family) => checks[family] === "pass");
  const quiet = passed.length > 0 && passed.every((family) => noteOnPass(snapshot, family));
  const exit = (): Fact => {
    switch (snapshot.state) {
      case "OFF":
      case "LOCAL_FILTERS":
      case "PAUSED":
        return fact("exit", t("noVpn"), "neutral");
      case "HOME_ACTIVE":
        return fact("exit", t("homeIp"), "neutral");
      case "EXIT_ACTIVE":
        return fact("exit", way(), old.has("tunnel") || old.has("route") || old.has("egressV4") ? "warn" : quiet ? "neutral" : "ok");
      case "DEGRADED":
        return fact("exit", way(), "warn");
      case "BLOCKED":
        return fact("exit", t("nothing"), "blocked");
      case "ERROR":
        return isUpUnproven(snapshot) && (active || gateway) ? fact("exit", way(), "warn") : fact("exit", t("unknown"), "unknown");
      default:
        return fact("exit", t("checking"), "wait");
    }
  };
  const block = snapshot.state === "OFF" && checks.block !== "pass" ? fact("block", t("blockOff"), "neutral") : check("block", checks.block, t("blockPass"));
  return [exit(), check("dns", checks.dns, t("dnsPass")), check("ipv6", checks.egressV6, t(home ? "ipv6Home" : "ipv6Pass")), block];
}

const R = texts({
  LOCAL_FILTER: ["Μόνο φίλτρα, χωρίς αλλαγή IP", "Filters only, the IP stays"],
  DIRECT: ["Απευθείας στην έξοδο", "Straight to the exit"],
  HOME_GATEWAY: ["Μέσω της πύλης, οικιακή IP", "Through the gateway, home IP"],
  GATEWAY_EXIT: ["Πύλη και μετά έξοδος", "Gateway, then exit"],
});
export const routeText = (mode: Profile["routingMode"], lang: Lang): string => say(R, lang)(mode);
