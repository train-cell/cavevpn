import type { Lang } from "@cavevpn/ui";
import { say, texts } from "../lib/text";
import type { ActionId } from "./panel";

const T = texts({
  "add-exit": ["Προσθήκη εξόδου", "Add exit"],
  "enable-filters": ["Ενεργοποίηση φίλτρων", "Turn filters on"],
  "disable-filters": ["Απενεργοποίηση φίλτρων", "Turn filters off"],
  connect: ["Σύνδεση", "Connect"],
  "connect-unverified": ["Σύνδεση χωρίς έλεγχο IP", "Connect without an IP check"],
  switch: ["Αλλαγή εξόδου", "Switch exit"],
  "apply-profile": ["Αλλαγή προφίλ", "Switch profile"],
  "clear-selection": ["Ακύρωση επιλογής", "Clear selection"],
  disconnect: ["Αποσύνδεση", "Disconnect"],
  cancel: ["Ακύρωση", "Cancel"],
  resume: ["Συνέχιση προστασίας", "Resume protection"],
  retry: ["Δοκιμή ξανά", "Try again"],
  "retry-link": ["Δοκιμή ξανά", "Try again"],
  recovery: ["Οδηγίες ανάκτησης", "Recovery steps"],
  "choose-exit": ["Επιλογή εξόδου", "Choose exit"],
  "open-devices": ["Άνοιγμα συσκευών", "Open Devices"],
  "open-profile": ["Άνοιγμα προφίλ", "Open the profile"],
  wait: ["Αναμονή", "Please wait"],
});

/** The panel and the tray use the same words for the same action. */
export const actionLabel = (action: ActionId, lang: Lang): string => say(T, lang)(action);
