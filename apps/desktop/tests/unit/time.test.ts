import { afterEach, beforeEach, expect, it } from "vitest";
import { endOf, setClock, systemClock } from "../../src/lib/clock";
import { formatAge, formatClock, formatDate, formatDateTime, formatMoment, formatTime } from "../../src/lib/format";

const MINUTE = 60_000;
const zone = process.env["TZ"];
let now = 0;
let mono = 0;
const pass = (ms: number): void => {
  now += ms;
  mono += ms;
};
const iso = (ms: number): string => new Date(ms).toISOString();

beforeEach(() => {
  [now, mono] = [Date.parse("2026-10-25T00:20:00Z"), 5_000];
  setClock({ ...systemClock, now: () => now, mono: () => mono });
  process.env["TZ"] = "Europe/Athens";
});
afterEach(() => {
  setClock(systemClock);
  if (zone === undefined) delete process.env["TZ"];
  else process.env["TZ"] = zone;
});

it("an exception keeps its end in the hour that comes twice, and says which of the two", () => {
  const end = iso(now + 60 * MINUTE);
  expect(formatMoment(endOf(end), now, "en")).toBe("03:20 (UTC+2)");
  expect(formatTime(now, "en")).toBe("03:20 (UTC+3)");
  // The clock on the wall goes back by itself. Nothing gets longer or shorter.
  pass(45 * MINUTE);
  expect(formatTime(now, "en")).toBe("03:05 (UTC+2)");
  expect(endOf(end) - now).toBe(15 * MINUTE);
});

it("a clock that is set back makes no exception longer", () => {
  const [start, end] = [iso(now), iso(now + 60 * MINUTE)];
  expect(endOf(end) - now).toBe(60 * MINUTE);
  pass(35 * MINUTE);
  now -= 60 * MINUTE;
  expect(endOf(end) - now).toBe(25 * MINUTE);
  pass(25 * MINUTE);
  expect(endOf(end)).toBe(now);

  // Seen for the first time after that: never more than what was given.
  const late = iso(Date.parse(end) + 1000);
  now = Date.parse(start) - 30 * MINUTE;
  expect(endOf(late, iso(Date.parse(start) + 1000)) - now).toBe(60 * MINUTE);
});

it("a clock that is set forward, or corrected by seconds, and a night in standby end it when the clock says so", () => {
  const end = iso(now + 60 * MINUTE);
  endOf(end);
  now += 30 * MINUTE;
  expect(endOf(end)).toBe(Date.parse(end));
  now -= 30 * MINUTE + 2000;
  expect(endOf(end)).toBe(Date.parse(end));
});

it("times that are on show already follow the computer to another zone", () => {
  const at = "2026-12-29T22:30:15Z";
  const all = (): string[] => [formatTime(at, "en"), formatClock(at, "en"), formatDateTime(at, "en"), formatDate(at, "el"), formatMoment(at, Date.parse("2026-12-29T12:00:00Z"), "en"), formatAge(at, Date.parse(at) + 2 * 60 * MINUTE, "en")];
  expect(all()).toEqual(["00:30", "00:30:15", "30 Dec 2026, 00:30", "30 Δεκ 2026", "30 Dec 2026, 00:30", "00:30"]);
  process.env["TZ"] = "America/New_York";
  expect(all()).toEqual(["17:30", "17:30:15", "29 Dec 2026, 17:30", "29 Δεκ 2026", "17:30", "17:30"]);
});
