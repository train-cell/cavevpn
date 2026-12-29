import { readFileSync } from "node:fs";
import AxeBuilder from "@axe-core/playwright";
import { expect, test as base, type Locator, type Page } from "@playwright/test";
import type { AgentEvent, Command, LinkState, Snapshot } from "@cavevpn/contracts";
import type {} from "../src/demo/start";
import type { SceneName } from "../src/demo/data";

/** The finished release build. Playwright runs in the folder of the app. */
export const DIST = `${process.cwd()}/dist/`;

/** For the release build, which has no scripted agent to talk to. */
export const plain = base;
export { AxeBuilder, expect };
export type { Locator, Page };

/** The height of the demo banner, which a release does not have. */
export const BANNER = 32;

/** `null` leaves a default out. */
type Query = Record<string, string | number | true | null>;

const NAMES: readonly (readonly [RegExp, string])[] = [
  [/"draft-demo"/g, '"$handle"'],
  [/"exit-\d+"/g, '"$exit"'],
  [/"chg-\d+"/g, '"$change"'],
  [/"profile-[0-9a-f]{16}"/g, '"$profile"'],
  [/"gw-1"/g, '"$gateway"'],
  [/"draftHash":"demo"/g, '"draftHash":"$hash"'],
  [/"resolverId":"quad9"/g, '"resolverId":"$provider"'],
];

/** What the window has to send for one purpose. The tests of the engine play the same file against the real service. */
export function flow(name: string): unknown[] {
  const { requests } = JSON.parse(readFileSync(`${process.cwd()}/../../packages/contracts/v1/flows/${name}.json`, "utf8")) as { requests: { command: string; payload: unknown }[] };
  return requests.map(({ command, payload }) => ({ command, payload }));
}

export class Cave {
  readonly problems: string[] = [];

  constructor(readonly page: Page) {
    page.on("console", (message) => {
      if (message.type() !== "error" && message.type() !== "warning") return;
      // Playwright hides the text cursor with its own style, and the policy of the page rightly refuses it.
      if (/Refused to apply a stylesheet/.test(message.text()) && this.picturing) return;
      // WebKit and SwiftShader talk about the graphics card. That is not about the page.
      if (/GL Driver Message|WebGL: context|GPU stall/i.test(message.text())) return;
      this.problems.push(`${message.type()}: ${message.text()}`);
    });
    page.on("pageerror", (error) => {
      // WebKit words a download that a new page stopped as a refusal, also for the page's own files.
      if (/127\.0\.0\.1:\d+\/\S+ due to access control checks/.test(error.message)) return;
      this.problems.push(`page error: ${error.message}`);
    });
    page.on("request", (request) => {
      const { protocol, hostname } = new URL(request.url());
      if (!["data:", "blob:"].includes(protocol) && hostname !== "127.0.0.1") this.problems.push(`request to another address: ${request.url()}`);
    });
  }
  private picturing = false;

