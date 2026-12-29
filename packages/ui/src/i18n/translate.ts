export type Lang = "el" | "en";
export type Params = Record<string, string | number>;
export type Messages<K extends string = string> = Readonly<Record<K, string>>;

const plural: Record<Lang, Intl.PluralRules> = { el: new Intl.PluralRules("el"), en: new Intl.PluralRules("en") };
const integers: Record<Lang, Intl.NumberFormat> = { el: new Intl.NumberFormat("el"), en: new Intl.NumberFormat("en") };

/** Fills `{name}`, and `{n|rule|rules}` with the form that fits the number. */
export function fill(text: string, params: Params, lang: Lang): string {
  return text.replace(/\{(\w+)(?:\|([^|}]*)\|([^}]*))?\}/g, (whole, name: string, one?: string, other?: string) => {
    const value = params[name];
    if (value === undefined) return whole;
    if (one !== undefined && other !== undefined) return plural[lang].select(Number(value)) === "one" ? one : other;
    return typeof value === "number" ? integers[lang].format(value) : value;
  });
}

/** Stands where a text is missing in every language. */
export const TEXT_MISSING: Record<Lang, string> = { el: "Το κείμενο λείπει", en: "Text missing" };

export type Translate<K extends string> = (key: K, params?: Params) => string;

/**
 * Looks a text up in the chosen language, then in the other one. A key that is
 * missing everywhere becomes a plain sentence, never the key itself.
 */
export function translator<K extends string>(lang: Lang, catalogs: Record<Lang, Partial<Messages<K>>>): Translate<K> {
  const other: Lang = lang === "el" ? "en" : "el";
  return (key, params = {}) => {
    const own = catalogs[lang][key];
    if (own) return fill(own, params, lang);
    const spare = catalogs[other][key];
    if (spare) return fill(spare, params, other);
    return TEXT_MISSING[lang];
  };
}
