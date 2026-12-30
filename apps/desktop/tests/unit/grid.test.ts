import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

const FOLDERS = [join(__dirname, "../../src/styles"), join(__dirname, "../../../../packages/ui/src/styles")];
/** 44 is the room for a button of its own inside a field. */
const SPACES = [0, 4, 8, 12, 16, 20, 24, 32, 44, 48];
/** The large ones make a circle or a pill. 4 rounds bars that are too thin for more. */
const CORNERS = [0, 4, 8, 12, 16, 20, 999];
/** These are no distances. They centre a sign beside its line of text, make a target larger than what is seen of it, or leave the width of a panel. */
const OPTICAL = new Set([
  ".facts dd > svg", ".proof > svg", ".speed__card > header > svg", ".cv-field__error > svg", ".cv-cards__dot",
  ".cv-check input", ".cv-switch__track::before", ".cv-hidden", ".window[data-details] > .stage",
]);

function* values() {
  for (const folder of FOLDERS) {
    for (const file of readdirSync(folder).filter((f) => f.endsWith(".css"))) {
      let selector = "";
      for (const [n, line] of readFileSync(join(folder, file), "utf8").split("\n").entries()) {
        if (line.includes("{")) selector = line.split("{")[0]!.trim();
        const found = /^\s*(padding|margin|gap|row-gap|column-gap|inset|border)([\w-]*):\s*([^;]*);/.exec(line);
        if (!found || (found[1] === "border" && !found[2]!.endsWith("radius"))) continue;
        for (const [, px] of found[3]!.matchAll(/(\d*\.?\d+)px/g)) {
          yield { corner: found[2]!.endsWith("radius"), px: Number(px), selector, where: `${file}:${n + 1} ${selector} { ${line.trim()} }` };
        }
      }
    }
  }
}

describe("the grid", () => {
  it("has every distance and every corner on it", () => {
    const all = [...values()];
    expect(all.length).toBeGreaterThan(300);
    expect(all.filter((v) => !OPTICAL.has(v.selector) && !(v.corner ? CORNERS : SPACES).includes(v.px)).map((v) => v.where)).toEqual([]);
  });
});
