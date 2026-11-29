// The bearer secret stays in the URL fragment and is sent only in a POST body.
export function clientHandoffEntry(pathname: string, hash: string): { token: string | null } | null {
  if (!/^\/client-access\/?$/.test(pathname)) return null;
  let token = "";
  try { token = decodeURIComponent(hash.slice(1)); } catch { /* An invalid fragment is an invalid link. */ }
  return { token: /^[A-Za-z0-9_-]{32,256}$/.test(token) ? token : null };
}

export function clientHandoffTarget(value: unknown): string | null {
  return typeof value === "string" && /^\/cabinet\/applications\/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}#documents$/i.test(value) ? value : null;
}

export const invalidClientLink = "Ссылка недействительна, отозвана или срок её действия истёк. Попросите агента прислать новую ссылку.";
