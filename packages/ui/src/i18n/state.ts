import type { ApiError, Snapshot } from "@cavevpn/contracts";
import { EXPLAINED, LACKING } from "./explain.gen";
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

const inLang = (row: readonly [string, string, string, string], lang: Lang): ReasonText => (lang === "el" ? { title: row[0], next: row[1] } : { title: row[2], next: row[3] });

/** The words for a code: the fixed ones where there are some, otherwise those of the service. */
function find(code: string, lang: Lang): ReasonText | null {
  if (Object.hasOwn(OWN_REASONS, code)) {
    const [title, next] = OWN_REASONS[code]![lang === "el" ? 0 : 1];
    return { title, next };
  }
  return Object.hasOwn(EXPLAINED, code) ? inLang(EXPLAINED[code]!, lang) : null;
}

export const hasReason = (code: string): boolean => find(code, "en") !== null;

/** Only a newer service uses a code that is unknown here. The code itself is shown, so that a report can name it. */
export function reasonText(code: string, lang: Lang): ReasonText {
  return (
    find(code, lang) ??
    (lang === "el"
      ? { title: "Η υπηρεσία ανέφερε έναν λόγο που δεν γνωρίζω", next: `Κωδικός ${code}. Μάλλον η εφαρμογή είναι παλιότερη από την υπηρεσία. Ενημέρωσέ την και, αν το ξαναδείς, ανέφερε τον κωδικό στη δημόσια σελίδα του έργου.` }
      : { title: "The service gave a reason this app does not know", next: `Code ${code}. The app is probably older than the service. Update it, and if you see this again, report the code on the public page of the project.` })
  );
}

/**
 * Sentences about what a computer or an exit lacks, by the names the service
 * uses. The same sentence is said once, and advice that several have in common
 * comes after the last of them. A name without words is shown as it is, so it
 * can be looked up.
 */
export function lackText(names: readonly string[], lang: Lang): string {
  const byAdvice = new Map<string, Set<string>>();
  for (const name of names) {
    const known = Object.hasOwn(LACKING, name) ? inLang(LACKING[name]!, lang) : null;
    const { title, next } = known ?? { title: lang === "el" ? `Λείπει κάτι που δεν γνωρίζω: ${name}` : `Something is missing that this app does not know: ${name}`, next: "" };
    // Without advice each one stays where it is.
    const key = next || title;
    byAdvice.set(key, (byAdvice.get(key) ?? new Set()).add(`${title}.`));
  }
  return [...byAdvice].map(([next, titles]) => [...titles, ...(titles.has(`${next}.`) ? [] : [next])].join(" ")).join(" ");
}

/** Only names of things pass. Anything else could be text of an operating system. */
const isName = (value: unknown): value is string => typeof value === "string" && /^[a-z_][a-z0-9_.-]{0,63}$/.test(value);

/**
 * The words for an error. Its code is a wide class, "reason" says exactly what
 * it was, and "missing" names what was not there. A reason without words is
 * shown as unknown: the words of its class could be about something else.
 */
export function errorText(error: Pick<ApiError, "reasonCode" | "safeParams">, lang: Lang): ReasonText {
  const { reason, missing } = error.safeParams ?? {};
  if (typeof reason === "string" && /^[A-Z][A-Z0-9_]*$/.test(reason)) return reasonText(reason, lang);
  const text = reasonText(error.reasonCode, lang);
  const names = Array.isArray(missing) ? missing.filter(isName) : [];
  return names.length ? { title: text.title, next: lackText(names, lang) } : text;
}
