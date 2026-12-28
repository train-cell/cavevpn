// Writes src/api/types.ts from the schema the server's own tests use.
import { readFileSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const at = (path) => fileURLToPath(new URL(path, import.meta.url));

export function render() {
  const { $defs } = JSON.parse(readFileSync(at("../../../api/gateway-api.schema.json"), "utf8"));
  const type = (s, depth) => {
    if (s.$ref) return s.$ref.split("/").pop();
    if ("const" in s) return JSON.stringify(s.const);
    if (s.enum) return s.enum.map((v) => JSON.stringify(v)).join(" | ");
    const parts = s.oneOf ?? s.anyOf;
    if (parts) return parts.map((p) => type(p, depth)).join(" | ");
    if (Array.isArray(s.type)) return s.type.map((t) => type({ ...s, type: t }, depth)).join(" | ");
    switch (s.type) {
      case "array": {
        const item = type(s.items ?? {}, depth);
        return item.includes(" | ") ? `(${item})[]` : `${item}[]`;
      }
      case "object": {
        if (!s.properties) {
          const value = typeof s.additionalProperties === "object" ? type(s.additionalProperties, depth) : "unknown";
          return s.additionalProperties === false ? "Record<string, never>" : `Record<string, ${value}>`;
        }
        if (Object.keys(s.properties).length === 0) return "Record<string, never>";
        const pad = "  ".repeat(depth + 1);
        const need = new Set(s.required ?? []);
        const lines = Object.entries(s.properties).map(([name, value]) => `${pad}${name}${need.has(name) ? "" : "?"}: ${type(value, depth + 1)};`);
        return `{\n${lines.join("\n")}\n${"  ".repeat(depth)}}`;
      }
      case "integer":
      case "number":
        return "number";
      case "string":
      case "boolean":
      case "null":
        return s.type;
      default:
        return "unknown";
    }
  };
  const body = Object.entries($defs).map(([name, s]) => `export type ${name} = ${type(s, 0)};`);
  return `// Written by scripts/write-types.mjs from api/gateway-api.schema.json.\n\n${body.join("\n\n")}\n`;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) writeFileSync(at("../src/api/types.ts"), render());
