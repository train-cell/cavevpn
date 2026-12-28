/** The public content of an invitation, for people who type it into another WireGuard app. */
export interface Invitation {
  gatewayKey: string;
  endpoints: string[];
  addresses: string[];
  dns: string[];
  confirm: string;
  mtu: number;
}

const bytes = (base64: string): Uint8Array => Uint8Array.from(atob(base64), (c) => c.charCodeAt(0));

export function readInvite(text: string): Invitation | null {
  try {
    const body = text.replace(/\s/g, "").replace(/^cavevpn-invite:/, "");
    const raw = bytes(body.replace(/-/g, "+").replace(/_/g, "/"));
    return JSON.parse(new TextDecoder().decode(raw.slice(4))) as Invitation;
  } catch {
    return null;
  }
}

/** A WireGuard public key as every app shows it: 32 bytes in base64. */
export function isKey(text: string): boolean {
  if (!/^[A-Za-z0-9+/]{43}=$/.test(text)) return false;
  try {
    const raw = bytes(text);
    return raw.length === 32 && btoa(String.fromCharCode(...raw)) === text && raw.some((b) => b !== 0);
  } catch {
    return false;
  }
}

/**
 * The code people compare: the first 96 bits of SHA-256 over the raw key. It
 * has to be the same text the app, cavectl and the gateway show.
 */
export async function keyCode(key: string): Promise<string> {
  const sum = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes(key) as BufferSource));
  const hex = [...sum.slice(0, 12)].map((b) => b.toString(16).padStart(2, "0")).join("").toUpperCase();
  return hex.match(/.{4}/g)!.join("-");
}
