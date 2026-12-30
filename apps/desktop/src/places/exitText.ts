import type { Exit } from "@cavevpn/contracts";
import type { Lang } from "@cavevpn/ui";
import type { Mismatch } from "../state/connection";
import { EXIT_SERVER } from "../lib/commands";
import { say, texts } from "../lib/text";
import type { Trouble } from "./sections";

const T = texts({
  "own-server": ["Δικός μου server", "My own server"],
  "wireguard-profile": ["Σύνδεση WireGuard", "WireGuard connection"],
  "home-gateway": ["Πύλη σπιτιού", "Home gateway"],
  noPlace: ["Άγνωστη τοποθεσία", "Unknown location"],
  declared: ["δηλωμένη από εσένα", "declared by you"],
  physical: ["φυσική θέση", "physical location"],
  unknownPlace: ["χωρίς επιβεβαίωση", "not confirmed"],
  up: ["Απαντά", "Answers"],
  down: ["Δεν απαντά", "Does not answer"],
  healthUnknown: ["Δεν έχει ελεγχθεί", "Not checked"],
  // The short form of what keeps an exit from being used. The one that is silent does not answer.
  "trouble.off": ["Ανενεργή", "Off"],
  "trouble.expired": ["Έχει λήξει", "Expired"],
  confirmHint: ["Αυτός ο server δεν έχει απαντήσει ποτέ. Πρώτα έλεγξε αν έτρεξες σε αυτόν «{command}» από δεύτερη σύνδεση SSH. Χωρίς επιβεβαίωση γύρισε μόνος του στην προηγούμενη κατάσταση. Μπορείς να τρέξεις ξανά την πρώτη εντολή με το ίδιο κλειδί χωρίς κίνδυνο.", "This server has never answered. First check that you ran “{command}” on it from a second SSH connection. Without that it went back to its earlier state by itself. You can safely run the first command again with the same key."],
  // Reasons that stop a pair of profile and exit.
  disabled: ["Η έξοδος είναι απενεργοποιημένη.", "The exit is turned off."],
  expired: ["Η έξοδος έχει λήξει.", "The exit has expired."],
  "not-allowed": ["Το προφίλ δεν επιτρέπει αυτή την έξοδο.", "The profile does not allow this exit."],
  "takes-no-exit": ["Το προφίλ περνά από την πύλη του σπιτιού και δεν παίρνει έξοδο από εδώ. Για αυτή την έξοδο διάλεξε άλλο προφίλ.", "The profile goes through the home gateway and takes no exit from here. For this exit choose another profile."],
  "no-dns": ["Η έξοδος δεν δίνει DNS μέσα στη σήραγγα, όπως ζητά το προφίλ.", "The exit has no DNS inside the tunnel, which the profile asks for."],
  "no-expected-ip": ["Το προφίλ ζητά έλεγχο της δημόσιας IP και για αυτή την έξοδο δεν την έχεις επιβεβαιώσει ακόμη. Συνδέσου μία φορά με άλλο προφίλ και επιβεβαίωσέ την στις Λεπτομέρειες.", "The profile asks for a check of the public IP, and you have not confirmed it for this exit yet. Connect once with another profile and confirm it under Details."],
  // Why the agent put an exit first.
  PREFERRED: ["Προτιμώμενη του προφίλ", "Preferred by the profile"],
  MEASURED: ["Η πιο γρήγορη στη μέτρηση", "Fastest when measured"],
  NOT_MEASURED: ["Ταιριάζει στο προφίλ, χωρίς μέτρηση", "Fits the profile, not measured yet"],
  IN_USE: ["Σε χρήση τώρα", "In use now"],
  rankOther: ["Πρώτη από όσες ταιριάζουν στο προφίλ", "First of those that fit the profile"],
});

export const exitKind = (exit: Pick<Exit, "kind">, lang: Lang): string => say(T, lang)(exit.kind);
export const mismatchText = (code: Mismatch, lang: Lang): string => say(T, lang)(code);
export const healthText = (exit: Pick<Exit, "health">, lang: Lang): string => say(T, lang)(exit.health === "unknown" ? "healthUnknown" : exit.health);
export const troubleText = (trouble: Trouble, lang: Lang): string => say(T, lang)(trouble === "silent" ? "down" : `trouble.${trouble}`);
/** The first thing to check on a new server of one's own. */
export const confirmHint = (lang: Lang): string => say(T, lang)("confirmHint", { command: EXIT_SERVER.confirm });
export const noPlace = (lang: Lang): string => say(T, lang)("noPlace");
export const placeKind = (kind: Exit["locationKind"], lang: Lang): string => say(T, lang)(kind === "unknown" ? "unknownPlace" : kind);

/** In words, why this exit is recommended. */
export function rankText(exit: Exit, lang: Lang): string {
  const reason = exit.rankReason;
  const known = reason && Object.hasOwn(T, reason) ? (reason as keyof typeof T) : "rankOther";
  return say(T, lang)(known);
}
