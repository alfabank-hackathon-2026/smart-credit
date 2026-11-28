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

async function officeText(bytes: Uint8Array, word: boolean): Promise<Extraction> {
  const { Unzip, UnzipInflate } = await import("fflate");
  const xml = new Map<string, Document>();
  const wanted = word ? /^word\/document\.xml$/ : /^xl\/(?:worksheets\/sheet\d+|sharedStrings)\.xml$/;
  let inflated = 0;
  let entries = 0;
  const unzip = new Unzip(file => {
    if (++entries > 2500) throw new Error(sizeMessage);
    if (!wanted.test(file.name)) return;
    const parts: string[] = [];
    const decoder = new TextDecoder("utf-8", { fatal: true });
    file.ondata = (err, data, final) => {
      if (err) throw err;
      inflated += data.length;
      if (inflated > MAX_TEXT * 4) throw new Error(sizeMessage);
      parts.push(decoder.decode(data, { stream: !final }));
      if (!final) return;
      const source = parts.join("");
      if (/<!DOCTYPE/i.test(source)) throw new Error("XML с внешними определениями требует ручной проверки.");
      const document = new DOMParser().parseFromString(source, "application/xml");
      if (document.getElementsByTagName("parsererror").length) throw new Error("Не удалось прочитать структуру документа Office.");
      xml.set(file.name, document);
    };
    file.start();
  });
  unzip.register(UnzipInflate);
  for (let i = 0; i < bytes.length; i += 2048) {
    unzip.push(bytes.subarray(i, i + 2048), i + 2048 >= bytes.length);
  }
  const elements = (root: Document | Element, tag: string) => Array.from(root.getElementsByTagNameNS("*", tag));
  const texts = (node: Element) => elements(node, "t").map(el => el.textContent ?? "").join("");
  if (word) {
    const document = xml.get("word/document.xml");
    if (!document) throw new Error("Не найдена текстовая часть DOCX.");
    const paragraphs = elements(document, "p").map(texts);
    return { pages: [{ place: "DOCX", text: paragraphs.join("\n") }], warnings: [] };
  }
  const shared = xml.get("xl/sharedStrings.xml");
  const strings = shared ? elements(shared, "si").map(texts) : [];
  const pages: TextPage[] = [];
  for (const [name, sheet] of xml) {
    const number = /^xl\/worksheets\/sheet(\d+)\.xml$/.exec(name)?.[1];
    if (!number) continue;
    const rows = elements(sheet, "row").map(row => elements(row, "c").map(cell => {
      const raw = elements(cell, "v")[0]?.textContent ?? "";
      if (cell.getAttribute("t") === "s") return strings[Number(raw)] ?? "";
      if (cell.getAttribute("t") === "inlineStr") return texts(cell);
      return raw;
    }).join(" | "));
    pages.push({ place: `XLSX · sheet${number}`, text: rows.join("\n") });
  }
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
      // Recognize a labelled two-column row while keeping quoted decimal commas intact.
      const pair = /^\s*(?:"((?:[^"]|"")*)"|([^,;"\r\n]+))\s*([,;])\s*(?:"((?:[^"]|"")*)"|([^,;"\r\n]+))\s*$/u;
      text = text.split(/\r?\n/).map(line => {
        const match = pair.exec(line);
        return match ? `${(match[1] ?? match[2]).replaceAll('""', '"').trim()} | ${(match[4] ?? match[5]).replaceAll('""', '"').trim()}` : line;
      }).join("\n");
    }
    extracted = { pages: [{ place: ext === "csv" ? "CSV" : "файл", text }], warnings: [] };
  } else {
    throw new Error("Для этого формата нужен ручной просмотр. Текст можно проверить в PDF, PNG, JPEG, TXT, CSV, DOCX или XLSX.");
  }
  if (extracted.pages.reduce((total, page) => total + page.text.length, 0) > MAX_TEXT) throw new Error(sizeMessage);
  if (!extracted.pages.some(page => page.text.trim())) throw new Error("В документе нет читаемого текста.");
  return extracted;
}
