import { afterEach, describe, expect, it } from "vitest";
import { localTimes, repeatedHour } from "../src/time";

const CLOCK = { hour: "2-digit", minute: "2-digit", hourCycle: "h23" } as const;
const DAY = { day: "numeric", month: "short" } as const;
const first = process.env["TZ"];
/** The system moves to another zone while the program runs. */
const moveTo = (zone: string | undefined): void => {
  if (zone === undefined) delete process.env["TZ"];
  else process.env["TZ"] = zone;
};
afterEach(() => moveTo(first));

const time = localTimes("en-GB", CLOCK);
const moment = localTimes("el-GR", { ...DAY, ...CLOCK });

describe("times in the zone of the computer", () => {
  it("tell the two hours apart in the night when the clock goes back, and only those", () => {
    moveTo("Europe/Athens");
    // 04:00 becomes 03:00 at 01:00 UTC.
    const shown = ["2026-10-24T23:30:00Z", "2026-10-24T23:59:59Z", "2026-10-25T00:00:00Z", "2026-10-25T00:30:00Z", "2026-10-25T00:59:59Z", "2026-10-25T01:00:00Z", "2026-10-25T01:30:00Z", "2026-10-25T01:59:59Z", "2026-10-25T02:00:00Z"].map(time);
    expect(shown).toEqual(["02:30", "02:59", "03:00 (UTC+3)", "03:30 (UTC+3)", "03:59 (UTC+3)", "03:00 (UTC+2)", "03:30 (UTC+2)", "03:59 (UTC+2)", "04:00"]);
    expect(moment("2026-10-25T00:30:00Z")).toBe("25 Οκτ, 03:30 (UTC+3)");
  });

  it("give every hour of that day a name of its own, in zones of every kind", () => {
    // Half an hour, two hours, both sides of UTC, a zone at UTC itself, and the southern half of the Earth.
    for (const [zone, day, more] of [["Europe/Athens", "2026-10-25", 6], ["Europe/London", "2026-10-25", 6], ["America/New_York", "2026-11-01", 6], ["America/St_Johns", "2026-11-01", 6], ["Australia/Lord_Howe", "2026-04-04", 3], ["Antarctica/Troll", "2026-10-25", 12]] as const) {
      moveTo(zone);
      const at = Array.from({ length: 48 * 6 }, (_, i) => Date.parse(`${day}T00:00:00Z`) + (i - 72) * 600_000);
      const shown = at.map(moment);
      expect(new Set(shown).size, zone).toBe(shown.length);
      expect(at.filter((one) => repeatedHour(one) !== null).length, zone).toBe(more * 2);
    }
    moveTo("Europe/London");
    expect([time("2026-10-25T00:30:00Z"), time("2026-10-25T01:30:00Z")]).toEqual(["01:30 (UTC+1)", "01:30 (UTC+0)"]);
    moveTo("America/St_Johns");
    expect([time("2026-11-01T04:00:00Z"), time("2026-11-01T04:30:00Z")]).toEqual(["01:30 (UTC-2:30)", "01:00 (UTC-3:30)"]);
  });

  it("need no offset when the clock goes forward, on other days, or without an hour", () => {
    moveTo("Europe/Athens");
    expect(["2026-03-29T00:59:00Z", "2026-03-29T01:00:00Z", "2026-03-29T01:30:00Z", "2026-07-01T00:30:00Z"].map(time)).toEqual(["02:59", "04:00", "04:30", "03:30"]);
    expect(localTimes("en-GB", DAY)("2026-10-25T00:30:00Z")).toBe("25 Oct");
    moveTo("Asia/Kolkata");
    expect(time("2026-10-25T00:30:00Z")).toBe("06:00");
  });

  it("follow the computer to another zone, with the formatters that are already there", () => {
    moveTo("Europe/Athens");
    expect([time("2026-12-29T10:00:00Z"), moment("2026-12-29T22:30:00Z")]).toEqual(["12:00", "30 Δεκ, 00:30"]);
    moveTo("Asia/Tokyo");
    expect([time("2026-12-29T10:00:00Z"), moment("2026-12-29T22:30:00Z")]).toEqual(["19:00", "30 Δεκ, 07:30"]);
    moveTo("America/New_York");
    expect([time("2026-12-29T10:00:00Z"), moment("2026-12-29T22:30:00Z")]).toEqual(["05:00", "29 Δεκ, 17:30"]);
  });
});
