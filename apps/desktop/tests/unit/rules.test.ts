import { describe, expect, it } from "vitest";
import { demoBinding, demoExits, demoProfiles } from "../../src/demo/data";
import { EXIT_SERVER, RECOVERY, systemOf } from "../../src/lib/commands";
import { readDomain } from "../../src/lib/domain";
import { formatAge, formatBytes, formatDuration, formatRate } from "../../src/lib/format";
import { isLocalTarget } from "../../src/lib/localTarget";
import { COMBINED_LOCKS, dnsOf, profileIssues, sameProfile, withPreset, withRoute } from "../../src/state/profileRules";
import { themeOf, viewFromHash } from "../../src/state/ui";

const exits = demoExits();
const direct = demoProfiles()[0]!;

describe("a profile that asks for strict protection", () => {
  const strict = { ...demoProfiles().find((p) => p.profileId === "prof-movie")! };
  it("is named as a problem where the computer cannot keep it, and is not changed", () => {
    const before = structuredClone(strict);
    expect(profileIssues(strict, demoExits(), null, ["guard-before-network"])).toEqual({ failureMode: "strict" });
    expect(strict).toEqual(before);
    expect(profileIssues(withPreset(strict, "combined"), demoExits(), null, ["guard-before-network"]).failureMode).toBe("strict");
    expect(profileIssues({ ...strict, failureMode: "manual" }, demoExits(), null, ["guard-before-network"])).toEqual({});
  });
  it("is no problem where the computer can, or has not said", () => {
    expect(profileIssues(strict, demoExits(), null, [])).toEqual({});
    expect(profileIssues(strict, demoExits(), null, null)).toEqual({});
  });
  it("needs a VPN", () => {
    expect(profileIssues({ ...strict, routingMode: "LOCAL_FILTER", dnsPolicy: "local-filter" }, demoExits(), null, []).failureMode).toBe("strict-tunnel");
  });
});

describe("profiles", () => {
  it("puts each problem on its own field", () => {
    expect(profileIssues(direct, exits, null, [])).toEqual({});
    expect(profileIssues({ ...direct, displayName: " " }, exits, null, [])).toEqual({ displayName: "name" });
    expect(profileIssues({ ...direct, routingMode: "LOCAL_FILTER" }, exits, null, [])).toEqual({ dnsPolicy: "dns-tunnel-local" });
    expect(profileIssues({ ...direct, preferredExitId: "exit-nyc-2" }, exits, null, [])).toEqual({ dnsPolicy: "dns-tunnel" });
    expect(profileIssues({ ...direct, preferredExitId: "gone" }, exits, null, [])).toEqual({ preferredExitId: "exit" });
    expect(profileIssues({ ...direct, dnsPolicy: "gateway" }, exits, null, [])).toEqual({ dnsPolicy: "dns-gateway" });
    expect(profileIssues({ ...direct, preset: "combined" }, exits, null, [])).toEqual({ dnsPolicy: "dns-combined" });
    expect(profileIssues({ ...direct, routingMode: "LOCAL_FILTER", dnsPolicy: "local-filter", preset: "movie" }, exits, null, [])).toEqual({ routingMode: "movie" });
    const home = { ...direct, routingMode: "HOME_GATEWAY" as const };
    expect(profileIssues(home, exits, null, [])).toEqual({ dnsPolicy: "dns-route" });
    expect(profileIssues({ ...home, dnsPolicy: "gateway" }, exits, null, [])).toEqual({});
    expect(profileIssues({ ...home, dnsPolicy: "gateway", preset: "combined" }, exits, null, [])).toEqual({ routingMode: "combined" });
    for (const [gap, issue] of [["none", "gateway"], ["unread", "gateway"], ["pending", "gateway-pending"], ["ended", "gateway-ended"], ["other", "gateway-other"]] as const) {
      expect(profileIssues({ ...home, dnsPolicy: "gateway" }, exits, gap, [])).toEqual({ routingMode: issue });
    }
  });
  describe("another route", () => {
    const binding = demoBinding("active");
    const own = { ...direct, preferredExitId: "exit-fra", allowedExitIds: ["exit-fra", "exit-ams"], blockWithoutExitIp: true };
    it("names the gateway that was joined, and nothing that only an exit of this computer has", () => {
      for (const mode of ["HOME_GATEWAY", "GATEWAY_EXIT"] as const) {
        const through = withRoute(own, mode, binding, own);
        expect(through).toMatchObject({ routingMode: mode, gatewayId: "gw-1", dnsPolicy: "gateway", preferredExitId: null, allowedExitIds: [] });
        // Behind the gateway there is an address to compare only when there is an exit.
        expect(through.blockWithoutExitIp).toBe(mode === "GATEWAY_EXIT");
        expect(withRoute(own, mode, null, own).gatewayId).toBeNull();
      }
    });
    it("lets go of the gateway, and finds everything as it was saved", () => {
      const through = withRoute(own, "HOME_GATEWAY", binding, own);
      expect(sameProfile(withRoute(through, "DIRECT", binding, own), own)).toBe(true);
      const saved = demoProfiles().find((p) => p.profileId === "prof-home")!;
      expect(withRoute(saved, "DIRECT", binding, saved)).toMatchObject({ gatewayId: null, dnsPolicy: "tunnel" });
      expect(withRoute(saved, "LOCAL_FILTER", binding, saved)).toMatchObject({ gatewayId: null, dnsPolicy: "local-filter" });
      expect(sameProfile(withRoute(withRoute(saved, "DIRECT", null, saved), "HOME_GATEWAY", null, saved), saved)).toBe(true);
    });
    it("never leaves a pair of settings that the service refuses", () => {
      for (const mode of ["DIRECT", "HOME_GATEWAY", "GATEWAY_EXIT", "LOCAL_FILTER"] as const) {
        for (const preset of ["none", "movie", "combined"] as const) {
          const drafts = [withPreset(withRoute(own, mode, binding, own), preset), withRoute(withPreset(own, preset), mode, binding, own)];
          for (const draft of drafts) {
            expect(dnsOf(draft), `${mode} ${preset}`).toContain(draft.dnsPolicy);
            const { dnsPolicy, preferredExitId } = profileIssues(draft, exits, null, []);
            expect([dnsPolicy, preferredExitId], `${mode} ${preset}`).toEqual([undefined, undefined]);
          }
        }
      }
    });
  });
  it("locks the safety fields of combined protection and leaves them alone for a movie", () => {
    expect(withPreset({ ...direct, failureMode: "manual", lanAccess: true }, "combined")).toMatchObject(COMBINED_LOCKS);
    const movie = withPreset(direct, "movie");
    expect(sameProfile({ ...movie, preset: direct.preset }, direct)).toBe(true);
  });
});

