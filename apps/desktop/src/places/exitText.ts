import type { Exit } from "@cavevpn/contracts";
import type { Lang } from "@cavevpn/ui";
import type { Mismatch } from "../state/connection";
import { say, texts } from "../lib/text";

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
  // Reasons that stop a pair of profile and exit.
  disabled: ["Η έξοδος είναι απενεργοποιημένη.", "The exit is turned off."],
  expired: ["Η έξοδος έχει λήξει.", "The exit has expired."],
  "not-allowed": ["Το προφίλ δεν επιτρέπει αυτή την έξοδο.", "The profile does not allow this exit."],
  "needs-gateway": ["Το προφίλ θέλει την πύλη του σπιτιού.", "The profile needs the home gateway."],
  "not-gateway": ["Η πύλη του σπιτιού δεν αλλάζει τη δημόσια IP. Το προφίλ θέλει εξωτερική έξοδο.", "The home gateway does not change the public IP. The profile needs an external exit."],
  "no-dns": ["Η έξοδος δεν δίνει DNS μέσα στη σήραγγα, όπως ζητά το προφίλ.", "The exit has no DNS inside the tunnel, which the profile asks for."],
  // Why the agent put an exit first.
  PREFERRED: ["Προτιμώμενη του προφίλ", "Preferred by the profile"],
  FAVORITE: ["Από τα αγαπημένα σου", "One of your favorites"],
  FASTEST: ["Η πιο γρήγορη στην τελευταία μέτρηση", "Fastest in the last measurement"],
  measured_median_rtt: ["Η πιο γρήγορη στην τελευταία μέτρηση", "Fastest in the last measurement"],
  no_measurement: ["Ταιριάζει στο προφίλ, χωρίς μέτρηση", "Fits the profile, not measured yet"],
  movie_locked_active_exit: ["Μένει σταθερή στο προφίλ Ταινία", "Kept fixed by the Movie profile"],
  ONLY_ONE: ["Η μόνη που ταιριάζει στο προφίλ", "The only one that fits the profile"],
  rankOther: ["Πρώτη από όσες ταιριάζουν στο προφίλ", "First of those that fit the profile"],
});

export const exitKind = (exit: Pick<Exit, "kind">, lang: Lang): string => say(T, lang)(exit.kind);
export const mismatchText = (code: Mismatch, lang: Lang): string => say(T, lang)(code);
export const healthText = (exit: Pick<Exit, "health">, lang: Lang): string => say(T, lang)(exit.health === "unknown" ? "healthUnknown" : exit.health);
export const noPlace = (lang: Lang): string => say(T, lang)("noPlace");
export const placeKind = (kind: Exit["locationKind"], lang: Lang): string => say(T, lang)(kind === "unknown" ? "unknownPlace" : kind);

/** In words, why this exit is recommended. */
export function rankText(exit: Exit, lang: Lang): string {
  const reason = exit.rankReason;
  const known = reason && Object.hasOwn(T, reason) ? (reason as keyof typeof T) : "rankOther";
  return say(T, lang)(known);
}
