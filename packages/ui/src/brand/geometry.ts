/**
 * The mark is a map of a cave: a rock seen from above as contour lines, with
 * one opening. The same two outlines, moved apart, draw the larger scenes.
 */
type Line = readonly number[];

const OPENING: Line = [11.8, 31.5, 13.7, 28.8, 13.6, 25.6, 13.9, 22.6, 14.2, 19.4, 15.4, 17.4, 17.9, 17.4, 20.5, 17.4, 21.9, 19.5, 22.1, 22.6, 22.3, 25.3, 22.4, 27.8, 23.8, 30];
const CONTOUR: Line = [6.3, 28, 9.2, 25.5, 9, 22, 9.5, 18.7, 10.2, 13.9, 13.1, 10.7, 17.7, 10.7, 22.4, 10.7, 25.5, 13.9, 26, 18.9, 26.2, 21.2, 26.3, 23.5, 27.6, 25.6];

const round = (v: number): number => Math.round(v * 100) / 100;

/**
 * 0 is the opening, 1 the first contour, and larger numbers lie further out.
 * `flare` carries both ends on in their own direction, so that a line leaves a
 * drawing at its edge and does not stop inside it.
 */
export function contour(distance: number, scale = 1, dx = 0, dy = 0, flare = 0): string {
  const p = OPENING.map((v, i) => round((v + (CONTOUR[i]! - v) * distance) * scale + (i % 2 ? dy : dx)));
  const curves: string[] = [];
  for (let i = 2; i < p.length; i += 6) curves.push(`C${p.slice(i, i + 6).join(" ")}`);
  const curve = `${p[0]} ${p[1]}${curves.join("")}`;
  if (!flare) return `M${curve}`;
  const beyond = (end: number, before: number): string => [0, 1].map((k) => round(p[end + k]! + (p[end + k]! - p[before + k]!) * flare)).join(" ");
  return `M${beyond(0, 2)}L${curve}L${beyond(p.length - 2, p.length - 4)}`;
}
