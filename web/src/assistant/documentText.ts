import { documentOcr, OCR_MAX_PAGES, OCR_MAX_RENDER_PIXELS, OCR_MAX_SOURCE_PIXELS, OCR_WARNING, validateImageDimensions } from "./documentOcr.ts";

export interface TextPage { place: string; text: string }
export interface Extraction { pages: TextPage[]; warnings: string[]; requiresManualVerification?: boolean }

const MAX_TEXT = 1_500_000;
const MAX_PAGES = 80;
const sizeMessage = "Документ превышает лимит автоматического разбора. Проверьте оригинал вручную.";

interface PdfField {
  subtype?: string; fieldType?: string; fieldFlags?: number; hidden?: boolean;
  alternativeText?: string; fieldName?: string; fieldValue?: string | string[]; defaultFieldValue?: string | string[];
  options?: { exportValue: string; displayValue: string }[];
}

function formFieldLines(fields: PdfField[]): string[] {
  if (fields.length > 500) throw new Error(sizeMessage);
  const lines: string[] = [];
  for (const field of fields) {
    if (field.subtype !== "Widget" || field.hidden || ((field.fieldFlags ?? 0) & 8192)) continue;
    if (field.fieldType !== "Tx" && field.fieldType !== "Ch") continue;
    const label = (field.alternativeText || field.fieldName || "").trim().replace(/[:\s]+$/u, "");
    const values = Array.isArray(field.fieldValue) ? field.fieldValue : [field.fieldValue];
    if (!label || label.length > 160 || values.length > 20 || /[\r\n]/u.test(label)) continue;
    if (field.defaultFieldValue != null && String(field.defaultFieldValue) === values.join(",")) continue;
    const text = values.map(value => field.options?.find(o => o.exportValue === value)?.displayValue ?? value)
      .filter((v): v is string => typeof v === "string").join(", ").trim().replace(/\s+/gu, " ");
    if (text && text.length <= 500) lines.push(`${label}: ${text}`);
  }
  return lines;
}

async function pdfText(bytes: Uint8Array, signal?: AbortSignal): Promise<Extraction> {
  const [{ getDocument, GlobalWorkerOptions }, { default: workerUrl }] = await Promise.all([
    import("pdfjs-dist"), import("pdfjs-dist/build/pdf.worker.min.mjs?url"),
  ]);
  GlobalWorkerOptions.workerSrc = workerUrl;
  signal?.throwIfAborted();
  const task = getDocument({
    data: bytes, isEvalSupported: false, disableFontFace: true, useSystemFonts: false,
    useWasm: false, maxImageSize: OCR_MAX_SOURCE_PIXELS, stopAtErrors: true, useWorkerFetch: false,
  });
  const ocr = documentOcr(signal);
  const stop = () => { ocr.close(); void task.destroy(); };
  const timeout = setTimeout(stop, 60_000);
  signal?.addEventListener("abort", stop, { once: true });
  try {
    const pdf = await task.promise;
    if (pdf.numPages > MAX_PAGES) throw new Error(sizeMessage);
    const pages: TextPage[] = [];
    const blank: number[] = [];
    let scanned = 0;
    let length = 0;
    for (let index = 1; index <= pdf.numPages; index++) {
      const page = await pdf.getPage(index);
      const reader = page.streamTextContent().getReader();
      const parts: string[] = [];
      try {
        while (true) {
          const { done, value } = await reader.read();
          if (done) break;
          for (const item of value.items) {
            if (!("str" in item)) continue;
            length += item.str.length + 1;
            if (length > MAX_TEXT) throw new Error(sizeMessage);
            parts.push(item.str, item.hasEOL ? "\n" : " ");
          }
        }
      } finally {
        reader.releaseLock();
      }
      const fields = formFieldLines(await page.getAnnotations({ intent: "display" }));
      const fieldText = fields.join("\n");
      length += fieldText.length;
      const text = parts.join("").trim();
      if (fieldText) pages.push({ place: `стр. ${index}, поля формы`, text: fieldText });
      if (text) {
        pages.push({ place: `стр. ${index}`, text });
      } else if (!fieldText && ++scanned <= OCR_MAX_PAGES) {
        const canvas = document.createElement("canvas");
        try {
          const original = page.getViewport({ scale: 1 });
          const scale = Math.min(2.5, 2400 / Math.max(original.width, original.height), Math.sqrt(OCR_MAX_RENDER_PIXELS / (original.width * original.height)));
          const viewport = page.getViewport({ scale });
          canvas.width = Math.max(1, Math.floor(viewport.width));
          canvas.height = Math.max(1, Math.floor(viewport.height));
          await page.render({ canvas, viewport }).promise;
          const recognized = await ocr.recognize(canvas);
          if (recognized) {
            pages.push({ place: `стр. ${index} (OCR)`, text: recognized });
            length += recognized.length;
          } else blank.push(index);
        } catch {
          signal?.throwIfAborted();
          blank.push(index);
        } finally {
          canvas.width = canvas.height = 0;
        }
      } else if (!fieldText) blank.push(index);
      page.cleanup();
      if (length > MAX_TEXT) throw new Error(sizeMessage);
    }
    if (!pages.length) throw new Error("В PDF не удалось распознать текст. Проверьте оригинал скана вручную.");
    const warnings = scanned ? [OCR_WARNING] : [];
    if (scanned > OCR_MAX_PAGES) warnings.push(`Автоматическое распознавание ограничено первыми ${OCR_MAX_PAGES} страницами без текстового слоя.`);
    if (blank.length) warnings.push(`Текст на страницах ${blank.join(", ")} требует ручной проверки.`);
    return { pages, warnings, requiresManualVerification: scanned > 0 };
  } finally {
    clearTimeout(timeout);
    ocr.close();
    signal?.removeEventListener("abort", stop);
    await task.destroy();
  }
}

