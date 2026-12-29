import { fill, type Lang, type Params } from "@cavevpn/ui";
import { createContext, useContext, useMemo } from "react";

/** Greek first, then English. A text cannot exist in one language only. */
export type Pair = readonly [el: string, en: string];
export type Catalog = Readonly<Record<string, Pair>>;

export const LangContext = createContext<Lang>("el");
export const useLang = (): Lang => useContext(LangContext);

export const pick = (pair: Pair, lang: Lang, params: Params = {}): string => fill(lang === "el" ? pair[0] : pair[1], params, lang);

export type Say<C extends Catalog> = (key: keyof C & string, params?: Params) => string;

export function useText<const C extends Catalog>(catalog: C): Say<C> {
  const lang = useLang();
  return useMemo(() => (key, params) => pick(catalog[key]!, lang, params), [catalog, lang]);
}

/** Times and sizes in the reader's language. */
export function useFormat(): Format {
  const lang = useLang();
  return useMemo(() => formats(lang), [lang]);
}

export interface Format {
  time: (at: string | number) => string;
  moment: (at: string | number) => string;
  /** How long ago, or in how long. */
  away: (at: string | number, now: number) => string;
  bytes: (n: number) => string;
  number: (n: number) => string;
  percent: (n: number) => string;
}

export function formats(lang: Lang): Format {
  const locale = lang === "el" ? "el-GR" : "en-GB";
  const time = new Intl.DateTimeFormat(locale, { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
  const day = new Intl.DateTimeFormat(locale, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
  const away = new Intl.RelativeTimeFormat(locale, { numeric: "auto", style: "long" });
  const plain = new Intl.NumberFormat(locale);
  const short = new Intl.NumberFormat(locale, { maximumFractionDigits: 1 });
  const percent = new Intl.NumberFormat(locale, { style: "percent", maximumFractionDigits: 1 });
  const units = ["B", "KB", "MB", "GB", "TB"];
  return {
    time: (at) => time.format(new Date(at)),
    moment: (at) => day.format(new Date(at)),
    away: (at, now) => {
      const s = Math.round((new Date(at).getTime() - now) / 1000);
      const abs = Math.abs(s);
      if (abs < 60) return away.format(s, "second");
      if (abs < 3600) return away.format(Math.round(s / 60), "minute");
      if (abs < 86_400) return away.format(Math.round(s / 3600), "hour");
      return away.format(Math.round(s / 86_400), "day");
    },
    bytes: (n) => {
      let i = 0;
      while (n >= 1000 && i < units.length - 1) {
        n /= 1000;
        i++;
      }
      return `${short.format(n)} ${units[i]}`;
    },
    number: (n) => plain.format(n),
    percent: (n) => percent.format(n),
  };
}
