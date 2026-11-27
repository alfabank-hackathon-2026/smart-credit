// The server performs the authoritative PDF envelope and size checks.
export async function requestedPDFError(file: Pick<File, "size" | "slice">): Promise<string | undefined> {
  if (!file.size || file.size > 5 * 1024 * 1024) return "Выберите PDF размером до 5 МиБ.";
  const header = await file.slice(0, 5).text();
  if (header !== "%PDF-") return "Выберите файл PDF.";
}
