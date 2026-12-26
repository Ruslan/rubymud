import { parseLiveExits } from './cellMenu';

// Canonical display order, as the backend writes exits everywhere.
const ORDER = ['N', 'S', 'E', 'W', 'U', 'D', 'NE', 'NW', 'SE', 'SW'];

// canonicalExits renders an exits string in one notation whatever the server
// or the stored map wrote ("north east (south)" and "N E S" alike): canonical
// letters in the canonical order, a door in parentheses, and any word that is
// not a direction (something to enter, "tree") kept at the end as written. A
// dead end is "none". Two strings that describe the same exits render the same.
export function canonicalExits(exits: string): string {
  const lower = (exits ?? '').toLowerCase();
  const doors = new Set<string>();
  for (const m of lower.matchAll(/\(([^)]*)\)/g)) {
    for (const d of parseLiveExits(m[1])) doors.add(d);
  }
  const dirs = parseLiveExits(lower);
  const words: string[] = [];
  for (const tok of lower.replace(/[()[\]]/g, ' ').split(/\s+/)) {
    if (tok === '' || tok === 'none' || parseLiveExits(tok).length > 0) continue;
    if (!words.includes(tok)) words.push(tok);
  }
  const parts = ORDER.filter((d) => dirs.includes(d)).map((d) => (doors.has(d) ? `(${d})` : d));
  parts.push(...words);
  return parts.length > 0 ? parts.join(' ') : 'none';
}

// sameRoomText reports two room texts that differ only in whitespace.
export function sameRoomText(a: string, b: string): boolean {
  const norm = (s: string) => (s ?? '').replace(/\s+/g, ' ').trim();
  return norm(a) === norm(b);
}
