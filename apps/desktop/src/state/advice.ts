import type { Exit } from "@cavevpn/contracts";

/** A piece of a text. "name" comes from this window and not from whoever wrote the text. */
export interface Piece {
  text: string;
  name?: string;
}

/** "Exit 2", "έξοδος 2", "εξόδου 2". A word that only ends like that does not count. */
const NUMBERED = /(?<!\p{L})(?:exit|[εέ]ξ[οό]δ\p{L}{1,3})\s+(\d{1,2})(?!\d)/giu;

/**
 * The service and the model call exits by number, because they must not know
 * the names. The window knows them, and puts each one behind its number.
 */
export function withNames(text: string, exitIds: readonly string[], exits: readonly Exit[], gone: string): Piece[] {
  const pieces: Piece[] = [];
  let from = 0;
  for (const match of text.matchAll(NUMBERED)) {
    const id = exitIds[Number(match[1]) - 1];
    if (id === undefined) continue;
    const end = match.index + match[0].length;
    pieces.push({ text: text.slice(from, end), name: exits.find((exit) => exit.exitId === id)?.label ?? gone });
    from = end;
  }
  if (from < text.length) pieces.push({ text: text.slice(from) });
  return pieces;
}
