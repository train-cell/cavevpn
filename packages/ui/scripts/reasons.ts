import fs from "node:fs";

/**
 * The service explains every reason code in internal/explain/table.go. The
 * window shows the same words, so they are copied from there and written once:
 *   node packages/ui/scripts/write-reasons.mjs
 * A test fails when the copy is old.
 */
export const TARGET = new URL("../src/i18n/explain.gen.ts", import.meta.url);
export const readTable = (): string => fs.readFileSync(new URL("../../../internal/explain/table.go", import.meta.url), "utf8");

const TEXT = String.raw`Text\{("(?:[^"\\]|\\.)*"), ("(?:[^"\\]|\\.)*")\}`;
const ROW = new RegExp(String.raw`^\t\{"([A-Z][A-Z0-9_]*)", \w+, ${TEXT}, ${TEXT}\},$`, "gm");

/** The first sentence is the title. What follows it joins the advice, so no word is lost. */
export function titleAndNext(what: string, advice: string): [title: string, next: string] {
  const [, first, rest] = /^(.+?[.?;])(?:\s+(.+))?$/s.exec(what) ?? [null, what, undefined];
  return [first!.replace(/\.$/, ""), [rest, advice].filter(Boolean).join(" ")];
}

export function reasonsSource(go: string): string {
  const rows = [...go.matchAll(ROW)];
  const expected = go.match(/^\t\{"/gm)?.length ?? 0;
  if (!rows.length || rows.length !== expected) throw new Error(`read ${rows.length} of ${expected} rows of the table`);
  const lines = rows.map(([, code, ...texts]) => {
    const [elWhat, elDo, enWhat, enDo] = texts.map((text) => JSON.parse(text) as string) as [string, string, string, string];
    return `  ${code}: ${JSON.stringify([...titleAndNext(elWhat, elDo), ...titleAndNext(enWhat, enDo)]).replaceAll('","', '", "')},\n`;
  });
  return `// Written by scripts/write-reasons.mjs from internal/explain/table.go. Do not edit.\n\n/** Greek title and advice, then English title and advice. */\nexport const EXPLAINED: Readonly<Record<string, readonly [string, string, string, string]>> = {\n${lines.join("")}};\n`;
}
