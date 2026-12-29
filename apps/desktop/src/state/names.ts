import type { Exit } from "@cavevpn/contracts";

const SHORTEST = 4;

/**
 * Two exits with one name each get the end of their own ID behind it, so that
 * nobody has to guess which is which. The service keeps names apart when it
 * saves them. This is for names that became equal in another way.
 */
export function tellApart(exits: readonly Exit[]): Exit[] {
  const alike = new Map<string, Exit[]>();
  for (const exit of exits) {
    const name = exit.label.normalize("NFC").trim();
    alike.set(name, [...(alike.get(name) ?? []), exit]);
  }
  const names = new Map<string, string>();
  for (const [name, twins] of alike) {
    if (twins.length === 1) continue;
    const ends = twins.map((exit) => exit.exitId.replace(/[^A-Za-z0-9]/g, ""));
    const longest = Math.max(...ends.map((end) => end.length));
    let size = SHORTEST;
    while (size < longest && new Set(ends.map((end) => end.slice(-size))).size < twins.length) size++;
    twins.forEach((exit, i) => names.set(exit.exitId, `${name} (${ends[i]!.slice(-size)})`));
  }
  return exits.map((exit) => (names.has(exit.exitId) ? { ...exit, label: names.get(exit.exitId)! } : exit));
}
