import type { Lang } from "@cavevpn/ui";
import { say, texts } from "../lib/text";

/** The words that the service uses for the targets and the services of a rule. */
const WORDS = texts({
  internet: ["Internet", "Internet"],
  "local-network": ["Τοπικό δίκτυο", "Local network"],
  any: ["Όλες", "All"],
  dns: ["DNS", "DNS"],
  dhcp: ["Διεύθυνση από το δίκτυο (DHCP)", "Address from the network (DHCP)"],
  "any-lan": ["Όλες οι υπηρεσίες του τοπικού δικτύου", "Every service on the local network"],
  printer: ["Εκτυπωτής", "Printer"],
  cast: ["Προβολή σε τηλεόραση", "Casting to a TV"],
  ssh: ["SSH", "SSH"],
  "custom-port": ["Συγκεκριμένη θύρα", "A specific port"],
});
const known = (code: string): code is keyof typeof WORDS => Object.hasOwn(WORDS, code);

/** A port of one's own arrives as "tcp/8080". */
export const serviceText = (code: string, lang: Lang): string => (known(code) ? say(WORDS, lang)(code) : /^(?:tcp|udp)\/\d+$/.test(code) ? code.toUpperCase().replace("/", " ") : code);

/** A range that holds one address is that address. */
export const targetText = (code: string, lang: Lang): string => (known(code) ? say(WORDS, lang)(code) : code.replace(code.includes(":") ? /\/128$/ : /\/32$/, ""));

/** A whole rule, as a preview names it: "192.168.1.20/32 printer" or "192.168.1.20/32 custom-port tcp/8080". */
export function ruleText(text: string, lang: Lang): string {
  const [target = "", service = "", port] = text.split(" ");
  return [targetText(target, lang), serviceText(port ?? service, lang)].filter(Boolean).join(", ");
}
