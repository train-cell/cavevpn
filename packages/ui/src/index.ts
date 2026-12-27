// @cavevpn/ui — UI-01/UI-02 tokens, verified WCAG 2.2 AA contrast calculator,
// bilingual Greek/English translations with safe fallback (E02-05), responsive
// layout metrics, and off-screen window clamp (E02-02).
import type { ConnState } from "@cavevpn/contracts";

export type ThemeName = "dark" | "light" | "high-contrast";
export type Lang = "el" | "en";

export interface ThemePalette {
  canvas: string;
  rail: string;
  list: string;
  surface: string;
  surfaceElevated: string;
  border: string;
  text: string;
  textSecondary: string;
  primary: string;
  primaryText: string;
  selected: string;
  verified: string;
  warning: string;
  danger: string;
  focusRing: string;
}

export const PALETTES: Record<ThemeName, ThemePalette> = {
  dark: {
    canvas: "#071424",
    rail: "#091A2D",
    list: "#0D2136",
    surface: "#10263A",
    surfaceElevated: "#132D44",
    border: "#223E59",
    text: "#F1F7FD",
    textSecondary: "#B4C7DC",
    primary: "#87B9FF",
    primaryText: "#071424",
    selected: "#87B9FF",
    verified: "#62E4C0",
    warning: "#FFD18A",
    danger: "#FF9B99",
    focusRing: "#87B9FF",
  },
  light: {
    canvas: "#F3F7FA",
    rail: "#E8EFF5",
    list: "#FFFFFF",
    surface: "#FFFFFF",
    surfaceElevated: "#F7FAFC",
    border: "#C9D7E3",
    text: "#10263A",
    textSecondary: "#455F74",
    primary: "#1453AD",
    primaryText: "#FFFFFF",
    selected: "#1453AD",
    verified: "#006B58",
    warning: "#835000",
    danger: "#AE282A",
    focusRing: "#1453AD",
  },
  "high-contrast": {
    canvas: "#000000",
    rail: "#0A0A0A",
    list: "#000000",
    surface: "#111111",
    surfaceElevated: "#1A1A1A",
    border: "#FFFFFF",
    text: "#FFFFFF",
    textSecondary: "#E2E8F0",
    primary: "#7CC4FF",
    primaryText: "#000000",
    selected: "#7CC4FF",
    verified: "#6BFFCE",
    warning: "#FFE066",
    danger: "#FF8A8A",
    focusRing: "#FFFF00",
  },
};

function hexToRgb(hex: string): [number, number, number] {
  const clean = hex.replace("#", "");
  const r = parseInt(clean.slice(0, 2), 16) / 255;
  const g = parseInt(clean.slice(2, 4), 16) / 255;
  const b = parseInt(clean.slice(4, 6), 16) / 255;
  return [r, g, b];
}

function relLuminance(hex: string): number {
  const [r, g, b] = hexToRgb(hex).map((c) => (c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4)));
  return 0.2126 * r! + 0.7152 * g! + 0.0722 * b!;
}

/** WCAG 2.2 relative contrast ratio (1..21). Normal text requires >= 4.5, controls >= 3.0. */
export function contrastRatio(fg: string, bg: string): number {
  const l1 = relLuminance(fg);
  const l2 = relLuminance(bg);
  const lighter = Math.max(l1, l2);
  const darker = Math.min(l1, l2);
  return Number(((lighter + 0.05) / (darker + 0.05)).toFixed(2));
}

export interface LayoutSpec {
  rail: number;
  list: number;
  sceneWidth: number;
  bottomHeight: number;
  listOverlay: boolean;
}

export function computeLayout(width: number): LayoutSpec {
  if (width >= 1200) {
    return { rail: 72, list: 360, sceneWidth: width - 432, bottomHeight: 192, listOverlay: false };
  }
  if (width >= 1000) {
    return { rail: 64, list: 304, sceneWidth: width - 368, bottomHeight: 192, listOverlay: false };
  }
  return { rail: 64, list: 0, sceneWidth: Math.max(320, width - 64), bottomHeight: 192, listOverlay: true };
}

export function computeGlobeDiameter(sceneW: number, sceneH: number): number {
  return Math.max(180, Math.round(Math.min(0.9 * sceneH, 0.82 * sceneW)));
}

