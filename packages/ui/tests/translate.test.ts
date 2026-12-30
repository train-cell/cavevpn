import { describe, expect, it } from "vitest";
import { EXPLAINED, LACKING } from "../src/i18n/explain.gen";
import { OWN_REASONS } from "../src/i18n/reasons";
import { STATE_LABELS, errorText, hasReason, lackText, reasonText } from "../src/i18n/state";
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
    // The help lists no codes, so nobody is sent there.
    expect(reasonText("SOMETHING_NEW", "en").next).toMatch(/Update it.*report the code/);
    expect(reasonText("SOMETHING_NEW", "en").next).not.toMatch(/Help/);
    expect(reasonText("SOMETHING_NEW", "el").next).not.toMatch(/βοήθεια/i);
  });
  it("say what the service says, word for word", async () => {
    const [fs, { TARGET, readTables, reasonsSource, titleAndNext }] = [await import("node:fs"), await import("../scripts/reasons")];
    expect(fs.readFileSync(TARGET, "utf8")).toBe(reasonsSource(...readTables()));
    expect(titleAndNext("It broke. The old one stays.", "Try later.")).toEqual(["It broke", "The old one stays. Try later."]);
    const [table, missing] = readTables();
    expect(() => reasonsSource('\t{"NEW_CODE", Details, somethingElse},\n', missing)).toThrow("read 0 of 1 rows");
    expect(() => reasonsSource(table, `${missing}\t{"a new thing", Computer, somethingElse},\n`)).toThrow(/read (\d+) of (?!\1)\d+ rows/);
  });
  it("have a version of our own only for the fixed titles", () => {
    expect(Object.keys(OWN_REASONS)).toEqual(["PERMISSION_DENIED", "POLICY_MANAGED", "AGENT_UNREACHABLE", "PROFILE_UNSUPPORTED", "STALE_REVISION", "NO_SAFE_EXIT", "DNS_UNAVAILABLE", "EXIT_MISMATCH", "VERIFIER_UNREACHABLE", "UPDATE_REJECTED", "RESTORE_CONFLICT", "STORAGE_FULL"]);
    for (const code of Object.keys(OWN_REASONS)) expect(Object.hasOwn(EXPLAINED, code), code).toBe(true);
  });
  it("name the exact reason of an error, and never explain an unknown one with the words of its class", () => {
    expect(errorText({ reasonCode: "INTERNAL", safeParams: { reason: "SECRET_NOT_SAVED" } }, "en").title).toBe("The key was not saved");
    expect(errorText({ reasonCode: "EXIT_MISMATCH", safeParams: { reason: "NOT_KNOWN_YET" } }, "en").next).toContain("NOT_KNOWN_YET");
    expect(errorText({ reasonCode: "INVALID_REQUEST", safeParams: { reason: "some text of a system", field: "label" } }, "en")).toEqual(reasonText("INVALID_REQUEST", "en"));
    expect(errorText({ reasonCode: "BUSY" }, "el")).toEqual(reasonText("BUSY", "el"));
  });
  it("say what a computer or an exit lacks", () => {
    const refusal = { reasonCode: "PROFILE_UNSUPPORTED", safeParams: { missing: ["guard-before-network"] } } as const;
    expect(errorText(refusal, "en")).toEqual({ title: reasonText("PROFILE_UNSUPPORTED", "en").title, next: "macOS cannot close the network before it opens, so there is no strict protection here. Choose a profile without strict protection." });
    expect(errorText(refusal, "el").next).toContain("αυστηρή προστασία");
    // Two accounts with the same sentence are one sentence.
    expect(lackText(["cavevpn-dns-account", "_cavevpndns-account"], "en")).toBe(lackText(["cavevpn-dns-account"], "en"));
    expect(lackText(["something-new"], "en")).toContain("something-new");
    // What to do about several of them is said once, after the last one.
    const filters = lackText(["filter-malware", "dns-provider", "filter-phishing"], "en");
    expect(filters).toMatch(/malware.*phishing.*Filters are turned on.*/);
    expect(filters.match(/Filters are turned on/g)).toHaveLength(1);
    for (const [name, texts] of Object.entries(LACKING)) for (const text of [texts[0], texts[2]]) expect(text, name).not.toBe("");
  });
  it("never show text of a system that came in place of a name", () => {
    const next = errorText({ reasonCode: "PROFILE_UNSUPPORTED", safeParams: { missing: ["open /etc/pf.conf: permission denied", 7, null] } }, "en").next;
    expect(next).toBe(reasonText("PROFILE_UNSUPPORTED", "en").next);
  });
});
