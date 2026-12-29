/**
 * Folds a name so that case, accents and punctuation do not matter. The pack
 * builder and the search field both use this function, so a stored key and a
 * typed query are always folded the same way.
 */
const SPECIAL: Record<string, string> = {
  ς: "σ", ß: "ss", æ: "ae", œ: "oe", ø: "o", ł: "l", đ: "d", ð: "d", þ: "th", ı: "i", ħ: "h", ŋ: "n", ə: "e",
};

export function normalizeName(text: string): string {
  let out = "";
  let gap = false;
  for (const ch of text.normalize("NFD").toLowerCase()) {
    const code = ch.codePointAt(0)!;
    // Combining marks carry the accents once the text is decomposed.
    if (code >= 0x300 && code <= 0x36f) continue;
    // Apostrophes join a word ("Xi'an"), every other separator splits it.
    if (ch === "'" || ch === "\u2019" || ch === "\u02bb") continue;
    const folded = SPECIAL[ch] ?? ch;
    if (/[\p{L}\p{N}]/u.test(folded)) {
      if (gap && out) out += " ";
      gap = false;
      out += folded;
    } else {
      gap = true;
    }
  }
  return out;
}

/** ASCII slug used for stable place identifiers. */
export function slugify(text: string): string {
  return normalizeName(text).replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");
}
