/** Private and link-local ranges only. A rule for the open Internet would go around the VPN. */
export function isLocalTarget(text: string): boolean {
  const match = text.trim().match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})(?:\/(\d{1,2}))?$/);
  if (match) {
    const [a, b, c, d] = match.slice(1, 5).map(Number) as [number, number, number, number];
    const bits = match[5] === undefined ? 32 : Number(match[5]);
    if ([a, b, c, d].some((n) => n > 255) || bits > 32) return false;
    return (a === 10 && bits >= 8) || (a === 172 && b >= 16 && b <= 31 && bits >= 12) || (a === 192 && b === 168 && bits >= 16) || (a === 169 && b === 254 && bits >= 16);
  }
  const six = text.trim().toLowerCase().match(/^(f[cd][0-9a-f]{2}|fe[89ab][0-9a-f]):[0-9a-f:]*(?:\/(\d{1,3}))?$/);
  return six !== null && Number(six[2] ?? 128) <= 128 && Number(six[2] ?? 128) >= 7;
}
