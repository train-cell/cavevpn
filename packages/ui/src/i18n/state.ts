import type { ApiError, Snapshot } from "@cavevpn/contracts";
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

type ErrorCode = ApiError["reasonCode"];

const REASONS: Record<Lang, Record<ErrorCode, ReasonText> & Record<string, ReasonText>> = {
  el: {
    PERMISSION_DENIED: { title: "Δεν δόθηκε άδεια δικτύου", next: "Το λειτουργικό δεν επέτρεψε την αλλαγή. Τίποτα δεν άλλαξε. Δοκίμασε ξανά όταν είσαι έτοιμος να εγκρίνεις την άδεια." },
    POLICY_MANAGED: { title: "Αυτή τη ρύθμιση ελέγχει ο διαχειριστής συστήματος", next: "Μπορείς να τη δεις, αλλά όχι να την αλλάξεις από εδώ." },
    AGENT_UNREACHABLE: { title: "Δεν μπορώ να επιβεβαιώσω την τρέχουσα προστασία", next: "Η υπηρεσία του Cave VPN δεν απαντά. Μπορεί να ισχύει ακόμη αποκλεισμός. Δοκίμασε ξανά ή άνοιξε την ανάκτηση." },
    PROFILE_UNSUPPORTED: { title: "Το προφίλ ζητά μη διαθέσιμη δυνατότητα", next: "Άλλαξε τα πεδία που σημειώνονται. Δεν χαμηλώνω μόνος μου την προστασία." },
    STALE_REVISION: { title: "Η πολιτική άλλαξε όσο την επεξεργαζόσουν", next: "Φόρτωσα τη νέα έκδοση. Κάνε ξανά έλεγχο πριν από την εφαρμογή." },
    NO_SAFE_EXIT: { title: "Καμία έξοδος δεν καλύπτει το προφίλ", next: "Διάλεξε άλλη έξοδο ή άλλαξε εσύ τις απαιτήσεις του προφίλ." },
    DNS_UNAVAILABLE: { title: "Δεν επιβεβαιώθηκε το προστατευμένο DNS", next: "Τα ερωτήματα δεν στέλνονται χωρίς κρυπτογράφηση. Τρέξε έλεγχο DNS ή διάλεξε άλλον πάροχο." },
    EXIT_MISMATCH: { title: "Η έξοδος διαφέρει από την αναμενόμενη", next: "Οι ιστοσελίδες βλέπουν άλλη διεύθυνση από αυτή που επιβεβαίωσες. Έλεγξε τον server πριν συνεχίσεις." },
    VERIFIER_UNREACHABLE: { title: "Η δημόσια IP δεν επιβεβαιώθηκε πρόσφατα", next: "Η σύνδεση μένει ενεργή όσο ισχύουν οι τοπικοί έλεγχοι. Δοκίμασε ξανά ή άλλαξε υπηρεσία ελέγχου." },
    UPDATE_REJECTED: { title: "Η ενημέρωση δεν πέρασε τον έλεγχο", next: "Μένει η τρέχουσα έκδοση. Δεν άλλαξε τίποτα." },
    RESTORE_CONFLICT: { title: "Το δίκτυο άλλαξε από άλλη υπηρεσία", next: "Δες στην ανάκτηση ποιες ρυθμίσεις επηρεάζονται και διάλεξε τι θα γίνει." },
    STORAGE_FULL: { title: "Δεν επαρκεί ο χώρος για ασφαλή αλλαγή", next: "Ελευθέρωσε χώρο στον δίσκο. Μέχρι τότε δεν γίνεται καμία νέα αλλαγή." },
    INVALID_REQUEST: { title: "Το αίτημα δεν ήταν έγκυρο", next: "Έλεγξε τα πεδία και δοκίμασε ξανά." },
    NOT_FOUND: { title: "Αυτό που ζήτησες δεν υπάρχει πια", next: "Η λίστα ανανεώθηκε. Διάλεξε ξανά." },
    CONFLICT: { title: "Δύο αλλαγές συγκρούστηκαν", next: "Δες την τρέχουσα κατάσταση και δοκίμασε ξανά αν χρειάζεται." },
    BUSY: { title: "Μια άλλη αλλαγή είναι σε εξέλιξη", next: "Περίμενε να τελειώσει ή ακύρωσέ την." },
    TIMEOUT: { title: "Ο χρόνος αναμονής έληξε", next: "Δεν ήρθε απάντηση εγκαίρως. Έλεγξε το δίκτυό σου και τον server και δοκίμασε ξανά." },
    SCHEMA_UNSUPPORTED: { title: "Η εφαρμογή και η υπηρεσία έχουν διαφορετική έκδοση", next: "Ενημέρωσε και τα δύο. Μέχρι τότε δεν γίνεται καμία αλλαγή στο δίκτυο." },
    NOT_IMPLEMENTED: { title: "Αυτό δεν υποστηρίζεται σε αυτόν τον υπολογιστή", next: "Δες τις δυνατότητες στη σελίδα Συσκευές." },
    INTERNAL: { title: "Κάτι πήγε στραβά στην υπηρεσία", next: "Δοκίμασε ξανά. Αν συνεχιστεί, αποθήκευσε διαγνωστικά από τις Μετρήσεις." },
  },
  en: {
    PERMISSION_DENIED: { title: "Network permission was not given", next: "The operating system did not allow the change. Nothing changed. Try again when you are ready to approve it." },
    POLICY_MANAGED: { title: "The system administrator controls this setting", next: "You can see it, but you cannot change it here." },
    AGENT_UNREACHABLE: { title: "I cannot confirm the current protection", next: "The Cave VPN service does not answer. A block may still be in place. Try again or open recovery." },
    PROFILE_UNSUPPORTED: { title: "The profile asks for something that is not available", next: "Change the marked fields. Protection is never lowered on its own." },
    STALE_REVISION: { title: "The policy changed while you were editing", next: "The new version is loaded. Check again before you apply." },
    NO_SAFE_EXIT: { title: "No exit meets this profile", next: "Choose another exit, or change the requirements of the profile yourself." },
    DNS_UNAVAILABLE: { title: "Protected DNS is not confirmed", next: "Queries are never sent without encryption. Run a DNS check or choose another provider." },
    EXIT_MISMATCH: { title: "The exit is not the one expected", next: "Websites see a different address from the one you confirmed. Check the server before you continue." },
    VERIFIER_UNREACHABLE: { title: "The public IP was not confirmed recently", next: "The connection stays up while the local checks hold. Try again or use another check service." },
    UPDATE_REJECTED: { title: "The update did not pass the check", next: "The current version stays. Nothing changed." },
    RESTORE_CONFLICT: { title: "Another service changed the network", next: "Open recovery to see which settings are affected and choose what happens." },
    STORAGE_FULL: { title: "There is not enough space for a safe change", next: "Free some disk space. Until then no new change is made." },
    INVALID_REQUEST: { title: "The request was not valid", next: "Check the fields and try again." },
    NOT_FOUND: { title: "What you asked for no longer exists", next: "The list is fresh again. Choose once more." },
    CONFLICT: { title: "Two changes collided", next: "Look at the current state and try again if you still need to." },
    BUSY: { title: "Another change is in progress", next: "Wait for it to finish, or cancel it." },
    TIMEOUT: { title: "It took too long", next: "No answer came in time. Check your network and the server, then try again." },
    SCHEMA_UNSUPPORTED: { title: "The app and the service have different versions", next: "Update both. Until then nothing changes on the network." },
    NOT_IMPLEMENTED: { title: "This computer does not support it", next: "See what it can do on the Devices page." },
    INTERNAL: { title: "Something went wrong in the service", next: "Try again. If it keeps happening, save diagnostics from Metrics." },
  },
};

export function hasReason(code: string): boolean {
  return code in REASONS.en;
}

/** More codes, for example those that explain a state. Later calls win. */
export function addReasons(lang: Lang, more: Record<string, ReasonText>): void {
  Object.assign(REASONS[lang], more);
}

/** An unknown code still gives a sentence and shows the code, so it can be looked up. */
export function reasonText(code: string, lang: Lang): ReasonText {
  const known = REASONS[lang][code];
  if (known) return known;
  return lang === "el"
    ? { title: "Η υπηρεσία ανέφερε έναν λόγο που δεν γνωρίζω", next: `Κωδικός ${code}. Ενημέρωσε την εφαρμογή ή αναζήτησε τον κωδικό στη βοήθεια.` }
    : { title: "The service gave a reason this app does not know", next: `Code ${code}. Update the app, or look the code up in Help.` };
}
