import type { Exit, Profile, RequestOf, Snapshot } from "@cavevpn/contracts";
import { reasonText } from "@cavevpn/ui";
import { mismatches } from "../state/connection";

/**
 * The texts of the fixed rules, as the service writes them. A test compares
 * them with the source of the service, so that the demo says nothing else.
 */
export const STATE_SENTENCES: Record<Snapshot["state"], readonly [el: string, en: string]> = {
  OFF: ["Δεν υπάρχει ενεργή σύνδεση.", "There is no active connection."],
  LOCAL_FILTERS: ["Λειτουργούν μόνο τα τοπικά φίλτρα, χωρίς VPN.", "Only local filters are on, without a VPN."],
  PAUSED: ["Η προστασία είναι σε παύση.", "Protection is paused."],
  RECOVERING: ["Η υπηρεσία ελέγχει τι έμεινε από πριν.", "The service checks what was left from before."],
  DISCONNECTING: ["Γίνεται αποσύνδεση.", "It is disconnecting."],
  CONNECTING: ["Γίνεται σύνδεση.", "It is connecting."],
  CHECKING: ["Γίνεται έλεγχος της σύνδεσης.", "The connection is being checked."],
  HOME_ACTIVE: ["Υπάρχει σύνδεση με την οικιακή πύλη.", "Connected to the home gateway."],
  EXIT_ACTIVE: ["Υπάρχει σύνδεση με έξοδο VPN.", "Connected to a VPN exit."],
  DEGRADED: ["Υπάρχει σύνδεση, αλλά κάτι δεν επιβεβαιώθηκε.", "Connected, but something could not be confirmed."],
  BLOCKED: ["Η κίνηση είναι σταματημένη για προστασία.", "Traffic is stopped for protection."],
  ERROR: ["Κάτι πήγε στραβά.", "Something went wrong."],
};

export const EXIT_SENTENCES = {
  exit: ["Έξοδος", "Exit"],
  silent: ["δεν απάντησε στη μέτρηση", "did not answer the measurement"],
  unmeasured: ["δεν έχει μετρηθεί", "not measured"],
  both: ["μεταφέρει IPv4 και IPv6", "carries IPv4 and IPv6"],
  v4: ["μεταφέρει μόνο IPv4", "carries only IPv4"],
  v6: ["μεταφέρει μόνο IPv6", "carries only IPv6"],
  verified: ["η δημόσια διεύθυνση είναι επιβεβαιωμένη", "the public address is confirmed"],
  mismatch: ["η δημόσια διεύθυνση δεν είναι η αναμενόμενη", "the public address is not the expected one"],
  unverified: ["η δημόσια διεύθυνση δεν είναι επιβεβαιωμένη", "the public address is not confirmed"],
  inUse: ["χρησιμοποιείται τώρα", "in use now"],
  first: ["Πρώτη στη μέτρηση είναι η έξοδος 1.", "Exit 1 comes first in the measurement."],
  nobody: ["Καμία δεν έχει απαντήσει σε μέτρηση, οπότε δεν είναι γνωστό ποια είναι πιο γρήγορη. Κάνε μια μέτρηση.", "None has answered a measurement, so it is not known which one is faster. Measure them."],
} as const;

const sentence = (code: string, lang: "el" | "en"): string => {
  const { title, next } = reasonText(code, lang);
  return [/[.;]$/.test(title) ? title : `${title}.`, next].filter(Boolean).join(" ");
};

export function rulesOf(request: RequestOf<"advice.ask">, snapshot: Snapshot, exits: readonly Exit[], profile: Profile | null, now: number): { rules: string; exitIds: string[] } {
  const { language: lang } = request;
  const at = lang === "el" ? 0 : 1;
  if (request.topic === "state") {
    const found = snapshot.evidence.flatMap((e) => (e.reasonCode && e.reasonCode !== snapshot.reasonCode ? [sentence(e.reasonCode, lang)] : []));
    return { rules: [STATE_SENTENCES[snapshot.state][at], ...(snapshot.reasonCode ? [sentence(snapshot.reasonCode, lang)] : []), ...found].join("\n"), exitIds: [] };
  }
  const why = exits.map((exit) => (profile ? mismatches(exit, profile, now) : []));
  const fit = exits.filter((_, i) => why[i]!.length === 0).sort((a, b) => (a.rttMs ?? Infinity) - (b.rttMs ?? Infinity) || 0).slice(0, 10);
  if (!fit.length) return { rules: [sentence("NO_SAFE_EXIT", lang), ...[...new Set(why.flat())].sort().map((code) => sentence(code, lang))].join("\n"), exitIds: [] };
  const s = (name: keyof typeof EXIT_SENTENCES): string => EXIT_SENTENCES[name][at];
  const lines = fit.map((exit, i) => {
    const parts = [
      exit.rttMs !== null ? (lang === "el" ? `απάντησε σε ${exit.rttMs} ms` : `answered in ${exit.rttMs} ms`) : s(exit.health === "down" ? "silent" : "unmeasured"),
      s(exit.families.length > 1 ? "both" : exit.families[0] === "ipv6" ? "v6" : "v4"),
      s(exit.exitIpStatus === "verified" ? "verified" : exit.exitIpStatus === "mismatch" ? "mismatch" : "unverified"),
      ...(exit.exitId === snapshot.activeExitId ? [s("inUse")] : []),
    ];
    return `${s("exit")} ${i + 1}: ${parts.join(", ")}.`;
  });
  return { rules: [...lines, s(fit[0]!.rttMs !== null ? "first" : "nobody")].join("\n"), exitIds: fit.map((exit) => exit.exitId) };
}
