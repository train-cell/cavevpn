function channels(hex: string): [number, number, number] {
  const value = Number.parseInt(hex.slice(1), 16);
  return [(value >> 16) & 255, (value >> 8) & 255, value & 255];
}

function luminance(hex: string): number {
  const [r, g, b] = channels(hex).map((v) => {
    const c = v / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  }) as [number, number, number];
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

/** WCAG 2.2 contrast ratio, 1 to 21, not rounded so that 4.499 stays a failure. */
export function contrastRatio(a: string, b: string): number {
  const [high, low] = [luminance(a), luminance(b)].sort((x, y) => y - x) as [number, number];
  return (high + 0.05) / (low + 0.05);
}

/** Colour that results from `top` with an opacity over `bottom`. */
export function blend(top: string, bottom: string, opacity: number): string {
  const [a, b] = [channels(top), channels(bottom)];
  return `#${a.map((v, i) => Math.round(v * opacity + b[i]! * (1 - opacity)).toString(16).padStart(2, "0")).join("")}`;
}
