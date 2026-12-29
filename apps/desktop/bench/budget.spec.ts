import { join } from "node:path";
import { expect, test, type Browser } from "@playwright/test";
import { broken, lines, measure, serve, type Numbers, type Options } from "./measure";

const run = async (browser: Browser, options: Partial<Options> = {}): Promise<Partial<Numbers>> => {
  // The folder of the package: the tests are always started there.
  const { url, server } = await serve(join(process.cwd(), "build/demo"));
  try {
    return await measure(browser, { url, query: "scene=EXIT_ACTIVE&lang=el", starts: 5, quietSeconds: 5, dragSeconds: 2, minutes: 0, ...options });
  } finally {
    server.close();
  }
};

test("the interface stays inside its budget", async ({ browser }) => {
  const numbers = await run(browser);
  console.log(lines(numbers).map(([name, value]) => `  ${name}: ${value}`).join("\n"));
  expect(broken(numbers)).toEqual([]);
});

/** A budget that cannot be broken guards nothing. */
test.describe("the budget notices", () => {
  test("frames that nobody asked for", async ({ browser }) => {
    const numbers = await run(browser, {
      only: new Set(["idle", "hidden"]),
      spoil: () => {
        const loop = (): void => void window.requestAnimationFrame(loop);
        loop();
      },
    });
    expect(broken(numbers).join("\n")).toMatch(/idle, frames[\s\S]*hidden, frames/);
  });

  test("a slow start, a slow answer and a slow movement", async ({ browser }) => {
    const block = (): void => {
      const wait = (ms: number): void => {
        const until = performance.now() + ms;
        while (performance.now() < until);
      };
      document.addEventListener("DOMContentLoaded", () => wait(900));
      document.addEventListener("input", () => wait(25), true);
      document.addEventListener("pointermove", () => wait(60), true);
    };
    const found = broken(await run(browser, { only: new Set(["start", "search", "drag"]), starts: 2, spoil: block })).join("\n");
    for (const name of ["first useful screen", "globe visible", "search answer", "p95 between frames", "longest task"]) expect(found).toContain(name);
  });

  test("elements, listeners and files that a change of view should not cost", async ({ browser }) => {
    const leak = (): void => {
      const kept: unknown[] = [];
      document.addEventListener("click", () => {
        const more = Array.from({ length: 200 }, () => document.createElement("i"));
        kept.push(more, new Array(20_000).fill(Math.random()).map(String));
        window.addEventListener("resize", () => kept.length);
        void fetch("/index.html");
      });
    };
    const found = broken(await run(browser, { only: new Set(["memory"]), spoil: leak })).join("\n");
    for (const name of ["script memory", "living objects", "page elements", "event listeners", "files loaded again"]) expect(found).toContain(name);
  });

  test("graphics contexts and listeners that stay behind while measurements arrive", async ({ browser }) => {
    const leak = (): void => {
      const kept: unknown[] = [];
      let clicks = 0;
      document.addEventListener("click", () => {
        // After the first look, and only a few: after sixteen the browser takes the oldest one away, and that is the Earth.
        if (++clicks > 14 && kept.length < 5) kept.push(document.createElement("canvas").getContext("webgl2"));
        window.addEventListener("resize", () => kept.length);
      });
    };
    const found = broken(await run(browser, { only: new Set(["refresh"]), spoil: leak })).join("\n");
    for (const name of ["contexts alive at once", "contexts gained", "listeners gained with measurements"]) expect(found).toContain(name);
  });
});
