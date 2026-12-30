import { fileURLToPath, URL } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig({
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
    },
  },
  plugins: [
    react(),
    tailwindcss(),
    {
      name: "production-csp",
      apply: "build",
      transformIndexHtml() {
        return [{
          tag: "meta",
          attrs: {
            "http-equiv": "Content-Security-Policy",
            content:
              "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data: blob:; connect-src 'none'; base-uri 'none'; form-action 'none'",
          },
          injectTo: "head-prepend",
        }];
      },
    },
  ],
  build: {
    assetsInlineLimit: 0,
    chunkSizeWarningLimit: 600,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (!id.includes("node_modules")) {
            return undefined;
          }
          if (id.includes("/echarts/") || id.includes("/zrender/")) {
            return "vendor-charts";
          }
          // Keep individual Shiki language grammars as natural dynamic-import chunks!
          if (id.includes("/@shikijs/langs/") || id.includes("/shiki/dist/langs/")) {
            return undefined;
          }
          if (id.includes("/shiki/") || id.includes("/@shikijs/")) {
            return "vendor-shiki-core";
          }
          if (id.includes("/katex/")) {
            return "vendor-katex";
          }
          if (
            id.includes("/react-markdown/") ||
            id.includes("/remark-") ||
            id.includes("/rehype-") ||
            id.includes("/micromark") ||
            id.includes("/mdast-") ||
            id.includes("/hast-") ||
            id.includes("/unified/") ||
            id.includes("/vfile") ||
            id.includes("/unist-")
          ) {
            return "vendor-markdown";
          }
          return undefined;
        },
      },
    },
  },
  test: {
    environment: "jsdom",
    setupFiles: ["./src/test/setup.ts"],
    css: false,
  },
});
