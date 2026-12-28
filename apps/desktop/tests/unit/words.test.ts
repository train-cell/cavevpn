import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { hasReason } from "@cavevpn/ui";
import { DemoAgent } from "../../src/demo/agent";
import { readOptions } from "../../src/demo/start";
import { DemoClock } from "../../src/demo/clock";
import { ruleText, serviceText, targetText } from "../../src/state/lanRules";
import { pathText } from "../../src/views/parts";

const go = (file: string): string => readFileSync(new URL(`../../../../internal/engine/${file}`, import.meta.url), "utf8");
const all = (text: string, pattern: RegExp): string[] => [...new Set([...text.matchAll(pattern)].map((m) => m[1]!))];

/** The demo invents a computer. It must not invent words: a page that knows only those shows bare codes in the real app. */
describe("the words of the service", () => {
  const policy = go("policy.go");
  const rules = policy.slice(policy.indexOf("func (e *Engine) rules()"));

  it("have a text for every field of a preview", () => {
    const paths = all(policy, /\bline\("([^"]+)"/g).map((path) => (path === "filters." ? "filters.ads" : path));
    expect(paths.length).toBeGreaterThan(14);
    for (const path of paths) expect(pathText(path, "en"), path).not.toBe(path);
  });

  it("have a text for every note of a preview and every basic rule", () => {
    const codes = [...all(policy, /Warnings, "([A-Z_]+)"/g), ...all(policy, /, "([A-Z_]+)"\},\n/g), ...all(rules, /Reason: "([A-Z_]+)"/g), ...all(policy, /return "(RULE_[A-Z_]+)"/g)];
    expect(codes).toEqual(expect.arrayContaining(["AFTER_THE_PAUSE", "ONLY_ON_THIS_NETWORK", "RULE_OTHER_NETWORK", "RULE_NAMES_NO_NETWORK", "TUNNEL_ONLY"]));
    for (const code of codes) expect(hasReason(code), code).toBe(true);
  });

  it("have a text for every target and service", () => {
    for (const code of all(rules, /Destination: "([^"]+)"/g)) expect(targetText(code, "en"), code).not.toBe(code);
    const services = [...all(rules, /Service: "([^"]+)"/g), ...all(policy.slice(policy.indexOf("var servicePorts")), /^\t"([a-z-]+)":/gm)];
    expect(services).toEqual(expect.arrayContaining(["any", "dhcp", "any-lan", "printer", "cast"]));
    for (const code of services) expect(serviceText(code, "en"), code).not.toBe(code);
    expect(ruleText("192.168.1.20/32 custom-port tcp/8080", "en")).toBe("192.168.1.20, TCP 8080");
    expect(targetText("fd00::/32", "en")).toBe("fd00::/32");
  });

  it("are the ones that the demo uses", async () => {
    const agent = new DemoAgent(new DemoClock(true), readOptions(new URLSearchParams("moved")));
    const { rules: shown } = await agent.call("service.status", {});
    expect(shown.filter((r) => r.builtin).map((r) => r.reason)).toEqual(all(rules, /Reason: "([A-Z_]+)"/g));
    const { providers } = await agent.call("filters.list", {});
    for (const provider of providers) expect(provider.sees).toEqual(all(go("settings.go"), /Sees: \[\]string\{([^}]+)\}/g)[0]!.split(", ").map((s) => s.replaceAll('"', "")));
  });
});
