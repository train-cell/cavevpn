import { localTimes, type Lang } from "@cavevpn/ui";

const cache = new Map<string, Intl.NumberFormat>();
function numbers(lang: Lang, digits: number): Intl.NumberFormat {
  const id = `${lang}${digits}`;
  let format = cache.get(id);
  if (!format) cache.set(id, (format = new Intl.NumberFormat(lang === "el" ? "el-GR" : "en-GB", { maximumFractionDigits: digits })));
  return format;
}

export const formatNumber = (value: number, lang: Lang, digits = 0): string => numbers(lang, digits).format(value);

const CLOCK = { hour: "2-digit", minute: "2-digit", hourCycle: "h23" } as const;
const DAY = { day: "numeric", month: "short", year: "numeric" } as const;
function times(options: Parameters<typeof localTimes>[1]): (at: string | number, lang: Lang) => string {
  const [el, en] = [localTimes("el-GR", options), localTimes("en-GB", options)];
  return (at, lang) => (lang === "el" ? el : en)(at);
}

/** 14:05 */
export const formatTime = times(CLOCK);
/** 14:05:09 */
export const formatClock = times({ ...CLOCK, second: "2-digit" });
/** 29 Dec 2026, 14:05 */
export const formatDateTime = times({ ...DAY, ...CLOCK });
export const formatDate = times(DAY);

/** The day is added when it is not today, so an expiry is never ambiguous. */
export function formatMoment(at: string | number, now: number, lang: Lang): string {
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
/** A measured speed. One place behind the comma up to a gigabit, so that the number is the one that was measured. */
export const formatMbps = (mbps: number, lang: Lang): string => formatNumber(mbps, lang, mbps < 1 ? 2 : mbps < 1000 ? 1 : 0);
export const formatMs = (ms: number, lang: Lang): string => `${formatNumber(ms, lang, ms < 10 ? 1 : 0)} ms`;
