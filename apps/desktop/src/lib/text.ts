import { fill, type Lang, type Params } from "@cavevpn/ui";

/** Greek first, English second. A text without both does not compile. */
export type Texts<K extends string = string> = Readonly<Record<K, readonly [el: string, en: string]>>;
export type Say<K extends string> = (key: K, params?: Params) => string;

export function say<K extends string>(texts: Texts<K>, lang: Lang): Say<K> {
  const at = lang === "el" ? 0 : 1;
  return (key, params) => (params ? fill(texts[key][at], params, lang) : texts[key][at]);
}

/** Keeps the keys of a table exact. */
export const texts = <const K extends string>(table: Texts<K>): Texts<K> => table;
