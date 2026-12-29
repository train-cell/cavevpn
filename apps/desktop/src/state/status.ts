import type { Operation, Snapshot } from "@cavevpn/contracts";
import { STATE_LABELS, reasonText, type Lang } from "@cavevpn/ui";
import { endOf } from "../lib/clock";
import { formatTime } from "../lib/format";
import { say, texts } from "../lib/text";
import { isConfirmed, type AgentState } from "./agent";
import { expiredEvidence, isUpUnproven } from "./connection";

/**
 * How a state looks. `ok` belongs to a confirmed VPN route only. `blocked` is a
 * confirmed block, `error` is a state nobody could confirm, and `unknown` means
 * that the agent has not answered.
 */
export type StatusTone = "neutral" | "info" | "ok" | "wait" | "warn" | "blocked" | "error" | "unknown";

export interface Status {
  tone: StatusTone;
  title: string;
  /** Why, and what it means. Null when the title says everything. */
  detail: string | null;
  confirmed: boolean;
}

const TONES: Record<Snapshot["state"], StatusTone> = {
  OFF: "neutral",
  LOCAL_FILTERS: "info",
  PAUSED: "warn",
  RECOVERING: "wait",
  DISCONNECTING: "wait",
  CONNECTING: "wait",
  CHECKING: "wait",
  HOME_ACTIVE: "ok",
  EXIT_ACTIVE: "ok",
  DEGRADED: "warn",
  BLOCKED: "blocked",
  ERROR: "error",
};

const T = texts({
  lastKnown: ["Τελευταία γνωστή κατάσταση, δεν έχει επιβεβαιωθεί ακόμη", "Last known state, not confirmed yet"],
  waiting: ["Αναμονή για την υπηρεσία", "Waiting for the service"],
  waitingDetail: ["Ζητώ την πραγματική κατάσταση από την υπηρεσία.", "Asking the service for the real state."],
  denied: ["Δεν έχεις ακόμη πρόσβαση στο Cave VPN", "You may not use Cave VPN yet"],
  deniedDetail: ["Μέχρι τότε δεν μπορώ να δω αν υπάρχει προστασία.", "Until then I cannot see whether you are protected."],
  tunnel: ["σήραγγα", "tunnel"],
  dns: ["DNS", "DNS"],
  egressV4: ["έξοδος IPv4", "IPv4 exit"],
  egressV6: ["έξοδος IPv6", "IPv6 exit"],
  block: ["αποκλεισμός διαρροών", "leak block"],
  route: ["διαδρομή", "route"],
  exitIp: ["δημόσια IP", "public IP"],
  missing: ["Δεν επιβεβαιώθηκε: {list}.", "Not confirmed: {list}."],
  beside: ["Η σήραγγα λειτουργεί. Δεν αποδείχθηκε ότι δεν βγαίνει τίποτα δίπλα της.", "The tunnel works. It is not proven that nothing leaves beside it."],
  affected: ["Η κίνηση του υπολογιστή μπορεί να βγαίνει χωρίς προστασία.", "Traffic from this computer may leave without protection."],
  expired: ["Το στοιχείο ελέγχου έληξε και περιμένω νέο: {list}.", "The proof has run out and a new one is awaited: {list}."],
  notRecent: ["Έλεγχος σε αναμονή", "Check overdue"],
  outside: ["Όσο διαρκεί η παύση, η κίνηση βγαίνει χωρίς VPN.", "While paused, traffic leaves without the VPN."],
});

export type CheckName = Snapshot["evidence"][number]["check"];
export const checkName = (check: CheckName, lang: Lang): string => say(T, lang)(check);

/** The parts of the protection that failed or are not known, by name. */
export function missingChecks(snapshot: Snapshot): CheckName[] {
  const parts = Object.entries(snapshot.checks) as [keyof Snapshot["checks"], string][];
  const missing: CheckName[] = parts.filter(([, value]) => value === "fail" || value === "unknown").map(([name]) => name);
  if (["mismatch", "stale", "unreachable"].includes(snapshot.exitIp.status)) missing.push("exitIp");
  return missing;
}

