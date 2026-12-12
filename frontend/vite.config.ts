import { fileURLToPath, URL } from "node:url";
import { readFileSync } from "node:fs";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

const apiTarget = process.env.FINALFM_DEV_API || "http://127.0.0.1:8768";

// CI reuses the release UI. Isolated component fixtures still import dev modules.
function builtFrontend(): Plugin {
  return { name: "built-frontend-fixtures", apply: "serve", configureServer(server) {
    const root = new URL("./dist/", import.meta.url);
    readFileSync(new URL("index.html", root)); // A missing build must fail, not fall back.
    server.middlewares.use((request, response, next) => {
      if (request.headers["x-rill-dev-fixture"] === "1") return next();
      const path = new URL(request.url || "/", "http://localhost").pathname;
      let name: string;
      if (/^\/assets\/[A-Za-z0-9_.-]+$/.test(path)) name = path.slice(1);
      else if (request.headers.accept?.includes("text/html") && !path.startsWith("/v1") && path !== "/health") {
        name = "index.html";
      } else return next();
      try {
        const mime: Record<string, string> = { ".js": "text/javascript", ".css": "text/css", ".html": "text/html", ".woff2": "font/woff2", ".woff": "font/woff", ".svg": "image/svg+xml" };
        response.setHeader("Content-Type", mime[name.slice(name.lastIndexOf("."))] || "application/octet-stream");
        response.end(readFileSync(new URL(name, root)));
      } catch (error) { next(error); }
    });
  } };
}

export default defineConfig({
  plugins: [...(process.env.FINALFM_E2E_BUILT === "1" ? [builtFrontend()] : []), react(), tailwindcss()],
  resolve: { alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) } },
  server: {
    port: 5179,
    strictPort: true,
    proxy: {
      "/v1": apiTarget,
      "/health": apiTarget,
    },
  },
});
