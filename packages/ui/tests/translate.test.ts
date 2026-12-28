import { describe, expect, it } from "vitest";
import { STATE_LABELS, hasReason, reasonText } from "../src/i18n/state";
import { fill, translator } from "../src/i18n/translate";

describe("texts", () => {
  it("fall back to the other language and never show a key", () => {
    const t = translator<"a" | "b" | "c">("el", { el: { a: "Άλφα {n}" }, en: { a: "Alpha", b: "Beta" } });
    expect(t("a", { n: 1234 })).toBe("Άλφα 1.234");
    expect(t("b")).toBe("Beta");
    expect(t("c")).toBe("Το κείμενο λείπει");
  });
  it("choose the form for the number", () => {
    const text = "{n} {n|κανόνας|κανόνες}";
    expect(fill(text, { n: 1 }, "el")).toBe("1 κανόνας");
    expect(fill(text, { n: 0 }, "el")).toBe("0 κανόνες");
  });
  it("name every state in both languages", () => {
    expect(Object.keys(STATE_LABELS.el)).toEqual(Object.keys(STATE_LABELS.en));
    expect(Object.keys(STATE_LABELS.el)).toHaveLength(12);
  });
  it("explain every error code, and an unknown one too", async () => {
    const fs = await import("node:fs");
    const schema = JSON.parse(fs.readFileSync(new URL("../../contracts/v1/error.schema.json", import.meta.url), "utf8"));
    for (const code of schema.properties.reasonCode.enum as string[]) expect(hasReason(code), code).toBe(true);
    expect(reasonText("SOMETHING_NEW", "en").next).toContain("SOMETHING_NEW");
    expect(reasonText("SOMETHING_NEW", "el").title).not.toContain("SOMETHING_NEW");
  });
});
