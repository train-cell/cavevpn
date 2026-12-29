import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vite";

const here = (path: string): string => fileURLToPath(new URL(path, import.meta.url));

/** The scripted agent must never reach a release. The build stops if it does. */
function refuseDemoCode(): Plugin {
  return {
    name: "cave-refuse-demo-code",
    generateBundle(_options, bundle) {
      for (const chunk of Object.values(bundle)) {
        if (chunk.type !== "chunk") continue;
        const found = chunk.moduleIds.find((id) => id.includes("/src/demo/"));
        if (found) this.error(`demo code in the release bundle: ${found}`);
      }
    },
  };
}

/** The dev server injects styles and talks over a socket. A release does not. */
function relaxPolicyForDevServer(): Plugin {
  return {
    name: "cave-dev-policy",
    apply: "serve",
    transformIndexHtml: (html) =>
      html.replace("style-src 'self'", "style-src 'self' 'unsafe-inline'").replace("script-src 'self'", "script-src 'self' 'unsafe-inline'").replace("connect-src 'self'", "connect-src 'self' ws:"),
  };
}

export default defineConfig(({ mode }) => {
  const demo = mode === "demo";
  const pages: Record<string, string> = { index: here("./index.html"), ...(demo ? { gallery: here("./gallery.html") } : {}) };
  return {
    plugins: [react(), relaxPolicyForDevServer(), ...(demo ? [] : [refuseDemoCode()])],
    base: "./",
    resolve: { alias: { "#start": here(demo ? "./src/demo/start.ts" : "./src/bridge/start.ts") } },
    server: { port: 1420, strictPort: true, host: "127.0.0.1" },
    preview: { port: 4173, strictPort: true, host: "127.0.0.1" },
    build: {
      outDir: demo ? "build/demo" : "dist",
      target: "es2022",
      sourcemap: false,
      assetsInlineLimit: 0,
      // The files lie on this computer, so a page gains nothing from hints about what it
      // will need. WebKit complains about each hint that is used a little later.
      modulePreload: { polyfill: false, resolveDependencies: (_file, needed, { hostType }) => (hostType === "js" ? [] : needed) },
      chunkSizeWarningLimit: 560,
      rollupOptions: { input: pages },
    },
    test: { include: ["tests/unit/**/*.test.ts"] },
  };
});