const CHECKS_OF: Partial<Record<string, readonly CheckName[]>> = {
  TUNNEL_LOST: ["tunnel"],
  ROUTE_LOST: ["route"],
  BLOCK_NOT_CONFIRMED: ["block"],
  DNS_UNAVAILABLE: ["dns"],
  EGRESS_FAILED: ["egressV4", "egressV6"],
};
/** What exactly a check found, when it says more than the reason of the state. Often only this tells what helps. */
export function findingOf({ reasonCode, evidence }: Snapshot): string | null {
  const checks = CHECKS_OF[reasonCode ?? ""] ?? [];
  return evidence.find((e) => checks.includes(e.check) && (e.status === "fail" || e.status === "unknown") && e.reasonCode)?.reasonCode ?? null;
}

/** "Not confirmed: DNS, route." Null when nothing is missing. */
export function missingText(snapshot: Snapshot, lang: Lang): string | null {
  const missing = missingChecks(snapshot);
  return missing.length ? say(T, lang)("missing", { list: missing.map((c) => checkName(c, lang)).join(", ") }) : null;
}

export function statusOf(state: Pick<AgentState, "link" | "snapshot">, now: number, lang: Lang): Status {
  const t = say(T, lang);
  if (!isConfirmed(state)) {
    // Nothing the agent said before counts now, whatever that state was.
    if (state.link === "denied") return { tone: "unknown", title: t("denied"), detail: t("deniedDetail"), confirmed: false };
    if (state.link === "unreachable" || state.link === "incompatible") {
      const reason = reasonText(state.link === "incompatible" ? "SCHEMA_UNSUPPORTED" : "AGENT_UNREACHABLE", lang);
      return { tone: "unknown", title: reason.title, detail: reason.next, confirmed: false };
    }
    return { tone: "unknown", title: state.snapshot ? t("lastKnown") : t("waiting"), detail: t("waitingDetail"), confirmed: false };
  }
  const { snapshot } = state;
  const list = (checks: readonly CheckName[]): string => checks.map((c) => t(c)).join(", ");
  const title = STATE_LABELS[lang][snapshot.state].replace("{time}", snapshot.pausedUntil ? formatTime(endOf(snapshot.pausedUntil), lang) : "…");
  const reason = snapshot.reasonCode ? reasonText(snapshot.reasonCode, lang) : null;
  const status: Status = { tone: TONES[snapshot.state], title, detail: reason ? `${reason.title}.` : null, confirmed: true };
  const missing = missingChecks(snapshot);
  switch (snapshot.state) {
    case "PAUSED":
      return { ...status, detail: t("outside") };
    case "ERROR":
      // The tunnel carries the traffic. What is missing is the proof that nothing goes beside it, and that is not the same as no protection.
      return isUpUnproven(snapshot) ? { ...status, tone: "warn", detail: t("beside") } : { ...status, detail: t("affected") };
    case "DEGRADED":
      if (isUpUnproven(snapshot)) return { ...status, detail: t("beside") };
      return { ...status, detail: missing.length ? t("missing", { list: list(missing) }) : status.detail };
    case "HOME_ACTIVE":
    case "EXIT_ACTIVE": {
      const old = expiredEvidence(snapshot, now);
      if (old.length) return { ...status, tone: "warn", title: `${title} · ${t("notRecent")}`, detail: t("expired", { list: list(old.map((e) => e.check)) }) };
      return status;
    }
    default:
      return status;
  }
}

const STAGES = texts({
  PREFLIGHT: ["Έλεγχος πριν από την αλλαγή", "Checking before the change"],
  PREPARING: ["Προετοιμασία ρυθμίσεων", "Preparing settings"],
  GUARDED: ["Ενεργοποίηση αποκλεισμού", "Turning the leak block on"],
  TUNNELING: ["Άνοιγμα σήραγγας", "Opening the tunnel"],
  VERIFYING: ["Έλεγχος εξόδου και DNS", "Checking the exit and DNS"],
  COMMITTING: ["Οριστικοποίηση", "Finishing"],
  MONITORING: ["Παρακολούθηση", "Watching"],
  DISCONNECTING: ["Κλείσιμο σήραγγας", "Closing the tunnel"],
  done: ["Ολοκληρώθηκε", "Done"],
  failed: ["Απέτυχε", "Failed"],
  cancelled: ["Ακυρώθηκε", "Cancelled"],
});
export const stageName = (stage: Operation["stage"], lang: Lang): string => say(STAGES, lang)(stage);

/** True while the operating system asks the person for permission. */
export const waitsForPermission = (operation: Operation | null): boolean => operation?.result === "pending" && operation.reasonCode === "PERMISSION_PENDING";
