// Measures one or more finished builds under the same conditions and prints them side by side.
//
// It needs nothing from a build except its folder, so an older version is
// built in a checkout of its own and named here:
//
//   node bench/run.mjs new=build/demo old=/path/to/the/old/dist
//   node bench/run.mjs new=build/demo --minutes 10 --only memory
//
// Options: --starts 10  --quiet 10  --drag 3  --minutes 0  --changes 50,100,200  --rest 30
//          --only start,search,drag,close,idle,hidden,memory,refresh
//          --query "scene=EXIT_ACTIVE&lang=el"  --headed  --json file
import { writeFileSync } from "node:fs";
import { cpus, loadavg } from "node:os";
import { resolve } from "node:path";
import { parseArgs } from "node:util";
import { chromium } from "@playwright/test";
import { lines, measure, serve } from "./measure.ts";

const { values, positionals } = parseArgs({
  allowPositionals: true,
  options: { starts: { type: "string", default: "10" }, quiet: { type: "string", default: "10" }, drag: { type: "string", default: "3" }, minutes: { type: "string", default: "0" }, changes: { type: "string", default: "50,100,200" }, rest: { type: "string", default: "30" }, only: { type: "string" }, query: { type: "string", default: "scene=EXIT_ACTIVE&lang=el" }, headed: { type: "boolean", default: false }, json: { type: "string" } },
});
const builds = (positionals.length ? positionals : ["new=build/demo"]).map((text) => {
  const at = text.indexOf("=");
  return at < 0 ? { label: text, folder: resolve(text) } : { label: text.slice(0, at), folder: resolve(text.slice(at + 1)) };
});
const load = () => loadavg()[0] / cpus().length;
if (load() > 0.5) console.warn(`This computer is busy (load ${loadavg()[0].toFixed(1)} on ${cpus().length} cores). Times will be longer than they are.`);

const args = process.platform === "darwin" ? ["--use-angle=metal"] : [];
const results = {};
for (const { label, folder } of builds) {
  const { url, server } = await serve(folder);
  const browser = await chromium.launch({ channel: "chromium", headless: !values.headed, args });
  try {
    const before = load();
    const numbers = await measure(browser, { url, query: values.query, starts: Number(values.starts), quietSeconds: Number(values.quiet), dragSeconds: Number(values.drag), minutes: Number(values.minutes), changes: values.changes.split(",").map(Number), restSeconds: Number(values.rest), ...(values.only ? { only: new Set(values.only.split(",")) } : {}) });
    results[label] = { ...numbers, load: [before, load()] };
  } finally {
    await browser.close();
    server.close();
  }
}
const rows = new Map();
for (const label of Object.keys(results)) for (const [name, value] of lines(results[label])) rows.set(name, { ...rows.get(name), [label]: value });
const labels = Object.keys(results);
console.log(`| | ${labels.join(" | ")} |\n|---|${labels.map(() => "---").join("|")}|`);
for (const [name, row] of rows) console.log(`| ${name} | ${labels.map((label) => row[label] ?? "").join(" | ")} |`);
for (const label of labels) console.log(`${label}: graphics ${results[label].graphics}, load for each core ${results[label].load.map((n) => n.toFixed(2)).join(" to ")}`);
if (values.json) writeFileSync(values.json, JSON.stringify(results, null, 2));
