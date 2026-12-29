import { expect, test as base, type Locator, type Page } from "@playwright/test";
import type { AgentEvent, Command, LinkState, Snapshot } from "@cavevpn/contracts";
import type {} from "../src/demo/start";
import type { SceneName } from "../src/demo/data";

export { expect };
export type { Locator, Page };

/** The height of the demo banner, which a release does not have. */
export const BANNER = 32;

type Query = Record<string, string | number | true | undefined>;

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
      if (/^\/127\.0\.0\.1:\d+\/assets\/.* due to access control checks/.test(error.message)) return;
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
    const all = new URLSearchParams({ freeze: "", motion: "off", ...Object.fromEntries(Object.entries(query).filter(([, v]) => v !== undefined).map(([k, v]) => [k, v === true ? "" : String(v)])) });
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

  /** Commands that the window sent, without the reading ones. */
  async sent(): Promise<{ command: Command; payload: unknown }[]> {
    const all = await this.page.evaluate(() => window.caveDemo!.agent.log.map((entry) => ({ command: entry.command, payload: entry.payload })));
    const reading = /\.(list|snapshot|get|status|inspect|summary|deviceKey|explain)$/;
    return all.filter((entry) => !reading.test(entry.command));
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
    await expect(this.page.getByTestId("map")).toHaveAttribute("data-status", /globe|flat/, { timeout: 15_000 });
    await this.page.waitForFunction(async () => {
      const frames = (): number => [...window.caveDemo!.maps].reduce((sum, map) => sum + map.frames, 0);
      const before = frames();
      await new Promise((done) => setTimeout(done, 250));
      return before > 0 && frames() === before;
    }, undefined, { timeout: 15_000 });
  }
  async picture(target: Page | Locator, name: string, options: { fullPage?: boolean; mask?: Locator[]; maxDiffPixelRatio?: number } = {}): Promise<void> {
    this.picturing = true;
    try {
      await expect(target as Page).toHaveScreenshot(`${name}.png`, options);
    } finally {
      this.picturing = false;
    }
  }
}

export const test = base.extend<{ cave: Cave }>({
  cave: async ({ page }, use) => {
    const cave = new Cave(page);
    await use(cave);
    expect(cave.problems, "the page logged nothing and asked nobody outside").toEqual([]);
  },
});

export const STATES: readonly Snapshot["state"][] = ["OFF", "LOCAL_FILTERS", "CONNECTING", "CHECKING", "HOME_ACTIVE", "EXIT_ACTIVE", "DEGRADED", "PAUSED", "BLOCKED", "DISCONNECTING", "RECOVERING", "ERROR"];
export const PAGES = ["profiles", "filters", "firewall", "devices", "metrics", "settings", "help", "recovery"] as const;
export type { AgentEvent };
