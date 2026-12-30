/**
 * QR codes after ISO/IEC 18004: bytes only, error correction M, versions 1 to
 * 20. That holds 666 bytes, twice what a phone needs here.
 */

/** Error correction M: bytes of correction in each block, and how many blocks. */
const CORRECTION = [10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24, 28, 28, 26, 26, 26];
const BLOCKS = [1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10, 10, 11, 13, 14, 16];

/** Product in the field of 256 elements that the standard uses. */
function times(a: number, b: number): number {
  let out = 0;
  for (let i = 7; i >= 0; i--) out = (out << 1) ^ ((out >>> 7) * 0x11d) ^ (((b >>> i) & 1) * a);
  return out;
}

/** The Reed-Solomon bytes that belong to a block of data. */
export function correction(data: readonly number[], length: number): number[] {
  const divisor: number[] = Array.from({ length }, (_, i) => (i === length - 1 ? 1 : 0));
  for (let i = 0, root = 1; i < length; i++, root = times(root, 2)) {
    for (let j = 0; j < length; j++) divisor[j] = times(divisor[j]!, root) ^ (divisor[j + 1] ?? 0);
  }
  const rest: number[] = Array.from({ length }, () => 0);
  for (const b of data) {
    const factor = b ^ rest.shift()!;
    rest.push(0);
    divisor.forEach((d, i) => (rest[i]! ^= times(d, factor)));
  }
  return rest;
}

/** Appends the remainder that lets a reader repair the few bits about the code itself. */
function guarded(value: number, bits: number, divisor: number): number {
  let rest = value;
  for (let i = 0; i < bits; i++) rest = (rest << 1) ^ ((rest >>> (bits - 1)) * divisor);
  return (value << bits) | rest;
}

/** Level M is 00 in the standard, so only the mask is left. */
export const formatBits = (mask: number): number => guarded(mask, 10, 0x537) ^ 0x5412;
export const versionBits = (version: number): number => guarded(version, 12, 0x1f25);

/** The rows and columns where the small squares stand. */
export function alignment(version: number): number[] {
  if (version === 1) return [];
  const count = Math.floor(version / 7) + 2;
  const step = Math.ceil((version * 4 + 4) / (count * 2 - 2)) * 2;
  return [6, ...Array.from({ length: count - 1 }, (_, i) => version * 4 + 10 - (count - 2 - i) * step)];
}

/** All bytes that a version can carry, with the ones for correction. */
function capacity(version: number): number {
  const squares = alignment(version).length;
  const modules = (version * 4 + 17) ** 2 - 3 * 64 - 31 - 2 * (version * 4 + 1) - (squares ? (squares ** 2 - 3) * 25 - (squares - 2) * 10 : 0) - (version >= 7 ? 36 : 0);
  return Math.floor(modules / 8);
}

/** The data with its length and padding, cut into blocks, corrected and mixed. */
function codewords(data: Uint8Array): { version: number; words: number[] } {
  const room = (v: number): number => capacity(v) - CORRECTION[v - 1]! * BLOCKS[v - 1]!;
  let version = 1;
  while (version <= 20 && room(version) < data.length + (version < 10 ? 2 : 3)) version++;
  if (version > 20) throw new RangeError("too long for a QR code");
  // Four bits for the kind, eight or sixteen for the length, four that end it.
  const size = version < 10 ? [data.length] : [data.length >> 8, data.length & 255];
  const nibbles = [4, ...[...size, ...data].flatMap((b) => [b >> 4, b & 15]), 0];
  const all = Array.from({ length: nibbles.length / 2 }, (_, i) => (nibbles[2 * i]! << 4) | nibbles[2 * i + 1]!);
  for (let i = 0; all.length < room(version); i++) all.push(i % 2 ? 0x11 : 0xec);

  const count = BLOCKS[version - 1]!;
  const short = Math.floor(all.length / count);
  const longOnes = all.length % count; // they come last
  let at = 0;
  const blocks = Array.from({ length: count }, (_, i) => all.slice(at, (at += short + (i >= count - longOnes ? 1 : 0))));
  const checks = blocks.map((b) => correction(b, CORRECTION[version - 1]!));
  const mix = (list: number[][], length: number): number[] => Array.from({ length }, (_, i) => list.flatMap((b) => (i < b.length ? [b[i]!] : []))).flat();
  return { version, words: [...mix(blocks, short + 1), ...mix(checks, CORRECTION[version - 1]!)] };
}

