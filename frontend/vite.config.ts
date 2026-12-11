import { writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { svelte } from "@sveltejs/vite-plugin-svelte";
import { defineConfig, type Plugin } from "vite";

const outDir = fileURLToPath(new URL("../cmd/agentgateway-portal/dist", import.meta.url));

const keepDistDir: Plugin = {
  name: "portal-dist-dir",
  closeBundle() {
    writeFileSync(`${outDir}/.gitkeep`, "");
  },
};

export default defineConfig({
  plugins: [svelte(), keepDistDir],
  build: { outDir, emptyOutDir: true, assetsInlineLimit: 0 },
  server: { port: 5173, strictPort: true },
});
