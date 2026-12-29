import fs from "node:fs";

/**
 * The service explains every reason code in internal/explain/table.go, and every
 * thing that a computer or an exit can lack in missing.go. The window shows the
 * same words, so they are copied from there and written once:
 *   node packages/ui/scripts/write-reasons.mjs
 * A test fails when the copy is old.
 */
export const TARGET = new URL("../src/i18n/explain.gen.ts", import.meta.url);
const read = (name: string): string => fs.readFileSync(new URL(`../../../internal/explain/${name}`, import.meta.url), "utf8");
export const readTables = (): [table: string, missing: string] => [read("table.go"), read("missing.go")];

const TEXT = String.raw`Text\{("(?:[^"\\]|\\.)*"), ("(?:[^"\\]|\\.)*")\}`;
const row = (name: string): RegExp => new RegExp(String.raw`^\t\{"(${name})", \w+, ${TEXT}, ${TEXT}\},$`, "gm");
/** Codes are written in capitals. What is missing has the name of a thing, such as resolv.conf. */
const CODE = row("[A-Z][A-Z0-9_]*");
const THING = row("[a-z_][a-z0-9_.-]*");

/** The first sentence is the title. What follows it joins the advice, so no word is lost. */
export function titleAndNext(what: string, advice: string): [title: string, next: string] {
  const [, first, rest] = /^(.+?[.?;])(?:\s+(.+))?$/s.exec(what) ?? [null, what, undefined];
  return [first!.replace(/\.$/, ""), [rest, advice].filter(Boolean).join(" ")];
}

function entries(go: string, pattern: RegExp): string {
  const rows = [...go.matchAll(pattern)];
  const expected = go.match(/^\t\{"/gm)?.length ?? 0;
  if (!rows.length || rows.length !== expected) throw new Error(`read ${rows.length} of ${expected} rows of the table`);
  return rows
    .map(([, code, ...texts]) => {
      const [elWhat, elDo, enWhat, enDo] = texts.map((text) => JSON.parse(text) as string) as [string, string, string, string];
      const key = /^\w+$/.test(code!) ? code : JSON.stringify(code);
      return `  ${key}: ${JSON.stringify([...titleAndNext(elWhat, elDo), ...titleAndNext(enWhat, enDo)]).replaceAll('","', '", "')},\n`;
    })
    .join("");
}

export function reasonsSource(table: string, missing: string): string {
  return `// Written by scripts/write-reasons.mjs from internal/explain. Do not edit.

type Texts = Readonly<Record<string, readonly [string, string, string, string]>>;

/** Why something happened: Greek title and advice, then English title and advice. */
export const EXPLAINED: Texts = {
${entries(table, CODE)}};

/** What a computer, an exit or a rule lacks, by the names in "missing" and "requirements". */
export const LACKING: Texts = {
${entries(missing, THING)}};
`;
}
