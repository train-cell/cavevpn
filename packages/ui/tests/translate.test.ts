import { describe, expect, it } from "vitest";
import { EXPLAINED } from "../src/i18n/explain.gen";
import { OWN_REASONS } from "../src/i18n/reasons";
import { STATE_LABELS, errorText, hasReason, reasonText } from "../src/i18n/state";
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
  it("say what the service says, word for word", async () => {
    const [fs, { TARGET, readTable, reasonsSource, titleAndNext }] = [await import("node:fs"), await import("../scripts/reasons")];
    expect(fs.readFileSync(TARGET, "utf8")).toBe(reasonsSource(readTable()));
    expect(titleAndNext("It broke. The old one stays.", "Try later.")).toEqual(["It broke", "The old one stays. Try later."]);
    expect(() => reasonsSource('\t{"NEW_CODE", Details, somethingElse},\n')).toThrow("read 0 of 1 rows");
  });
  it("have a version of our own only for the fixed titles and for what the service does not explain", () => {
    const twice = Object.keys(OWN_REASONS).filter((code) => Object.hasOwn(EXPLAINED, code));
    expect(twice).toEqual(["PERMISSION_DENIED", "POLICY_MANAGED", "AGENT_UNREACHABLE", "PROFILE_UNSUPPORTED", "STALE_REVISION", "NO_SAFE_EXIT", "DNS_UNAVAILABLE", "EXIT_MISMATCH", "VERIFIER_UNREACHABLE", "UPDATE_REJECTED", "RESTORE_CONFLICT", "STORAGE_FULL"]);
  });
  it("name the exact reason of an error, and never explain an unknown one with the words of its class", () => {
    expect(errorText({ reasonCode: "INTERNAL", safeParams: { reason: "SECRET_NOT_SAVED" } }, "en").title).toBe("The key was not saved");
    expect(errorText({ reasonCode: "EXIT_MISMATCH", safeParams: { reason: "NOT_KNOWN_YET" } }, "en").next).toContain("NOT_KNOWN_YET");
    expect(errorText({ reasonCode: "INVALID_REQUEST", safeParams: { reason: "some text of a system", field: "label" } }, "en")).toEqual(reasonText("INVALID_REQUEST", "en"));
    expect(errorText({ reasonCode: "BUSY" }, "el")).toEqual(reasonText("BUSY", "el"));
  });
});
