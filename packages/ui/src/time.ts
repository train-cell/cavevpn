import { useSyncExternalStore } from "react";

const MINUTE = 60_000;
/** Further than any clock is ever moved by daylight saving. */
const NEAR = 180 * MINUTE;

/** Minutes ahead of UTC. The system answers for its present zone, which can change while the window is open. */
const ahead = (at: number): number => -new Date(at).getTimezoneOffset();

const nameOf = (minutes: number): string => {
  const [hours, rest] = [Math.floor(Math.abs(minutes) / 60), Math.abs(minutes) % 60];
  return `UTC${minutes < 0 ? "-" : "+"}${hours}${rest ? `:${String(rest).padStart(2, "0")}` : ""}`;
};

/**
 * "UTC+3" when the clock on the wall shows this time twice, because it is set
 * back in this hour. At every other moment the time alone is clear, and this
 * is null.
 */
export function repeatedHour(at: number): string | null {
  const here = ahead(at);
  const twice = [at - NEAR, at + NEAR].some((near) => {
    const other = ahead(near);
    return other !== here && ahead(at + (here - other) * MINUTE) === other;
  });
  return twice ? nameOf(here) : null;
}

/**
 * Writes times in the zone of the computer. A formatter of the browser keeps
 * the zone it was made in for ever, so this one is set to UTC and gets the
 * reading of the local clock. A time that comes twice in a night also says
 * which of the two it is, but only where the hour is part of the text.
 */
export function localTimes(locale: string, options: Omit<Intl.DateTimeFormatOptions, "timeZone">): (at: string | number) => string {
  let format: Intl.DateTimeFormat | undefined;
  return (when) => {
    // Made at the first use, because making one takes a while.
    format ??= new Intl.DateTimeFormat(locale, { ...options, timeZone: "UTC" });
    const at = new Date(when).getTime();
    const text = format.format(at + ahead(at) * MINUTE);
    const which = options.hour ? repeatedHour(at) : null;
    return which ? `${text} (${which})` : text;
  };
}

const zoneName = (): string => new Intl.DateTimeFormat().resolvedOptions().timeZone;
let zone = "";
const readers = new Set<() => void>();
let stop = (): void => undefined;

function look(): void {
  const next = zoneName();
  if (next === zone) return;
  zone = next;
  for (const read of readers) read();
}

function subscribe(read: () => void): () => void {
  if (readers.size === 0) {
    zone = zoneName();
    // No browser tells a page that the zone has changed.
    const every = window.setInterval(look, MINUTE);
    window.addEventListener("focus", look);
    document.addEventListener("visibilitychange", look);
    stop = () => {
      window.clearInterval(every);
      window.removeEventListener("focus", look);
      document.removeEventListener("visibilitychange", look);
    };
  }
  readers.add(read);
  return () => {
    readers.delete(read);
    if (readers.size === 0) stop();
  };
}

/** Renders again when the computer moves to another time zone, so that no old time stays on show. */
export const useZone = (): string => useSyncExternalStore(subscribe, () => (zone ||= zoneName()));