  /** Opens the demo with a stopped clock. A page name goes behind the `#`. */
  async open(query: Query = {}, view = ""): Promise<void> {
    const all = new URLSearchParams(
      Object.entries({ freeze: true, motion: "off", ...query } as Query)
        .filter(([, value]) => value !== null)
        .map(([name, value]) => [name, value === true ? "" : String(value)]),
    );
    await this.page.goto(`/?${all.toString()}${view ? `#/${view}` : ""}`);
    await this.page.locator(".app").waitFor();
    await this.page.evaluate(() => document.fonts.ready.then(() => undefined));
  }

  get main(): Locator {
    return this.page.getByTestId("main-action");
  }
  get status(): Locator {
    return this.page.getByTestId("status");
  }
  get panel(): Locator {
    return this.page.getByTestId("panel");
  }
  fact(id: "exit" | "dns" | "ipv6" | "block"): Locator {
    return this.page.getByTestId(`fact-${id}`);
  }
  get search(): Locator {
    return this.page.locator("#place-search");
  }
  row(name: string | RegExp): Locator {
    return this.page.locator(".places [data-row]").filter({ hasText: name });
  }

  /**
   * Types into the search. On the first page of a cold start, WebKit under test
   * sometimes drops typed text before the page sees any event, so this looks again.
   */
  async find(text: string): Promise<void> {
    await expect(async () => {
      await this.search.fill(text);
      await expect(this.search).toHaveValue(text, { timeout: 300 });
    }).toPass({ timeout: base.info().project.timeout / 6 });
  }

  /** Chooses an exit the way a person does who knows its name. */
  async pick(name: string): Promise<void> {
    await this.find(name);
    await this.row(name).first().click();
    await this.search.fill("");
  }

  /** Commands that the window sent, without the reading ones. */
  async sent(): Promise<{ command: Command; payload: unknown }[]> {
    const all = await this.page.evaluate(() => window.caveDemo!.agent.log.map((entry) => ({ command: entry.command, payload: entry.payload })));
    const reading = /\.(list|snapshot|get|status|inspect|summary|results|deviceKey|explain)$/;
    return all.filter((entry) => !reading.test(entry.command));
  }
  /** The same without the names that only the service knows, to compare it with a flow. */
  async flow(): Promise<unknown[]> {
    return (await this.sent()).map(({ command, payload }) => JSON.parse(NAMES.reduce((text, [from, to]) => text.replaceAll(from, to), JSON.stringify({ command, payload }))));
  }
  async commands(): Promise<Command[]> {
    return (await this.sent()).map((entry) => entry.command);
  }
  advance(ms: number): Promise<void> {
    return this.page.evaluate((time) => window.caveDemo!.clock.advance(time), ms);
  }
  show(scene: SceneName): Promise<void> {
    return this.page.evaluate((name) => window.caveDemo!.agent.show(name), scene);
  }
  link(state: LinkState): Promise<void> {
    return this.page.evaluate((next) => window.caveDemo!.agent.setLink(next), state);
  }
  /** The map has drawn and rests. */
  async mapReady(): Promise<void> {
    await this.page.waitForFunction(() => {
      const { maps, index } = window.caveDemo!;
      return maps.size > 0 && index.hasCities && [...maps].every((map) => map.settled);
    }, undefined, { timeout: base.info().project.timeout / 2 });
    // One more turn of the page, so that what arrived last is drawn as well.
    await this.page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
    await this.page.waitForFunction(() => [...window.caveDemo!.maps].every((map) => map.settled));
  }
  /** Takes the drawn Earth out of a picture, so that everything around it can be compared exactly. */
  async withoutGlobe(): Promise<void> {
    await this.page.evaluate(() => {
      for (const canvas of document.querySelectorAll("canvas")) canvas.style.visibility = "hidden";
    });
  }
  async picture(target: Page | Locator, name: string, options: { fullPage?: boolean; maxDiffPixels?: number | undefined; maxDiffPixelRatio?: number; timeout?: number } = {}): Promise<void> {
    this.picturing = true;
    try {
      await expect(target as Page).toHaveScreenshot(`${name}.png`, options);
    } finally {
      this.picturing = false;
    }
  }
}

/**
 * What WebKit under test understands and Playwright offers only for the start
 * of a page: another density and another zone. A person changes both while the
 * window is open. This uses the inside of the pinned Playwright, so a new
 * version may need another way.
 */
interface Inside {
  delegate: Record<"_session" | "_pageProxySession", { send(method: string, params: object): Promise<void> }>;
}
export const inside = (page: Page): Inside["delegate"] => (page as unknown as { _connection: { toImpl(page: Page): Inside } })._connection.toImpl(page).delegate;

/** Gives a way to take the computer to another time zone. The page must come from a context without a zone of its own. */
export async function travel(page: Page, browserName: string): Promise<(zone: string) => Promise<unknown>> {
  if (browserName !== "chromium") return (timeZone) => inside(page)._session.send("Page.setTimeZone", { timeZone });
  const cdp = await page.context().newCDPSession(page);
  return (timezoneId) => cdp.send("Emulation.setTimezoneOverride", { timezoneId });
}

export const test = base.extend<{ cave: Cave; globe: boolean }>({
  /** Tests of the globe itself always draw it. Elsewhere the flat map stands in for it when the processor would have to draw. */
  globe: [true, { option: true }],
  cave: async ({ page, globe }, use) => {
    const cave = new Cave(page);
    if (!globe) await page.addInitScript(() => localStorage.getItem("cavevpn.map") ?? localStorage.setItem("cavevpn.map", '"flat"'));
    await use(cave);
    expect(cave.problems, "the page logged nothing and asked nobody outside").toEqual([]);
  },
});

export const STATES: readonly Snapshot["state"][] = ["OFF", "LOCAL_FILTERS", "CONNECTING", "CHECKING", "HOME_ACTIVE", "EXIT_ACTIVE", "DEGRADED", "PAUSED", "BLOCKED", "DISCONNECTING", "RECOVERING", "ERROR"];
export const PAGES = ["profiles", "filters", "firewall", "devices", "metrics", "settings", "help", "recovery"] as const;
export type { AgentEvent };
