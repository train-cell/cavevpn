import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vite";

/** The dev server injects styles and talks over a socket. What ships does not. */
function relaxPolicyForDevServer(): Plugin {
  return {
    name: "cave-dev-policy",
    apply: "serve",
    transformIndexHtml: (html) =>
      html.replace("style-src 'self'", "style-src 'self' 'unsafe-inline'").replace("script-src 'self'", "script-src 'self' 'unsafe-inline'").replace("connect-src 'self'", "connect-src 'self' ws:"),
  };
}

export default defineConfig({
  plugins: [react(), relaxPolicyForDevServer()],
  base: "./",
  server: { port: 1421, strictPort: true, host: "127.0.0.1", proxy: { "/v1": { target: "http://localhost:7879" } } },
  build: { outDir: "dist", target: "es2022", sourcemap: false, assetsInlineLimit: 0, modulePreload: { polyfill: false } },
});
