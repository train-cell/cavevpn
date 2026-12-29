import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { fileURLToPath } from "node:url";

export const root = fileURLToPath(new URL("../../../../", import.meta.url));
export const binary = fileURLToPath(new URL("../../test-results/.gateway", import.meta.url)) + (process.platform === "win32" ? ".exe" : "");

export default function build(): void {
  if (!existsSync(`${root}apps/admin-web/dist/index.html`)) throw new Error("Build the panel first: pnpm --filter @cavevpn/admin-web build");
  execFileSync("go", ["build", "-o", binary, "./tools/panel-gateway"], { cwd: root, stdio: "inherit" });
}
