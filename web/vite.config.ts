import { fileURLToPath } from "node:url";
import { defineConfig, loadEnv } from "vite";
import react from "@vitejs/plugin-react";
import { documentOcrAssets } from "./scripts/ocr-assets.ts";

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), "");
  const root = loadEnv(mode, fileURLToPath(new URL("..", import.meta.url)), "");
  const clientTarget = env.WEB_CLIENT_API_PROXY ?? env.WEB_API_PROXY
    ?? `http://127.0.0.1:${root.CLIENT_GATEWAY_PORT || root.GATEWAY_PORT || "8000"}`;
  const backofficeTarget = env.WEB_BACKOFFICE_API_PROXY ?? env.WEB_API_PROXY
    ?? `http://127.0.0.1:${root.BACKOFFICE_GATEWAY_PORT || "8001"}`;
  const agentTarget = env.WEB_AGENT_API_PROXY ?? env.WEB_API_PROXY
    ?? `http://127.0.0.1:${root.AGENT_GATEWAY_PORT || "8002"}`;
  return {
    plugins: [react(), documentOcrAssets()],
    optimizeDeps: { include: ["fflate", "mammoth", "papaparse", "pdfjs-dist", "read-excel-file/universal", "tesseract.js"] },
    build: { license: { fileName: "assets/third-party-licenses.txt" } },
    cacheDir: mode === "mock" ? "node_modules/.vite-mock" : "node_modules/.vite",
    server: {
      port: 5173,
      fs: { allow: [fileURLToPath(new URL(".", import.meta.url)), fileURLToPath(new URL("../demo/jury-documents", import.meta.url))] },
      proxy: env.VITE_API_MOCK === "true" ? undefined : {
        "/api/agent": { target: agentTarget, changeOrigin: false },
        "/api/backoffice": { target: backofficeTarget, changeOrigin: false },
        "/api": { target: clientTarget, changeOrigin: false },
      },
    },
  };
});
