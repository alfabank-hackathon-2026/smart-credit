import type { Worker as OcrWorker } from "tesseract.js";

const base = `${import.meta.env?.BASE_URL ?? "/"}assets/document-ocr-v1`;
export const OCR_MAX_SOURCE_PIXELS = 16_000_000;
export const OCR_MAX_RENDER_PIXELS = 3_000_000;
export const OCR_MAX_PAGES = 3;
export const OCR_WARNING = "Текст распознан со скана. Перед использованием сверьте реквизиты, даты и суммы с оригиналом.";

export function validateImageDimensions(bytes: Uint8Array, jpeg: boolean) {
  const data = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  let width = 0;
  let height = 0;
  if (!jpeg && bytes.length >= 24 && data.getUint32(0) === 0x89504e47 && data.getUint32(12) === 0x49484452) {
    width = data.getUint32(16);
    height = data.getUint32(20);
  }
  if (jpeg && bytes[0] === 0xff && bytes[1] === 0xd8) {
    let offset = 2;
    while (offset + 8 < bytes.length && bytes[offset] === 0xff) {
      while (bytes[offset] === 0xff) offset++;
      const marker = bytes[offset++];
      if (offset + 7 > bytes.length || marker === 0xda || marker === 0xd9) break;
      const length = data.getUint16(offset);
      if (length < 2 || offset + length > bytes.length) break;
      if (marker >= 0xc0 && marker <= 0xcf && ![0xc4, 0xc8, 0xcc].includes(marker)) {
        height = data.getUint16(offset + 3);
        width = data.getUint16(offset + 5);
        break;
      }
      offset += length;
    }
  }
  if (!width || !height) throw new Error("Размеры изображения не распознаны. Проверьте оригинал.");
  if (width * height > OCR_MAX_SOURCE_PIXELS || Math.max(width, height) > 8000) {
    throw new Error("Скан превышает лимит распознавания в 16 мегапикселей или 8000 пикселей по стороне.");
  }
  return { width, height };
}

// A PDF may need several pages recognized. Share one lazily initialized worker within that file.
export function documentOcr(signal?: AbortSignal) {
  const controller = new AbortController();
  let worker: OcrWorker | undefined;
  let ready: Promise<OcrWorker> | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const close = () => {
    clearTimeout(timer);
    signal?.removeEventListener("abort", close);
    controller.abort();
    void worker?.terminate();
    worker = undefined;
  };
  signal?.addEventListener("abort", close, { once: true });
  async function recognize(image: Blob | HTMLCanvasElement) {
    signal?.throwIfAborted();
    controller.signal.throwIfAborted();
    if (!ready) {
      timer = setTimeout(close, 45_000);
      ready = import("tesseract.js").then(async ({ createWorker, OEM }) => {
        controller.signal.throwIfAborted();
        const created = await createWorker(["rus", "eng"], OEM.LSTM_ONLY, {
          workerPath: base + "/worker.min.js", corePath: base + "/tesseract-core-lstm.wasm.js",
          langPath: base, workerBlobURL: false, cacheMethod: "none",
          errorHandler() { close(); },
        });
        if (controller.signal.aborted) {
          await created.terminate();
          controller.signal.throwIfAborted();
        }
        worker = created;
        return created;
      });
    }
    let stop: (() => void) | undefined;
    const interrupted = new Promise<never>((_, reject) => {
      stop = () => reject(new Error("Не удалось завершить распознавание скана. Проверьте оригинал."));
      controller.signal.addEventListener("abort", stop, { once: true });
    });
    try {
      const result = await Promise.race([ready.then(w => w.recognize(image)), interrupted]);
      return result.data.text.trim();
    } finally {
      if (stop) controller.signal.removeEventListener("abort", stop);
    }
  }
  return { recognize, close };
}