// The workbook reader fills gaps between cells. Bound its rectangular output before allocating it.
function checkWorksheet(xml: Document) {
  let maxRow = 0, maxColumn = 0;
  let inferred = false;
  for (const row of xml.getElementsByTagNameNS("*", "row")) {
    const index = row.getAttribute("r");
    maxRow = Math.max(maxRow + 1, index === null ? 0 : Number(index));
    let column = 0;
    for (const cell of row.getElementsByTagNameNS("*", "c")) {
      const address = cell.getAttribute("r");
      if (!address) {
        // The XLSX reader requires the cell reference even when Excel stores it implicitly.
        column++;
        let name = "";
        for (let i = column; i > 0; i = Math.floor((i - 1) / 26)) name = String.fromCharCode(65 + (i - 1) % 26) + name;
        cell.setAttribute("r", name + maxRow);
        inferred = true;
        continue;
      }
      const match = /^([A-Z]{1,3})([1-9]\d{0,6})$/u.exec(address);
      if (!match) throw new Error(sizeMessage);
      maxRow = Math.max(maxRow, Number(match[2]));
      column = [...match[1]].reduce((n, ch) => n * 26 + ch.charCodeAt(0) - 64, 0);
      maxColumn = Math.max(maxColumn, column);
    }
    maxColumn = Math.max(maxColumn, column);
  }
  const cells = maxRow * Math.max(maxColumn, 1);
  if (!Number.isSafeInteger(cells) || cells < 0 || cells > MAX_TEXT) throw new Error(sizeMessage);
  return { cells, inferred };
}

async function officeText(bytes: Uint8Array, word: boolean): Promise<Extraction> {
  const { Unzip, UnzipInflate, zipSync, strToU8 } = await import("fflate");
  const parts: Record<string, Uint8Array> = Object.create(null);
  let inflated = 0, entries = 0, cells = 0;
  const unzip = new Unzip(file => {
    if (++entries > 2500) throw new Error(sizeMessage);
    // Pass only checked, textual package parts to the reader, excluding embedded binaries.
    if (file.name !== "[Content_Types].xml" && file.name !== "_rels/.rels" &&
        !(file.name.startsWith(word ? "word/" : "xl/") && /\.(xml|rels)$/u.test(file.name))) return;
    if (file.name.split("/").includes("..") || Object.hasOwn(parts, file.name)) throw new Error(sizeMessage);
    const decoder = new TextDecoder("utf-8", { fatal: true });
    const chunks: string[] = [];
    file.ondata = (err, data, final) => {
      if (err) throw err;
      inflated += data.length;
      if (inflated > MAX_TEXT * 4) throw new Error(sizeMessage);
      chunks.push(decoder.decode(data, { stream: !final }));
      if (!final) return;
      let xml = chunks.join("");
      if (/<!DOCTYPE/iu.test(xml)) throw new Error(sizeMessage);
      if (!word && /sheetData/u.test(xml)) {
        const tree = new DOMParser().parseFromString(xml, "application/xml");
        if (tree.getElementsByTagName("parsererror").length) throw new Error(sizeMessage);
        const sheet = checkWorksheet(tree);
        cells += sheet.cells;
        if (cells > MAX_TEXT) throw new Error(sizeMessage);
        if (sheet.inferred) xml = new XMLSerializer().serializeToString(tree);
      }
      parts[file.name] = strToU8(xml);
    };
    file.start();
  });
  unzip.register(UnzipInflate);
  for (let i = 0; i < bytes.length; i += 2048) unzip.push(bytes.subarray(i, i + 2048), i + 2048 >= bytes.length);
  // Earlier uploads can have numbered worksheet parts without a workbook index.
  // Keep their original sheet numbers as labels when no display names are available.
  if (!word && !parts["xl/workbook.xml"] && !parts["xl/_rels/workbook.xml.rels"]) {
    const numbers = Object.keys(parts).flatMap(path => /^xl\/worksheets\/sheet(\d+)\.xml$/u.exec(path)?.slice(1) ?? []);
    const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships";
    parts["xl/workbook.xml"] = strToU8(`<workbook xmlns:r="${rel}"><sheets>${numbers.map(n =>
      `<sheet name="sheet${n}" sheetId="${n}" r:id="rId${n}"/>`).join("")}</sheets></workbook>`);
    const shared = parts["xl/sharedStrings.xml"] ? `<Relationship Id="shared" Type="${rel}/sharedStrings" Target="sharedStrings.xml"/>` : "";
    parts["xl/_rels/workbook.xml.rels"] = strToU8(`<Relationships>${shared}${numbers.map(n =>
      `<Relationship Id="rId${n}" Type="${rel}/worksheet" Target="worksheets/sheet${n}.xml"/>`).join("")}</Relationships>`);
  }
  const safe = zipSync(parts, { level: 0 });
  if (word) {
    const { default: mammoth } = await import("mammoth");
    const { value } = await mammoth.extractRawText({ arrayBuffer: new Uint8Array(safe).buffer });
    return { pages: [{ place: "DOCX", text: value.replaceAll("\n\n", "\n") }], warnings: [] };
  }
  const { default: readWorkbook } = await import("read-excel-file/universal");
  const sheets = await readWorkbook(safe, { parseNumber: raw => raw });
  const pages = sheets.map(({ sheet, data }) => ({ place: `XLSX · ${sheet}`, text: data.map(row =>
    row.map(cell => cell instanceof Date ? cell.toISOString().slice(0, 10) : cell ?? "").join(" | ")).join("\n") }));
  return { pages, warnings: [] };
}

