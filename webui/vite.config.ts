import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, searchForWorkspaceRoot } from "vite";

const backend = process.env.SPROUT_DEV_PROXY || "http://127.0.0.1:8780";

// iOS fetches the Home Screen icon without the login, which the server refuses, so the page carries the picture itself.
const touchIcon = {
  name: "sprout-touch-icon",
  transformIndexHtml: (html: string) => html.replace('href="/apple-touch-icon.png"',
    `href="data:image/png;base64,${readFileSync(new URL("./public/apple-touch-icon.png", import.meta.url)).toString("base64")}"`),
};

export default defineConfig({
  plugins: [
    react(), tailwindcss(), touchIcon,
    {
      name: "sprout-sign-in",
      apply: "build",
      generateBundle() {
        // Keep the Go template outside the public embed.FS and bypass HTML transforms.
        this.emitFile({ type: "asset", fileName: "_sign-in.html", source: readFileSync(new URL("./sign-in.html", import.meta.url)) });
      },
    },
  ],
  resolve: { alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) } },
  server: {
    fs: {
      allow: [
        searchForWorkspaceRoot(fileURLToPath(new URL(".", import.meta.url))),
        fileURLToPath(new URL("../internal/features/apps/contract/bridge.js", import.meta.url)),
      ],
    },
    proxy: { "/api": { target: backend, ws: true }, "/healthz": backend },
  },
  build: {
    outDir: "../internal/shared/webassets/dist",
    emptyOutDir: true,
  },
});
