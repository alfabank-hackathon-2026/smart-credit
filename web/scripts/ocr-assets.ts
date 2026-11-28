import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import type { Plugin } from "vite";

// Keep Tesseract's classic worker, embedded WebAssembly and language models on our origin.
export function documentOcrAssets(): Plugin {
  const prefix = "assets/document-ocr-v1/";
  const files = new Map([
    ["worker.min.js", "tesseract.js/dist/worker.min.js"],
    ["worker.min.js.LICENSE.txt", "tesseract.js/dist/worker.min.js.LICENSE.txt"],
    ["tesseract-core-lstm.wasm.js", "tesseract.js-core/tesseract-core-lstm.wasm.js"],
    ["rus.traineddata.gz", "@tesseract.js-data/rus/4.0.0_best_int/rus.traineddata.gz"],
    ["eng.traineddata.gz", "@tesseract.js-data/eng/4.0.0_best_int/eng.traineddata.gz"],
  ].map(([name, path]) => [name, fileURLToPath(new URL(`../node_modules/${path}`, import.meta.url))]));
  return {
    name: "document-ocr-assets",
    configureServer(server) {
      server.middlewares.use("/" + prefix, (request, response, next) => {
        const name = request.url?.split("?")[0].slice(1) ?? "";
        const path = files.get(name);
        if (!path) return next();
        response.setHeader("Content-Type", name.endsWith(".js") ? "text/javascript" : "application/octet-stream");
        response.end(readFileSync(path));
      });
    },
    generateBundle() {
      for (const [name, path] of files) {
        this.emitFile({ type: "asset", fileName: prefix + name, source: readFileSync(path) });
      }
    },
  };
}
