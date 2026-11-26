import { readdir, readFile } from "node:fs/promises";
import { extname } from "node:path";
import { gzipSync } from "node:zlib";

const directory = new URL("../dist/assets/", import.meta.url);
const rows = new Map();
for (const name of await readdir(directory)) {
  const extension = extname(name);
  if (![".js", ".css", ".woff", ".woff2"].includes(extension)) continue;
  const bytes = await readFile(new URL(name, directory));
  const row = rows.get(extension) ?? { files: 0, raw: 0, gzip: 0 };
  row.files++;
  row.raw += bytes.length;
  row.gzip += gzipSync(bytes).length;
  rows.set(extension, row);
}
console.log("Bundle sizes (bytes; sums, not real transferred bytes)");
console.table(Object.fromEntries(rows));
for (const name of (await readdir(directory)).filter(name => /^index-.*\.(js|css)$/.test(name))) {
  const bytes = await readFile(new URL(name, directory));
  console.log(name, bytes.length, gzipSync(bytes).length);
}
