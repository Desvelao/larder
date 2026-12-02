import react from "@vitejs/plugin-react";
import { createHash } from "node:crypto";
import { readdirSync, readFileSync } from "node:fs";
import { defineConfig, type Plugin } from "vite";

const here = (path: string) => new URL(path, import.meta.url);

// The app's name, from app.env: ./dev.sh and the image build pass it as APP_NAME.
const appName = process.env.APP_NAME ?? "";
if (!/^[A-Z][A-Za-z0-9]*$/.test(appName)) {
  throw new Error("APP_NAME is not set: build through ./dev.sh, which reads it from app.env");
}
const manifest = () => readFileSync(here("./manifest.webmanifest"), "utf8").replaceAll("__APP_NAME__", appName);

/** Puts the app's name in index.html and serves the web app manifest with it. */
function appNamePlugin(): Plugin {
  return {
    name: "app-name",
    transformIndexHtml: (html) => html.replaceAll("%APP_NAME%", appName),
    configureServer(server) {
      server.middlewares.use("/manifest.webmanifest", (_req, res) => {
        res.setHeader("Content-Type", "application/manifest+json");
        res.end(manifest());
      });
    },
    generateBundle() {
      this.emitFile({ type: "asset", fileName: "manifest.webmanifest", source: manifest() });
    },
  };
}

/** Writes sw.js with the app shell's files and a version that follows them. */
function serviceWorker(): Plugin {
  return {
    name: "service-worker",
    apply: "build",
    enforce: "post",
    generateBundle(_, bundle) {
      const template = readFileSync(here("./sw.js"), "utf8");
      const publicFiles = ["manifest.webmanifest", ...readdirSync(here("./public/icons")).map((f) => `icons/${f}`)];
      // Other alphabets' fonts are fetched only if a page needs them.
      const built = Object.keys(bundle).filter((f) => /\.(js|css)$/.test(f) || /-latin-\d+-normal-[^/]*\.woff2$/.test(f));
      const files = ["/", ...[...built, ...publicFiles].sort().map((f) => `/${f}`)];
      const hash = createHash("sha256").update(template).update(JSON.stringify(files));
      hash.update(manifest());
      for (const f of publicFiles.slice(1)) hash.update(readFileSync(here(`./public/${f}`)));
      hash.update(readFileSync(here("./index.html"))).update(appName);
      this.emitFile({
        type: "asset",
        fileName: "sw.js",
        source: template.replace("__VERSION__", hash.digest("hex").slice(0, 12)).replace("__FILES__", JSON.stringify(files)),
      });
    },
  };
}

export default defineConfig({
  plugins: [react(), appNamePlugin(), serviceWorker()],
  define: { __APP_NAME__: JSON.stringify(appName), __APP_SLUG__: JSON.stringify(appName.toLowerCase()) },
  server: {
    port: 5173,
    // Keep the Host header so the panel's same-origin check holds.
    proxy: { "/api": { target: process.env.API_TARGET ?? "http://localhost:8080", changeOrigin: false } },
  },
  build: { assetsInlineLimit: 0 },
});