export async function extractDocumentText(name: string, blob: Blob, signal?: AbortSignal): Promise<Extraction> {
  signal?.throwIfAborted();
  if (blob.size > 5 * 1024 * 1024) throw new Error(sizeMessage);
  if (!blob.size) throw new Error("Файл пуст. Проверьте оригинал.");
  const ext = name.split(".").pop()?.toLowerCase();
  const bytes = new Uint8Array(await blob.arrayBuffer());
  let extracted: Extraction;
  if (ext === "pdf") {
    try { extracted = await pdfText(bytes, signal); }
    catch (error) {
      signal?.throwIfAborted();
      if (error instanceof Error && /[А-Яа-яЁё]/u.test(error.message)) throw error;
      throw new Error("Не удалось извлечь текст PDF. Проверьте пароль, целостность или откройте оригинал вручную.");
    }
  } else if (ext === "png" || ext === "jpg" || ext === "jpeg") {
    const {width, height} = validateImageDimensions(bytes, ext !== "png");
    const scale = Math.min(1, Math.sqrt(OCR_MAX_RENDER_PIXELS / (width * height)));
    const ocr = documentOcr(signal);
    const canvas = document.createElement("canvas");
    try {
      const bitmap = await createImageBitmap(blob, { resizeWidth: Math.max(1, Math.floor(width * scale)), resizeHeight: Math.max(1, Math.floor(height * scale)) });
      try {
        canvas.width = bitmap.width;
        canvas.height = bitmap.height;
        const context = canvas.getContext("2d");
        if (!context) throw new Error("Не удалось подготовить изображение для распознавания.");
        context.fillStyle = "#fff";
        context.fillRect(0, 0, canvas.width, canvas.height);
        context.drawImage(bitmap, 0, 0);
      } finally { bitmap.close(); }
      extracted = { pages: [{ place: "изображение (OCR)", text: await ocr.recognize(canvas) }], warnings: [OCR_WARNING], requiresManualVerification: true };
    } catch {
      signal?.throwIfAborted();
      throw new Error("Не удалось распознать изображение. Проверьте оригинал вручную.");
    } finally {
      canvas.width = canvas.height = 0;
      ocr.close();
    }
  } else if (ext === "docx" || ext === "xlsx") {
    try { extracted = await officeText(bytes, ext === "docx"); }
    catch { throw new Error("Не удалось прочитать документ Office в пределах лимита. Проверьте оригинал вручную."); }
  } else if (ext === "txt" || ext === "csv") {
    let text: string;
    try { text = new TextDecoder("utf-8", { fatal: true }).decode(bytes); }
    catch {
      text = new TextDecoder("windows-1251").decode(bytes);
      if (!text.startsWith("1CClientBankExchange")) throw new Error("Кодировка текста не распознана.");
    }
    if (text.length > MAX_TEXT) throw new Error(sizeMessage);
    if (ext === "csv") {
      const { default: papa } = await import("papaparse");
      const parsed = papa.parse<string[]>(text, { delimitersToGuess: [",", ";", "\t"] });
      if (parsed.errors.some(error => error.type === "Quotes")) throw new Error("Не удалось прочитать кавычки в CSV.");
      if (!parsed.errors.some(error => error.code === "UndetectableDelimiter")) {
        text = parsed.data.map(row => row.join(" | ")).join("\n");
      }
    }
    extracted = { pages: [{ place: ext === "csv" ? "CSV" : "файл", text }], warnings: [] };
  } else {
    throw new Error("Для этого формата нужен ручной просмотр. Текст можно проверить в PDF, PNG, JPEG, TXT, CSV, DOCX или XLSX.");
  }
  if (extracted.pages.reduce((total, page) => total + page.text.length, 0) > MAX_TEXT) throw new Error(sizeMessage);
  if (!extracted.pages.some(page => page.text.trim())) throw new Error("В документе нет читаемого текста.");
  return extracted;
}
