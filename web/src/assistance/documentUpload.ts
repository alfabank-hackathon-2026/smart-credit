const MAX_SIZE = 5 * 1024 * 1024;
const MAX_NAME_BYTES = 256;
const EXTENSIONS = [".pdf", ".png", ".jpg", ".jpeg", ".doc", ".docx", ".xls", ".xlsx", ".csv", ".txt"];

export const DOCUMENT_ACCEPT = EXTENSIONS.join(",");

const FORMAT_ERROR = "Содержимое файла не соответствует расширению или файл повреждён.";
const TEXT_ERROR = "TXT и CSV должны быть в UTF-8. Для CSV нужна таблица, разделённая запятыми, точками с запятой или табуляцией.";

export function documentFileName(name: string): string {
  return name.split(/[\\/]/).filter(Boolean).at(-1) ?? "";
}

function extension(name: string): string {
  const dot = name.lastIndexOf(".");
  return dot < 0 ? "" : name.slice(dot).toLowerCase();
}

export function documentMetadataError(file: Pick<File, "name" | "size">): string | null {
  if (file.size === 0) return "Файл пустой. Выберите документ с содержимым.";
  if (file.size > MAX_SIZE) return "Файл больше 5 МБ. Выберите файл поменьше.";
  const name = documentFileName(file.name);
  if (!name.trim() || name === "." || name === "..") return "У файла отсутствует имя.";
  if (name.includes("\0")) return "Имя файла содержит недопустимый символ.";
  if (new TextEncoder().encode(name).length > MAX_NAME_BYTES) return "Имя файла слишком длинное. Сократите его и повторите загрузку.";
  if (!EXTENSIONS.includes(extension(name))) return "Выберите PDF, PNG, JPG/JPEG, DOC/DOCX, XLS/XLSX, CSV или TXT.";
  return null;
}

function startsWith(bytes: Uint8Array, signature: number[]): boolean {
  return signature.every((value, index) => bytes[index] === value);
}

function csvHasConsistentRows(text: string, separator: string): boolean {
  let state: "start" | "unquoted" | "quoted" | "closed" = "start";
  let width = 1;
  let expectedWidth = 0;
  const endRecord = () => {
    if (state === "start" && width === 1) return true;
    expectedWidth ||= width;
    const valid = expectedWidth === width && width > 1;
    width = 1;
    state = "start";
    return valid;
  };

  for (let i = 0; i < text.length; i++) {
    const character = text[i];
    if (state === "quoted") {
      if (character === '"') {
        if (text[i + 1] === '"') i++;
        else state = "closed";
      }
    } else if (character === separator) {
      width++;
      state = "start";
    } else if (character === "\n" || (character === "\r" && (text[i + 1] === "\n" || i === text.length - 1))) {
      if (character === "\r") i++;
      if (!endRecord()) return false;
    } else if (state === "closed") {
      return false;
    } else if (character === '"') {
      if (state !== "start") return false;
      state = "quoted";
    } else {
      state = "unquoted";
    }
  }
  return state !== "quoted" && endRecord() && expectedWidth > 1;
}

function isText(bytes: Uint8Array, isCsv: boolean): boolean {
  let text: string;
  try {
    text = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    return false;
  }
  if (!text.trim() || /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f]/.test(text)) return false;
  return !isCsv || [",", ";", "\t"].some(separator => csvHasConsistentRows(text, separator));
}

function hasJpegFrame(bytes: Uint8Array): boolean {
  if (!startsWith(bytes, [0xff, 0xd8])) return false;
  const frames = [0xc0, 0xc1, 0xc2, 0xc3, 0xc5, 0xc6, 0xc7, 0xc9, 0xca, 0xcb, 0xcd, 0xce, 0xcf];
  let offset = 2;
  while (offset + 3 < bytes.length && bytes[offset] === 0xff) {
    while (bytes[offset] === 0xff) offset++;
    const marker = bytes[offset++];
    const length = bytes[offset] * 256 + bytes[offset + 1];
    if (offset + length > bytes.length || length < 2 || marker === 0xda || marker === 0xd9) return false;
    if (frames.includes(marker)) {
      return length >= 8 && (bytes[offset + 3] > 0 || bytes[offset + 4] > 0) && (bytes[offset + 5] > 0 || bytes[offset + 6] > 0);
    }
    offset += length;
  }
  return false;
}

function isOffice(bytes: Uint8Array, ext: string): boolean {
  if (ext === ".docx" || ext === ".xlsx") {
    if (!startsWith(bytes, [0x50, 0x4b, 0x03, 0x04])) return false;
    const archive = new TextDecoder("latin1").decode(bytes);
    return archive.includes("[Content_Types].xml") && archive.includes(ext === ".docx" ? "word/document.xml" : "xl/workbook.xml");
  }
  if (!startsWith(bytes, [0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1])) return false;
  const streams = new TextDecoder("utf-16le").decode(bytes);
  return ext === ".doc" ? streams.includes("WordDocument\0") : streams.includes("Workbook\0") || streams.includes("Book\0");
}

// The browser demo needs a quick format check. The Go upload endpoint performs the full parse.
export async function documentUploadError(file: File): Promise<string | null> {
  const error = documentMetadataError(file);
  if (error) return error;
  let buffer: ArrayBuffer;
  try {
    buffer = await file.arrayBuffer();
  } catch {
    return "Не удалось прочитать файл. Выберите его заново.";
  }
  const bytes = new Uint8Array(buffer);
  const ext = extension(documentFileName(file.name));
  switch (ext) {
    case ".txt":
    case ".csv":
      return isText(bytes, ext === ".csv") ? null : TEXT_ERROR;
    case ".pdf":
      return startsWith(bytes, [0x25, 0x50, 0x44, 0x46, 0x2d]) && new TextDecoder().decode(bytes.subarray(-1024)).includes("%%EOF")
        ? null : FORMAT_ERROR;
    case ".png": {
      const view = new DataView(buffer);
      return bytes.length >= 33 && startsWith(bytes, [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 13, 73, 72, 68, 82]) &&
        view.getUint32(16) > 0 && view.getUint32(20) > 0 ? null : FORMAT_ERROR;
    }
    case ".jpg":
    case ".jpeg":
      return hasJpegFrame(bytes) ? null : FORMAT_ERROR;
    default:
      return isOffice(bytes, ext) ? null : FORMAT_ERROR;
  }
}
