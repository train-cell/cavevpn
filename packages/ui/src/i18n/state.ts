import type { ApiError, Snapshot } from "@cavevpn/contracts";
import { EXPLAINED } from "./explain.gen";
import { OWN_REASONS } from "./reasons";
import type { Lang } from "./translate";

export type ConnectionState = Snapshot["state"];

/** The exact words for each state. `{time}` is filled for a pause. */
export const STATE_LABELS: Record<Lang, Record<ConnectionState, string>> = {
  el: {
    OFF: "VPN κλειστό",
    LOCAL_FILTERS: "Φίλτρα ενεργά · VPN κλειστό",
    PAUSED: "Παύση μέχρι τις {time}",
    RECOVERING: "Επαναφορά δικτύου σε εξέλιξη",
    DISCONNECTING: "Αποσύνδεση και έλεγχος ρυθμίσεων",
    CONNECTING: "Δημιουργία ασφαλούς σύνδεσης",
    CHECKING: "Έλεγχος εξόδου και DNS",
    HOME_ACTIVE: "Φίλτρα ενεργά · Οικιακή IP ορατή",
    EXIT_ACTIVE: "Εξωτερική έξοδος ενεργή",
    DEGRADED: "Περιορισμένη προστασία",
    BLOCKED: "Το Internet έχει διακοπεί για προστασία",
    ERROR: "Δεν επιβεβαιώθηκε προστασία",
  },
  en: {
    OFF: "VPN is off",
    LOCAL_FILTERS: "Filters on · VPN off",
    PAUSED: "Paused until {time}",
    RECOVERING: "Restoring the network",
    DISCONNECTING: "Disconnecting and checking settings",
    CONNECTING: "Creating a secure connection",
    CHECKING: "Checking the exit and DNS",
    HOME_ACTIVE: "Filters on · Home IP visible",
    EXIT_ACTIVE: "External exit active",
    DEGRADED: "Limited protection",
    BLOCKED: "Internet is cut for protection",
    ERROR: "Protection not confirmed",
  },
};

export interface ReasonText {
  /** What happened. */
  title: string;
  /** What it means and what the person can do. */
  next: string;
}

/** The words for a code: the fixed ones where there are some, otherwise those of the service. */
function find(code: string, lang: Lang): ReasonText | null {
  const at = lang === "el" ? 0 : 1;
  if (Object.hasOwn(OWN_REASONS, code)) {
    const [title, next] = OWN_REASONS[code]![at];
    return { title, next };
  }
  if (!Object.hasOwn(EXPLAINED, code)) return null;
  const row = EXPLAINED[code]!;
  return { title: row[at * 2]!, next: row[at * 2 + 1]! };
}

export const hasReason = (code: string): boolean => find(code, "en") !== null;

/** An unknown code still gives a sentence and shows the code, so it can be looked up. */
export function reasonText(code: string, lang: Lang): ReasonText {
  return (
    find(code, lang) ??
    (lang === "el"
      ? { title: "Η υπηρεσία ανέφερε έναν λόγο που δεν γνωρίζω", next: `Κωδικός ${code}. Ενημέρωσε την εφαρμογή ή αναζήτησε τον κωδικό στη βοήθεια.` }
      : { title: "The service gave a reason this app does not know", next: `Code ${code}. Update the app, or look the code up in Help.` })
  );
}

/**
 * The words for an error. Its code is a wide class, and "reason" says exactly
 * what it was. A reason without words is shown as unknown: the words of its
 * class could be about something else.
 */
export function errorText(error: Pick<ApiError, "reasonCode" | "safeParams">, lang: Lang): ReasonText {
  const exact = error.safeParams?.["reason"];
  return reasonText(typeof exact === "string" && /^[A-Z][A-Z0-9_]*$/.test(exact) ? exact : error.reasonCode, lang);
}
