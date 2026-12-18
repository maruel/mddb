// Vite builds the SolidJS frontend and proxies same-origin development API requests.
import { realpathSync } from "fs";
import { defineConfig, type Plugin } from "vite";
import solid from "vite-plugin-solid";
import solidSVG from "vite-solid-svg";
import { VitePWA, type ManifestOptions } from "vite-plugin-pwa";
import { visualizer } from "rollup-plugin-visualizer";
import { resolve } from "path";
import manifest from "./frontend/manifest.json" with { type: "json" };

// pnpm installs a GitHub dependency under a store directory named after its
// commit. With build.chunkImportMap, Vite keys each chunk by its source path
// and adds the keys of lazily imported chunks, such as Go Mode's
// BrowserVoiceRuntime, to the hash of the chunk importing it
// (getChunkImportMapKeySignatures in vite/src/node/plugins/importAnalysisBuild.ts),
// so every Go Mode roll renamed the entry chunk even when no code changed.
// Resolve Go Mode modules through the stable node_modules symlink instead. Its imports then resolve from the root node_modules, which
// must hold Go Mode's dependencies; a missing one fails the build.
function stableGomodeIds(): Plugin {
  const link = resolve(import.meta.dirname, "node_modules/@gomodedev/gomode");
  const real = realpathSync(link);
  return {
    name: "mddb:stable-gomode-ids",
    enforce: "pre",
    async resolveId(source, importer, options) {
      if (!source.startsWith("@gomodedev/gomode") && !importer?.includes("/node_modules/@gomodedev/gomode/")) {
        return null;
      }
      const r = await this.resolve(source, importer, { ...options, skipSelf: true });
      if (r === null || r.external || !r.id.startsWith(`${real}/`)) return r;
      return { ...r, id: link + r.id.slice(real.length) };
    },
  };
}

// build.chunkImportMap writes the import map into index.html and also emits it
// as importmap.json, which nothing loads. Drop the copy once index.html has it.
function dropImportMapAsset(): Plugin {
  return {
    name: "mddb:drop-import-map-asset",
    enforce: "post",
    generateBundle: {
      order: "post",
      handler(_options, bundle) {
        delete bundle["importmap.json"];
      },
    },
  };
}

export default defineConfig({
  root: "frontend",
  cacheDir: "../node_modules/.vite",
  resolve: {
    // A duplicated solid-js copy breaks reactivity signal identity at runtime.
    dedupe: ["solid-js"],
    alias: {
      "@sdk": resolve(import.meta.dirname, "sdk/mddb/ts/v1"),
    },
  },
  plugins: [
    stableGomodeIds(),
    dropImportMapAsset(),
    solid(),
    solidSVG(),
    VitePWA({
      strategies: "injectManifest",
      srcDir: "src",
      filename: "sw.ts",
      registerType: "autoUpdate",
      includeAssets: ["favicon.png", "apple-touch-icon.png", "icon.svg"],
      // Installed apps use the original manifest URL.
      manifestFilename: "manifest.json",
      manifest: manifest as ManifestOptions,
      injectManifest: {
        // index.html is intentionally excluded: the document names the hashed
        // bundle, so precaching it would serve the previous build until the
        // next worker activation. Navigations are network-first in sw.ts.
        globPatterns: ["**/*.{js,css,png,svg,ico,woff,woff2}"],
        buildPlugins: {
          vite: [
            {
              name: "sw-quiet",
              // The plugin still asks for the deprecated rollup spelling of
              // "bundle the service worker into one file".
              config: (config) => {
                const output = config.build?.rollupOptions?.output;
                if (output && !Array.isArray(output)) {
                  delete output.inlineDynamicImports;
                  output.codeSplitting = false;
                }
                return { build: { reportCompressedSize: false }, logLevel: "silent" };
              },
            },
          ],
        },
      },
    }),
    visualizer({
      filename: "bundle-stats.html",
      open: false,
      gzipSize: true,
      brotliSize: true,
    }),
  ],
  build: {
    // Matches the browsers Vite 8 supports by default; pinned so a Vite upgrade
    // cannot silently move the floor.
    target: "baseline-widely-available",
    minify: "oxc",
    cssMinify: "lightningcss",
    reportCompressedSize: false,
    outDir: "../backend/frontend/dist", // relative to frontend/
    emptyOutDir: true,
    // dist/ is brotli-compressed into the Go binary, so a source map would be
    // embedded as dead weight. Debug against the dev server instead.
    sourcemap: false,
    // Chunks import each other through stable keys that an import map in
    // index.html resolves to hashed names, so a changed chunk renames only
    // itself rather than every chunk that imports it, directly or not.
    chunkImportMap: true,
    rolldownOptions: {
      output: {
        // Split chunks for better caching and lazy loading
        manualChunks: (id) => {
          if (id.includes("node_modules")) {
            // Go Mode's shell is eager, but its optional voice runtime and
            // overlay retain their own dynamic import boundary.
            if (id.includes("/@gomodedev/gomode/")) return;
            // Preserve Pele's per-diagram dynamic imports instead of putting
            // the optional renderer in the eager shared vendor chunk.
            if (id.includes("/pele/")) return;
            // ProseMirror and markdown-it are lazy-loaded with Editor
            if (
              id.includes("prosemirror") ||
              id.includes("markdown-it") ||
              id.includes("entities") ||
              id.includes("linkify-it") ||
              id.includes("mdurl") ||
              id.includes("uc.micro") ||
              id.includes("punycode")
            ) {
              return "editor-vendor";
            }
            // Core dependencies always loaded
            return "vendor";
          }
        },
      },
    },
  },
  server: {
    proxy: {
      "/api": {
        target: "http://localhost:8080",
        changeOrigin: true,
        configure(proxy, options) {
          proxy.on("proxyReq", (proxyReq, req) => {
            // Normalize only the dev server's own origin after Host rewriting.
            // Foreign and malformed origins must reach backend validation intact.
            if (req.headers.origin === `http://${req.headers.host}`) {
              proxyReq.setHeader("Origin", new URL(String(options.target)).origin);
            }
          });
        },
      },
      "/assets": {
        target: "http://localhost:8080",
        changeOrigin: true,
      },
    },
  },
});
