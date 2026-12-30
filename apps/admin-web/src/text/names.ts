import { useMemo } from "react";
import type { Devices, Exits, Profile, Status } from "../api/types";
import { useTools } from "../shell/context";
import { useStore } from "../state/store";
import { pick, useFormat, useLang, type Pair } from "./text";

export const MODES: Record<Profile["mode"], Pair> = {
  HOME_GATEWAY: ["Μέσω του σπιτιού", "Through the house"],
  GATEWAY_EXIT: ["Μέσω εξόδου", "Through an exit"],
  DNS_ONLY: ["Μόνο ονόματα", "Names only"],
};
export const CATEGORIES: Record<"malware" | "phishing" | "trackers" | "ads", Pair> = {
  malware: ["Κακόβουλα", "Malicious"],
  phishing: ["Απάτες", "Scams"],
  trackers: ["Ιχνηλάτες", "Trackers"],
  ads: ["Διαφημίσεις", "Ads"],
};
const words = {
  home: ["Σπίτι", "Home"],
  none: ["Τίποτα", "Nothing"],
  noFilters: ["Κανένα φίλτρο", "No filters"],
  full: ["πλήρης προστασία", "full protection"],
  gone: ["(δεν υπάρχει πια)", "(no longer there)"],
  profile: ["Διαδρομή", "Path"],
  filters: ["Φίλτρα της διαδρομής", "Filters of the path"],
  group: ["Ομάδα", "Group"],
  device: ["Συσκευή", "Device"],
  named: ["Όνομα", "Name"],
  rule: ["Τοπική πρόσβαση", "Local access"],
  exception: ["Εξαίρεση", "Exception"],
  blocked: ["Δικός σου αποκλεισμός", "Your own block"],
  resolver: ["Πάροχος ονομάτων", "Name service"],
  verifier: ["Υπηρεσία ελέγχου διεύθυνσης", "Address check service"],
  until: ["έως {when}", "until {when}"],
  open: ["χωρίς λήξη", "without an end"],
} as const satisfies Record<string, Pair>;

export interface Names {
  profile: (id: string) => string;
  group: (id: string) => string;
  exit: (id: string | null) => string;
  device: (id: string) => string;
  mode: (mode: string) => string;
  filter: (category: string) => string;
  filters: (list: readonly string[]) => string;
  /** The name of a line in a preview. */
  path: (path: string) => string;
  value: (path: string, value: string | null) => string;
}

/** Turns identifiers and codes into names in the reader's language. */
export function useNames(): Names {
  const { live } = useTools();
  const lang = useLang();
  const status = useStore(live.store, (s) => s.status.data) as Status | null;
  const exits = useStore(live.store, (s) => s.exits.data) as Exits | null;
  const devices = useStore(live.store, (s) => s.devices.data) as Devices | null;
  const { moment } = useFormat();
  return useMemo(() => {
    const w = (key: keyof typeof words): string => pick(words[key], lang);
    // The first group and path carry the name "home" until somebody renames them.
    const named = (list: readonly { id: string; name: string }[] | undefined, id: string): string => {
      const x = list?.find((item) => item.id === id);
      return !x ? "" : x.name === "home" ? w("home") : x.name;
    };
    const profile = (id: string): string => named(status?.profiles, id) || w("gone");
    const group = (id: string): string => named(status?.groups, id) || w("gone");
    const exit = (id: string | null): string => exits?.exits.find((e) => e.id === id)?.label ?? id ?? "";
    const device = (id: string): string => named(devices?.devices, id) || w("device");
    const filter = (c: string): string => (c in CATEGORIES ? pick(CATEGORIES[c as keyof typeof CATEGORIES], lang) : c);
    const filters = (list: readonly string[]): string => (list.length > 0 ? list.map(filter).join(", ") : w("noFilters"));
    const mode = (m: string): string => (m in MODES ? pick(MODES[m as keyof typeof MODES], lang) : m);
    const value = (path: string, v: string | null): string => {
      if (v === null || v === "") return path.endsWith("/filters") && v === "" ? w("noFilters") : w("none");
      const [kind, , part] = path.split("/");
      if (part === "name" || kind === "blocked" || kind === "resolver" || kind === "verifier") return v;
      if (part === "filters") return filters(v.split(" "));
      if (part === "profile") return profile(v);
      if (part === "group") return group(v);
      if (part === "path") {
        const [m = "", ...rest] = v.split(" ");
        const full = rest.includes("combined");
        const id = rest.find((x) => x !== "combined");
        return [mode(m) + (id ? `: ${exit(id)}` : ""), full ? w("full") : ""].filter(Boolean).join(", ");
      }
      const [first = "", what = "", ...rest] = v.split(" ");
      // The last word is the end. A preview from an earlier version has none.
      const end = rest.at(kind === "rules" ? 1 : 0);
      const time = end === undefined ? "" : `, ${end === "open-ended" ? w("open") : w("until").replace("{when}", moment(end))}`;
      if (kind === "rules") return `${group(first)}: ${what} ${rest[0] ?? ""}${time}`;
      if (kind === "exceptions") return `${what} (${filter(first)})${time}`;
      return v;
    };
    const quoted = (name: string): string => (lang === "el" ? `«${name}»` : `“${name}”`);
    const path = (p: string): string => {
      const [kind, id = "", part] = p.split("/");
      switch (kind) {
        case "profiles": {
          const name = named(status?.profiles, id);
          return `${w(part === "filters" ? "filters" : part === "name" ? "named" : "profile")}${name ? ` ${quoted(name)}` : ""}`;
        }
        case "groups": {
          const name = named(status?.groups, id);
          return `${w(part === "name" ? "named" : "group")}${name ? ` ${quoted(name)}` : ""}`;
        }
        case "devices":
          return `${w("device")} ${quoted(device(id))}`;
        case "rules":
          return w("rule");
        case "exceptions":
          return w("exception");
        case "blocked":
          return w("blocked");
        case "resolver":
          return w("resolver");
        case "verifier":
          return w("verifier");
        default:
          return p;
      }
    };
    return { profile, group, exit, device, mode, filter, filters, path, value };
  }, [lang, status, exits, devices, moment]);
}
