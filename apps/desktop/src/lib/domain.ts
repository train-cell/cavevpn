/**
 * Turns what a person pastes into a domain name in its ASCII form, or null when
 * it is not one. A pasted address loses everything but the host.
 */
export function readDomain(text: string): string | null {
  const raw = text.trim().toLowerCase();
  if (!raw || /\s/.test(raw)) return null;
  let host: string;
  try {
    host = new URL(raw.includes("://") ? raw : `http://${raw}`).hostname;
  } catch {
    return null;
  }
  host = host.replace(/\.$/, "");
  if (host.length > 253 || host.startsWith("[") || /^[\d.]+$/.test(host)) return null;
  const labels = host.split(".");
  if (labels.length < 2 || !labels.every((label) => /^(?!-)[a-z0-9_-]{1,63}(?<!-)$/.test(label))) return null;
  return host;
}
