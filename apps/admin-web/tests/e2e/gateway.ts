import AxeBuilder from "@axe-core/playwright";
import { expect, test as base, type Page } from "@playwright/test";
import { spawn, type ChildProcess } from "node:child_process";
import { createInterface } from "node:readline";
import { binary, root } from "./build";

export const PASSWORD = "sun over the old bridge";

type Answer = Record<string, string>;

/** The real daemon above a simulated kernel. Each test has its own. */
export class Gateway {
  private waiting: ((answer: Answer) => void)[] = [];
  url = "";

  private constructor(private readonly process: ChildProcess) {
    createInterface({ input: process.stdout! }).on("line", (line) => this.waiting.shift()?.(JSON.parse(line) as Answer));
  }

  static async start(...flags: string[]): Promise<Gateway> {
    const g = new Gateway(spawn(binary, flags, { cwd: root, stdio: ["pipe", "pipe", "inherit"] }));
    g.url = (await new Promise<Answer>((done) => g.waiting.push(done)))["url"]!;
    return g;
  }

  async ask(command: { do: string; on?: boolean; id?: string; invite?: string }): Promise<Answer> {
    const answer = new Promise<Answer>((done) => this.waiting.push(done));
    this.process.stdin!.write(`${JSON.stringify(command)}\n`);
    const got = await answer;
    if (got["error"]) throw new Error(got["error"]);
    return got;
  }

  async stop(): Promise<void> {
    if (this.process.exitCode !== null) return;
    const gone = new Promise((done) => this.process.once("exit", done));
    this.process.stdin!.end();
    await gone;
  }
}

export const test = base.extend<{ gateway: Gateway; problems: string[]; owner: Page }>({
  gateway: async ({}, use) => {
    const g = await Gateway.start();
    await use(g);
    await g.stop();
  },
  /** Anything the browser refuses or complains about fails the test. */
  problems: [
    async ({ page }, use) => {
      const seen: string[] = [];
      page.on("pageerror", (e) => seen.push(String(e)));
      page.on("console", (m) => {
        // A refusal or a broken line the test provokes is logged by the browser as well.
        if (m.type() === "error" && !/status of (401|403|404|409|422|429|500|503)|Failed to load resource: net::ERR_/.test(m.text())) seen.push(m.text());
      });
      await use(seen);
      expect(seen).toEqual([]);
    },
    { auto: true },
  ],
  /** The panel in English, set up and signed in. */
  owner: async ({ page, gateway }, use) => {
    await page.addInitScript(() => localStorage.setItem("cave-panel-look", JSON.stringify({ lang: "en", theme: "light" })));
    await page.goto(gateway.url);
    const { code } = await gateway.ask({ do: "code" });
    await page.getByLabel("One-time code").fill(code!);
    await page.locator('input[name="password"]').fill(PASSWORD);
    await page.getByRole("button", { name: "Finish the setup" }).click();
    await expect(page.getByRole("navigation")).toBeVisible();
    await use(page);
  },
});
export { expect };

/**
 * The rules of axe for everybody who cannot see or use a mouse. Not in Firefox on Linux:
 * axe itself makes the page of a device crash there, every time, and without axe the same
 * tests pass every time. Chromium looks at the same pages with the same rules.
 */
export async function noBarriers(page: Page): Promise<void> {
  if (page.context().browser()?.browserType().name() === "firefox") return;
  // A colour halfway through its transition is nobody's colour.
  await page.evaluate(() => Promise.allSettled(document.getAnimations().filter((a) => a.effect?.getTiming().iterations !== Infinity).map((a) => a.finished)));
  const { violations } = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"]).analyze();
  expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(" ")).join(", ")}`)).toEqual([]);
}

export async function join(owner: Page, gateway: Gateway, name: string, stay?: string): Promise<void> {
  await owner.getByRole("link", { name: "Devices" }).click();
  await owner.getByRole("button", { name: "Invite a device" }).click();
  const dialog = owner.getByRole("dialog");
  await dialog.getByLabel("Name of the device").fill(name);
  if (stay) await dialog.getByLabel("How long it stays").selectOption(stay);
  await dialog.getByRole("button", { name: "Create the invitation" }).click();
  const invite = (await dialog.getByRole("group", { name: "Invitation" }).textContent())!;
  const { key } = await gateway.ask({ do: "key", id: name });
  await dialog.getByLabel("The device's public key").fill(key!);
  await dialog.getByRole("button", { name: "It matches, accept the device" }).click();
  await expect(dialog.getByRole("heading", { name: "3. Confirm on the device" })).toBeVisible();
  await gateway.ask({ do: "join", invite });
  await expect(dialog.getByText(`“${name}” has joined`)).toBeVisible();
  await dialog.getByRole("button", { name: "Done" }).click();
}