/** E02-02: Clamp saved window bounds so disconnected external monitors never strand windows off-screen. */
export function clampWindowBounds(
  saved: { x: number; y: number; width: number; height: number },
  monitors: Array<{ x: number; y: number; width: number; height: number }>
): { x: number; y: number; width: number; height: number } {
  const primary = monitors[0] ?? { x: 0, y: 0, width: 1440, height: 900 };
  const intersects = monitors.some(
    (m) =>
      saved.x + 80 <= m.x + m.width &&
      saved.x + saved.width - 80 >= m.x &&
      saved.y + 80 <= m.y + m.height &&
      saved.y + saved.height - 80 >= m.y
  );
  if (intersects) return saved;
  const w = Math.min(Math.max(saved.width, 880), primary.width);
  const h = Math.min(Math.max(saved.height, 600), primary.height);
  return {
    x: primary.x + Math.round((primary.width - w) / 2),
    y: primary.y + Math.round((primary.height - h) / 2),
    width: w,
    height: h,
  };
}

export const STATE_LABELS: Record<Lang, Record<ConnState, string>> = {
  el: {
    OFF: "VPN κλειστό",
    LOCAL_FILTERS: "Φίλτρα ενεργά · VPN κλειστό",
    PAUSED: "Παύση μέχρι την αναγραφόμενη ώρα",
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
    OFF: "VPN off",
    LOCAL_FILTERS: "Filters active · VPN off",
    PAUSED: "Paused until scheduled time",
    RECOVERING: "Restoring network settings",
    DISCONNECTING: "Disconnecting and verifying settings",
    CONNECTING: "Establishing secure tunnel",
    CHECKING: "Verifying exit and DNS",
    HOME_ACTIVE: "Filters active · Home IP visible",
    EXIT_ACTIVE: "External exit active",
    DEGRADED: "Limited protection",
    BLOCKED: "Internet blocked for protection",
    ERROR: "Protection not confirmed",
  },
};

export const REASON_LABELS: Record<Lang, Record<string, string>> = {
  el: {
    PERMISSION_DENIED: "Δεν δόθηκε άδεια δικτύου",
    POLICY_MANAGED: "Αυτή τη ρύθμιση ελέγχει ο διαχειριστής συστήματος",
    AGENT_UNREACHABLE: "Δεν μπορώ να επιβεβαιώσω την τρέχουσα προστασία",
    PROFILE_UNSUPPORTED: "Το προφίλ ζητά μη διαθέσιμη δυνατότητα",
    STALE_REVISION: "Η πολιτική άλλαξε όσο την επεξεργαζόσουν",
    NO_SAFE_EXIT: "Καμία έξοδος δεν καλύπτει το προφίλ",
    DNS_UNAVAILABLE: "Δεν επιβεβαιώθηκε το προστατευμένο DNS",
    EXIT_MISMATCH: "Η έξοδος διαφέρει από την αναμενόμενη",
    VERIFIER_UNREACHABLE: "Η δημόσια IP δεν επιβεβαιώθηκε πρόσφατα",
    UPDATE_REJECTED: "Η ενημέρωση δεν πέρασε τον έλεγχο",
    RESTORE_CONFLICT: "Το δίκτυο άλλαξε από άλλη υπηρεσία",
    STORAGE_FULL: "Δεν επαρκεί ο χώρος για ασφαλή αλλαγή",
  },
  en: {
    PERMISSION_DENIED: "Network permission was denied",
    POLICY_MANAGED: "This setting is controlled by the system administrator",
    AGENT_UNREACHABLE: "Cannot confirm current protection state",
    PROFILE_UNSUPPORTED: "Profile requires an unavailable capability",
    STALE_REVISION: "Policy changed while you were editing",
    NO_SAFE_EXIT: "No authorized exit satisfies this profile",
    DNS_UNAVAILABLE: "Protected DNS could not be confirmed",
    EXIT_MISMATCH: "Observed exit differs from expected address",
    VERIFIER_UNREACHABLE: "Public IP was not recently confirmed",
    UPDATE_REJECTED: "Update failed verification",
    RESTORE_CONFLICT: "Network settings were changed by another service",
    STORAGE_FULL: "Insufficient disk space for safe journal write",
  },
};