describe("what a person types", () => {
  it("reads a domain out of a pasted address and nothing else", () => {
    expect(readDomain(" https://Ads.Example.org/path?q=1 ")).toBe("ads.example.org");
    expect(readDomain("παράδειγμα.gr")).toMatch(/^xn--.*\.gr$/);
    for (const bad of ["", "example", "10.0.0.1", "a b.gr", "-a.gr", "[::1]", "http://"]) expect(readDomain(bad)).toBeNull();
  });
  it("accepts only targets that stay in the local network", () => {
    for (const good of ["192.168.1.4", "10.0.0.0/8", "172.16.0.0/12", "169.254.1.1", "fd12::1", "fe80::1"]) expect(isLocalTarget(good)).toBe(true);
    for (const bad of ["8.8.8.8", "0.0.0.0/0", "10.0.0.0/4", "172.32.0.1", "192.168.1.300", "2001:db8::1", "::/0", "printer", ""]) expect(isLocalTarget(bad)).toBe(false);
  });
});

describe("numbers", () => {
  it("writes them the way each language does", () => {
    expect(formatRate(1_562_500, "el")).toBe("12,5 Mbps");
    expect(formatRate(1_562_500, "en")).toBe("12.5 Mbps");
    expect(formatDuration(3_725_000)).toBe("1:02:05");
    expect(formatBytes(1_500_000, "en")).toMatch(/^1\.5\sMB$/);
    expect(formatAge("2026-12-29T10:00:00Z", Date.parse("2026-12-29T10:00:12Z"), "en")).toBe("12 s ago");
  });
});

describe("commands", () => {
  it("are the ones that the programs know", () => {
    expect(EXIT_SERVER.init("KEY")).toBe("sudo cavectl exit init --device-key KEY");
    expect(EXIT_SERVER.add("KEY")).toBe("sudo cavectl exit add --device-key KEY");
    expect(EXIT_SERVER.confirm).toBe("sudo cavectl exit confirm");
    expect(RECOVERY.linux).toEqual({ inspect: "sudo cavevpn doctor", restore: "sudo cavevpn recover" });
    expect(RECOVERY.macos).toEqual(RECOVERY.linux);
    expect(RECOVERY.windows.restore).toBe('& "$env:ProgramFiles\\Cave VPN\\cavevpn.exe" recover');
  });
  it("match the system of the window", () => {
    expect(systemOf("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15")).toBe("macos");
    expect(systemOf("Mozilla/5.0 (Windows NT 10.0; Win64; x64) Edg/131")).toBe("windows");
    expect(systemOf("Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/605.1.15")).toBe("linux");
  });
});

describe("the window", () => {
  it("opens only pages that exist", () => {
    expect(viewFromHash("#/filters")).toBe("filters");
    expect(viewFromHash("#/<script>")).toBe("map");
  });
  it("prefers the contrast that the system asks for", () => {
    expect(themeOf({ language: "el", theme: "system", reducedMotion: "system" }, { light: true, contrast: true })).toBe("high-contrast");
    expect(themeOf({ language: "el", theme: "light", reducedMotion: "system" }, { light: false, contrast: false })).toBe("light");
  });
});
