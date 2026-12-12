// Use the shared application config, with explicit release-only environment rules.
import { fileURLToPath } from "node:url";
import { build } from "vite";

const root = fileURLToPath(new URL("../frontend/", import.meta.url));
await build({
  root,
  configFile: `${root}vite.config.ts`,
  envDir: false,
  envPrefix: [],
  mode: "production",
  publicDir: "public",
  build: { emptyOutDir: true },
  define: { "import.meta.env.VITE_API_URL": JSON.stringify("") },
});