const DICT: Record<Lang, Record<string, string>> = {
  el: {
    "app.name": "Cave VPN",
    "sim.banner": "Λειτουργία προσομοίωσης · Συνθετικά δεδομένα · Χωρίς πραγματική σήραγγα",
    "nav.connect": "Σύνδεση",
    "nav.profiles": "Προφίλ",
    "nav.filters": "Φίλτρα",
    "nav.firewall": "Firewall",
    "nav.devices": "Συσκευές",
    "nav.metrics": "Μετρήσεις",
    "nav.help": "Βοήθεια",
    "nav.settings": "Ρυθμίσεις",
    "loc.title": "Τοποθεσίες",
    "loc.addExit": "Προσθήκη εξόδου",
    "loc.searchPlaceholder": "Χώρα, πόλη ή όνομα εξόδου",
    "loc.all": "Όλες",
    "loc.available": "Διαθέσιμες",
    "loc.favorites": "Αγαπημένα",
    "loc.recommended": "Προτεινόμενη",
    "loc.home": "Σπίτι",
    "loc.availableCountries": "Διαθέσιμες χώρες",
    "loc.unavailableCountries": "Χώρες χωρίς έξοδο",
    "loc.noExitHere": "Δεν έχεις έξοδο εδώ",
    "loc.howToAdd": "Πώς προσθέτω έξοδο",
    "loc.unknownRtt": "Άγνωστο",
    "loc.emptyAvailable": "Δεν υπάρχει διαθέσιμη έξοδος για αυτή την αναζήτηση",
    "loc.clearFilters": "Άρση φίλτρων",
    "cta.connect": "Σύνδεση",
    "cta.disconnect": "Αποσύνδεση",
    "cta.switchExit": "Αλλαγή εξόδου",
    "cta.enableFilters": "Ενεργοποίηση φίλτρων",
    "cta.cancel": "Ακύρωση",
    "cta.details": "Λεπτομέρειες",
    "cta.showIp": "Προβολή IP",
    "cta.hideIp": "Απόκρυψη IP",
    "globe.center": "Κέντρο",
    "globe.mode2d": "2D Χάρτης",
    "globe.mode3d": "3D Υδρόγειος",
    "dock.active": "Ενεργή",
    "dock.selected": "Επιλεγμένη",
    "filters.whyBlocked": "Γιατί μπλοκάρεται;",
    "filters.needsDownload": "Χρειάζεται λήψη λίστας",
    "metrics.historyOff": "Η αποθήκευση είναι κλειστή",
  },
  en: {
    "app.name": "Cave VPN",
    "sim.banner": "Simulation mode · Synthetic data · No real network tunnel",
    "nav.connect": "Connect",
    "nav.profiles": "Profiles",
    "nav.filters": "Filters",
    "nav.firewall": "Firewall",
    "nav.devices": "Devices",
    "nav.metrics": "Metrics",
    "nav.help": "Help",
    "nav.settings": "Settings",
    "loc.title": "Locations",
    "loc.addExit": "Add exit",
    "loc.searchPlaceholder": "Country, city, or exit name",
    "loc.all": "All",
    "loc.available": "Available",
    "loc.favorites": "Favorites",
    "loc.recommended": "Recommended",
    "loc.home": "Home",
    "loc.availableCountries": "Available countries",
    "loc.unavailableCountries": "Countries without exit",
    "loc.noExitHere": "No exit configured here",
    "loc.howToAdd": "How to add an exit",
    "loc.unknownRtt": "Unknown",
    "loc.emptyAvailable": "No available exit matches this search",
    "loc.clearFilters": "Clear filters",
    "cta.connect": "Connect",
    "cta.disconnect": "Disconnect",
    "cta.switchExit": "Switch exit",
    "cta.enableFilters": "Enable filters",
    "cta.cancel": "Cancel",
    "cta.details": "Details",
    "cta.showIp": "Reveal IP",
    "cta.hideIp": "Hide IP",
    "globe.center": "Center",
    "globe.mode2d": "2D Map",
    "globe.mode3d": "3D Globe",
    "dock.active": "Active",
    "dock.selected": "Selected",
    "filters.whyBlocked": "Why is it blocked?",
    "filters.needsDownload": "Needs list download",
    "metrics.historyOff": "History storage is off",
  },
};

/** Safe translation lookup with fallback to English and never raw markup (E02-05). */
export function t(lang: Lang, key: string): string {
  return DICT[lang]?.[key] ?? DICT.en[key] ?? key;
}
