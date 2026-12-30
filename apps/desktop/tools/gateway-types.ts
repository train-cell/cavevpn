import { readFileSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

/**
 * Writes the TypeScript shapes of the gateway API from its schema:
 *   node tools/gateway-types.ts
 * A test compares the result with the committed file, so the two cannot drift.
 */
export interface Schema {
  $ref?: string;
  $defs?: Record<string, Schema>;
  type?: string | string[];
  enum?: unknown[];
  const?: unknown;
  anyOf?: Schema[];
  items?: Schema;
  properties?: Record<string, Schema>;
  required?: string[];
  additionalProperties?: boolean | Schema;
  minimum?: number;
  maximum?: number;
  format?: string;
  description?: string;
}

const here = (path: string): string => fileURLToPath(new URL(path, import.meta.url));
export const TARGET = here("../src/state/gateway.gen.ts");
export const readSchema = (): Schema => JSON.parse(readFileSync(here("../../../api/gateway-api.schema.json"), "utf8")) as Schema;

const SIMPLE: Record<string, string> = { string: "string", integer: "number", number: "number", boolean: "boolean", null: "null" };

function typeOf(schema: Schema, depth: number): string {
  if (schema.$ref) return schema.$ref.split("/").at(-1)!;
  if (schema.const !== undefined) return JSON.stringify(schema.const);
  if (schema.enum) return schema.enum.map((value) => JSON.stringify(value)).join(" | ");
  if (schema.anyOf) return schema.anyOf.map((option) => typeOf(option, depth)).join(" | ");
  if (Array.isArray(schema.type)) return schema.type.map((type) => typeOf({ ...schema, type }, depth)).join(" | ");
  if (schema.type === "array") {
    const item = typeOf(schema.items ?? {}, depth);
    return /[ |]/.test(item) ? `Array<${item}>` : `${item}[]`;
  }
  if (schema.type === "object") {
    const pad = "  ".repeat(depth + 1);
    const fields = Object.entries(schema.properties ?? {}).map(([name, field]) => {
      const note = field.description ? `${pad}/** ${field.description} */\n` : "";
      return `${note}${pad}${name}${schema.required?.includes(name) ? "" : "?"}: ${typeOf(field, depth + 1)};\n`;
    });
    if (fields.length) return `{\n${fields.join("")}${"  ".repeat(depth)}}`;
    const { additionalProperties: more } = schema;
    return `Record<string, ${typeof more === "object" ? typeOf(more, depth) : more === false ? "never" : "unknown"}>`;
  }
  const simple = SIMPLE[schema.type ?? ""];
  if (!simple) throw new Error(`a kind of schema that this script does not know: ${JSON.stringify(schema).slice(0, 200)}`);
  return simple;
}

export function generate(schema: Schema): string {
  const parts = Object.entries(schema.$defs ?? {}).map(([name, shape]) => `${shape.description ? `/** ${shape.description} */\n` : ""}export type ${name} = ${typeOf(shape, 0)};\n`);
  return `// Written by tools/gateway-types.ts from api/gateway-api.schema.json. Do not edit.\n\n${parts.join("\n")}`;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) writeFileSync(TARGET, generate(readSchema()));