const MASKS: readonly ((x: number, y: number) => boolean)[] = [
  (x, y) => (x + y) % 2 === 0,
  (_, y) => y % 2 === 0,
  (x) => x % 3 === 0,
  (x, y) => (x + y) % 3 === 0,
  (x, y) => (Math.floor(x / 3) + Math.floor(y / 2)) % 2 === 0,
  (x, y) => ((x * y) % 2) + ((x * y) % 3) === 0,
  (x, y) => (((x * y) % 2) + ((x * y) % 3)) % 2 === 0,
  (x, y) => (((x + y) % 2) + ((x * y) % 3)) % 2 === 0,
];

/** How hard a pattern is to read, by the four rules of the standard. */
function penalty(dark: readonly boolean[][]): number {
  const size = dark.length;
  let points = 0;
  const across = dark.map((row) => row.map((d) => (d ? "1" : "0")).join(""));
  const down = dark.map((_, x) => dark.map((row) => (row[x] ? "1" : "0")).join(""));
  for (const line of [...across, ...down]) {
    for (const run of line.match(/0{5,}|1{5,}/g) ?? []) points += run.length - 2;
    for (let i = 0; i + 11 <= size; i++) if (["10111010000", "00001011101"].includes(line.slice(i, i + 11))) points += 40;
  }
  for (let y = 1; y < size; y++) {
    for (let x = 1; x < size; x++) if (dark[y]![x] === dark[y - 1]![x] && dark[y]![x] === dark[y]![x - 1] && dark[y]![x] === dark[y - 1]![x - 1]) points += 3;
  }
  const share = across.join("").replaceAll("0", "").length / size ** 2;
  return points + Math.floor(Math.abs(share * 100 - 50) / 5) * 10;
}

/** Rows of a QR code, true for a dark square. The light border is not in it. */
export function qr(text: string): boolean[][] {
  const { version, words } = codewords(new TextEncoder().encode(text));
  const size = version * 4 + 17;
  // Undefined squares are the ones that data may use.
  const fixed: (boolean | undefined)[][] = Array.from({ length: size }, () => Array.from({ length: size }, () => undefined));
  const put = (x: number, y: number, dark: boolean): void => {
    if (x >= 0 && y >= 0 && x < size && y < size) fixed[y]![x] = dark;
  };
  for (let i = 0; i < size; i++) {
    put(6, i, i % 2 === 0);
    put(i, 6, i % 2 === 0);
  }
  const spots = alignment(version);
  for (const cy of spots) {
    for (const cx of spots) {
      if ((cx === 6 && cy === 6) || (cx === 6 && cy === size - 7) || (cx === size - 7 && cy === 6)) continue;
      for (let y = -2; y <= 2; y++) for (let x = -2; x <= 2; x++) put(cx + x, cy + y, Math.max(Math.abs(x), Math.abs(y)) !== 1);
    }
  }
  for (const [cx, cy] of [[3, 3], [size - 4, 3], [3, size - 4]] as const) {
    for (let y = -4; y <= 4; y++) {
      for (let x = -4; x <= 4; x++) {
        const ring = Math.max(Math.abs(x), Math.abs(y));
        put(cx + x, cy + y, ring !== 2 && ring !== 4);
      }
    }
  }
  if (version >= 7) {
    for (let i = 0; i < 18; i++) {
      const dark = ((versionBits(version) >> i) & 1) === 1;
      put(size - 11 + (i % 3), Math.floor(i / 3), dark);
      put(Math.floor(i / 3), size - 11 + (i % 3), dark);
    }
  }
  const format = (mask: number): void => {
    for (let i = 0; i < 15; i++) {
      const dark = ((formatBits(mask) >> i) & 1) === 1;
      put(8, i < 6 ? i : i < 8 ? i + 1 : size - 15 + i, dark);
      put(i < 8 ? size - 1 - i : i < 9 ? 7 : 14 - i, 8, dark);
    }
    put(8, size - 8, true);
  };
  format(0);

  // Two columns at a time from the right, up and down in turns.
  const free: [number, number][] = [];
  for (let right = size - 1, up = true; right > 0; right -= 2, up = !up) {
    if (right === 6) right--;
    for (let i = 0; i < size; i++) {
      const y = up ? size - 1 - i : i;
      for (const x of [right, right - 1]) if (fixed[y]![x] === undefined) free.push([x, y]);
    }
  }
  let best: { points: number; dark: boolean[][] } | null = null;
  for (const [mask, flips] of MASKS.entries()) {
    format(mask);
    const dark = fixed.map((row) => row.map((d) => d === true));
    free.forEach(([x, y], i) => (dark[y]![x] = (((words[i >> 3] ?? 0) >> (7 - (i & 7))) & 1) === 1 !== flips(x, y)));
    const points = penalty(dark);
    if (!best || points < best.points) best = { points, dark };
  }
  return best!.dark;
}
