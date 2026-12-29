import type { Lang } from "@cavevpn/ui";

const cache = new Map<string, Intl.DateTimeFormat | Intl.NumberFormat>();
function dates(lang: Lang, key: string, options: Intl.DateTimeFormatOptions): Intl.DateTimeFormat {
  const id = `${lang}${key}`;
  let format = cache.get(id) as Intl.DateTimeFormat | undefined;
  if (!format) cache.set(id, (format = new Intl.DateTimeFormat(lang === "el" ? "el-GR" : "en-GB", options)));
  return format;
}
function numbers(lang: Lang, digits: number): Intl.NumberFormat {
  const id = `${lang}n${digits}`;
  let format = cache.get(id) as Intl.NumberFormat | undefined;
  if (!format) cache.set(id, (format = new Intl.NumberFormat(lang === "el" ? "el-GR" : "en-GB", { maximumFractionDigits: digits })));
  return format;
}

export const formatNumber = (value: number, lang: Lang, digits = 0): string => numbers(lang, digits).format(value);

/** 14:05 */
export const formatTime = (at: string | number, lang: Lang): string => dates(lang, "t", { hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).format(new Date(at));
/** 14:05:09 */
export const formatClock = (at: string | number, lang: Lang): string => dates(lang, "c", { hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" }).format(new Date(at));
/** 29 Dec 2026, 14:05 */
export const formatDateTime = (at: string | number, lang: Lang): string => dates(lang, "dt", { day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).format(new Date(at));
export const formatDate = (at: string | number, lang: Lang): string => dates(lang, "d", { day: "numeric", month: "short", year: "numeric" }).format(new Date(at));

/** The day is added when it is not today, so an expiry is never ambiguous. */
export function formatMoment(at: string, now: number, lang: Lang): string {
  const same = new Date(at).toDateString() === new Date(now).toDateString();
  return same ? formatTime(at, lang) : formatDateTime(at, lang);
}

/** 0:07, 12:40, 1:02:03 */
export function formatDuration(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000));
  const [h, m, s] = [Math.floor(total / 3600), Math.floor(total / 60) % 60, total % 60];
  const two = (n: number): string => String(n).padStart(2, "0");
  return h ? `${h}:${two(m)}:${two(s)}` : `${m}:${two(s)}`;
}

/** "now", "12 s ago", "4 min ago", then the time itself. */
export function formatAge(at: string, now: number, lang: Lang): string {
  const seconds = Math.max(0, Math.round((now - Date.parse(at)) / 1000));
  if (seconds < 5) return lang === "el" ? "μόλις τώρα" : "just now";
  if (seconds < 60) return lang === "el" ? `πριν από ${seconds} δ` : `${seconds} s ago`;
  if (seconds < 3600) {
    const minutes = Math.floor(seconds / 60);
    return lang === "el" ? `πριν από ${minutes} λ` : `${minutes} min ago`;
  }
  return formatMoment(at, now, lang);
}

const UNITS = ["B", "kB", "MB", "GB", "TB"] as const;

/** Decimal units, as network tools use them. */
export function formatBytes(bytes: number, lang: Lang): string {
  let value = bytes;
  let unit = 0;
  while (Math.abs(value) >= 1000 && unit < UNITS.length - 1) {
    value /= 1000;
    unit++;
  }
  return `${formatNumber(value, lang, value < 10 && unit > 0 ? 1 : 0)} ${UNITS[unit]}`;
}

/** Speed as internet providers write it: megabits for each second. */
export const formatRate = (bytesPerSecond: number, lang: Lang): string => {
  const mbps = (bytesPerSecond * 8) / 1_000_000;
  return `${formatNumber(mbps, lang, mbps < 1 ? 2 : mbps < 100 ? 1 : 0)} Mbps`;
};
export const formatMs = (ms: number, lang: Lang): string => `${formatNumber(ms, lang, ms < 10 ? 1 : 0)} ms`;
