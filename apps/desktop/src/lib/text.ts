import { TEXT_MISSING, fill, type Lang, type Params } from "@cavevpn/ui";

/** Greek first, English second. A text without both does not compile. */
export type Texts<K extends string = string> = Readonly<Record<K, readonly [el: string, en: string]>>;
export type Say<K extends string> = (key: K, params?: Params) => string;

/**
 * A key may also come from the service, and a newer one has words that this app
 * does not know. Then the other language speaks, or a plain sentence. The key
 * itself is never shown, and a page never breaks because of it.
 */
export function say<K extends string>(texts: Texts<K>, lang: Lang): Say<K> {
  const other: Lang = lang === "el" ? "en" : "el";
  return (key, params) => {
    const [el, en] = Object.hasOwn(texts, key) ? texts[key] : ["", ""];
    const both = { el, en };
    if (!both[lang] && !both[other]) return TEXT_MISSING[lang];
    const [text, spoken] = both[lang] ? [both[lang], lang] : [both[other], other];
    return params ? fill(text, params, spoken) : text;
  };
}

/** Keeps the keys of a table exact. */
export const texts = <const K extends string>(table: Texts<K>): Texts<K> => table;
