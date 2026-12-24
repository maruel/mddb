// Vite builds the SolidJS frontend and proxies same-origin development API requests.
import { realpathSync } from "fs";
import { defineConfig, type Plugin, type Rolldown } from "vite";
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
// Resolve Go Mode modules through the stable node_modules symlink instead, and resolve their own imports from the
// package's real directory, where pnpm links Go Mode's dependencies. resolve.dedupe keeps the shared Solid packages
// single.
function stableGomodeIds(): Plugin {
  const link = resolve(import.meta.dirname, "node_modules/@gomodedev/gomode");
  const real = realpathSync(link);
  return {
    name: "mddb:stable-gomode-ids",
    enforce: "pre",
    async resolveId(source, importer, options) {
      const realImporter = importer?.startsWith(`${link}/`) ? real + importer.slice(link.length) : undefined;
      if (!source.startsWith("@gomodedev/gomode") && realImporter === undefined) return null;
      const r = await this.resolve(source, realImporter ?? importer, { ...options, skipSelf: true });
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

// startupChunks lays out the modules index.tsx loads before the first render
// as three chunks that the entry chunk imports directly: gomode (the Go Mode
// shell, renamed by each roll), vendor (other npm code, renamed by dependency
// updates), and app (mddb code, renamed by most changes). Automatic splitting
// otherwise gives each module that the startup path shares with a lazy
// feature its own file, down to 200-byte icons, and the browser discovers
// those nested imports one round trip at a time. Lazy features keep their
// automatic chunks.
function startupChunks(): Rolldown.CodeSplittingOptions {
  const entry = resolve(import.meta.dirname, "frontend/src/index.tsx");
  // The module graph is fixed within one chunking pass, which reuses each
  // ModuleInfo; key the startup set on the entry's.
  const sets = new WeakMap<Rolldown.ModuleInfo, Set<string>>();
  const startup = (ctx: Rolldown.ChunkingContext): Set<string> => {
    const root = ctx.getModuleInfo(entry);
    if (root === null) throw new Error(`startupChunks: ${entry} is not in the module graph`);
    let set = sets.get(root);
    if (set === undefined) {
      set = new Set();
      for (const stack = [entry]; stack.length > 0;) {
        const id = stack.pop()!;
        if (set.has(id)) continue;
        set.add(id);
        stack.push(...(ctx.getModuleInfo(id)?.importedIds ?? []));
      }
      sets.set(root, set);
    }
    return set;
  };
  const group = (name: string, priority: number, match: (id: string) => boolean): Rolldown.CodeSplittingGroup => ({
    name: (id: string, ctx: Rolldown.ChunkingContext) => (match(id) && startup(ctx).has(id) ? name : null),
    debugName: name,
    priority,
  });
  const isGomode = (id: string) => id.includes("/node_modules/@gomodedev/gomode/");
  return {
    groups: [
      // A group also takes the dependencies of its modules that no group with
      // a higher priority has taken. vendor goes first so that solid-js and
      // @solidjs/router, which Go Mode imports too, stay out of the gomode
      // chunk that each Go Mode roll renames.
      group("vendor", 3, (id) => id.includes("/node_modules/") && !isGomode(id)),
      group("gomode", 2, isGomode),
      // The entry stays its own chunk: when a group absorbs it, Vite drops
      // index.html from its manifest and leaves a dangling import map entry.
      group("app", 1, (id) => id !== entry),
    ],
  };
}

export default defineConfig({
  root: "frontend",
  cacheDir: "../node_modules/.vite",
  resolve: {
    // A duplicated solid-js or router copy breaks signal identity or router context at runtime.
    dedupe: ["@solidjs/router", "solid-js"],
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
    // The startup budget walks Vite's static imports and CSS dependencies.
    // Keep this build-only metadata in .vite, which go:embed and git exclude.
    manifest: true,
    rolldownOptions: {
      output: {
        codeSplitting: startupChunks(),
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
      "/auth": {
        target: "http://localhost:8080",
        changeOrigin: true,
      },
    },
  },
});
