import type { SeamTarget, SlimRoom } from './types';

// Axis transposition between game coordinates and screen coordinates:
//   in-game X = N/S axis, Y = W/E axis.
//   on screen (north up): screenX = coord `y`, screenY = coord `x`.
// Step deltas: N→x-1, S→x+1, E→y+1, W→y-1, U→l+1, D→l-1.
export function screenX(room: { x: number; y: number }): number {
  return 'py' in room && typeof room.py === 'number' ? room.py : room.y;
}
export function screenY(room: { x: number; y: number }): number {
  return 'px' in room && typeof room.px === 'number' ? room.px : room.x;
}
export function displayLevel(room: { l: number; pl?: number }): number {
  return typeof room.pl === 'number' ? room.pl : room.l;
}

// Direction unit vectors in SCREEN space (dx, dy). Used to draw exit stubs.
// Screen dx follows coord-y (E=+), screen dy follows
// coord-x (S=+, i.e. north is up).
export const DIR_SCREEN_VEC: Record<string, [number, number]> = {
  N: [0, -1],
  S: [0, 1],
  E: [1, 0],
  W: [-1, 0],
  NE: [1, -1],
  NW: [-1, -1],
  SE: [1, 1],
  SW: [-1, 1],
};

// Coordinate delta of a single step in game (x,y,l) space, per the step-delta
// table above, diagonals included (a layout hint only: a diagonal is its own
// edge, never N then E). Returns null for any other token.
export function stepDelta(dir: string): { dx: number; dy: number; dl: number } | null {
  switch (dir) {
    case 'NE':
      return { dx: -1, dy: 1, dl: 0 };
    case 'NW':
      return { dx: -1, dy: -1, dl: 0 };
    case 'SE':
      return { dx: 1, dy: 1, dl: 0 };
    case 'SW':
      return { dx: 1, dy: -1, dl: 0 };
    case 'N':
      return { dx: -1, dy: 0, dl: 0 };
    case 'S':
      return { dx: 1, dy: 0, dl: 0 };
    case 'E':
      return { dx: 0, dy: 1, dl: 0 };
    case 'W':
      return { dx: 0, dy: -1, dl: 0 };
    case 'U':
      return { dx: 0, dy: 0, dl: 1 };
    case 'D':
      return { dx: 0, dy: 0, dl: -1 };
    default:
      return null;
  }
}

const SEAM_MOVE_WORDS: Record<string, string> = {
  n: 'N', 'с': 'N', 'север': 'N', north: 'N',
  s: 'S', 'ю': 'S', 'юг': 'S', south: 'S',
  e: 'E', 'в': 'E', 'восток': 'E', east: 'E',
  w: 'W', 'з': 'W', 'запад': 'W', west: 'W',
  u: 'U', 'вв': 'U', 'вверх': 'U', 'подняться': 'U', up: 'U',
  d: 'D', 'вн': 'D', 'вниз': 'D', 'опуститься': 'D', down: 'D',
};

// Mirrors mapper.seamDir: a bare movement word, or one after the imported
// "на" ("на восток"); any other command ("climb up") is not a direction. The UI
// uses the result only to preview the same default door-opening command the
// backend route will send.
export function seamDirection(command: string): string {
  const words = command.trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 2 && words[0] === 'на') return SEAM_MOVE_WORDS[words[1]!] ?? '';
  if (words.length !== 1) return '';
  return SEAM_MOVE_WORDS[words[0]!] ?? '';
}

// Every authoritative edge in its persisted source order. Legacy `a` is never
// consulted: partial/dead seams remain visible with nullable targets.
export function seamsOf(room: SlimRoom): SeamTarget[] {
  return room.se.map((edge) => ({
    zone: edge.tz, command: edge.c, tag: edge.tt ?? null,
    source: edge.r, passable: edge.p, order: edge.o,
    to: edge.z != null && edge.x != null && edge.y != null && edge.l != null
      ? { zone: edge.z, x: edge.x, y: edge.y, l: edge.l } : undefined,
  }));
}

// A transition with neither an exact target nor a complete (zone, tag) selector
// cannot be edited in place: it needs its target repaired first. An exact
// portal (a manual one, or a repaired legacy transition) has no tag and is
// addressed by its target cell.
export function seamNeedsTargetRepair(seam: SeamTarget): boolean {
  return seam.tag == null ? seam.to == null : seam.zone === "";
}

// Whether two seams at the same source order are the same transition. The order
// alone is not an identity: a new portal reuses the order of a deleted one, and
// converting a legacy tagged seam into an exact portal drops the (zone, tag)
// selector its editor writes through.
export function sameSeamIdentity(a: SeamTarget, b: SeamTarget): boolean {
  return a.order === b.order && a.tag === b.tag && a.command === b.command && a.zone === b.zone
    && a.to?.zone === b.to?.zone && a.to?.x === b.to?.x && a.to?.y === b.to?.y && a.to?.l === b.to?.l;
}

// What a portal write expects to find at the seam's order (see PortalSelector).
export function portalExpectation(seam: SeamTarget): {
  expect_command: string;
  expect_target?: { zone: string; x: number; y: number; l: number };
} {
  return seam.to
    ? { expect_command: seam.command, expect_target: { zone: seam.to.zone, x: seam.to.x, y: seam.to.y, l: seam.to.l } }
    : { expect_command: seam.command };
}

// Resolve a seam target to a concrete room in the target zone's room list, by
// matching Tag. Mirrors the backend's (zone, tag) seam resolution. `targetRooms`
// is the destination zone's slim rooms (already fetched). Returns null when the
// tag is not found (dangling seam).
export function resolveSeamTarget(target: SeamTarget, targetRooms: SlimRoom[]): SlimRoom | null {
  if (!target.to) return null;
  return targetRooms.find((r) =>
    r.z === target.to!.zone && r.x === target.to!.x && r.y === target.to!.y && r.l === target.to!.l,
  ) ?? null;
}

// Bounds of a room list in SCREEN space (minx..maxx over screenX, miny..maxy over
// screenY). Empty list yields a zeroed box.
export interface Bounds {
  minx: number;
  miny: number;
  maxx: number;
  maxy: number;
}
export function computeBounds(rooms: SlimRoom[]): Bounds {
  if (rooms.length === 0) return { minx: 0, miny: 0, maxx: 0, maxy: 0 };
  let minx = Infinity;
  let miny = Infinity;
  let maxx = -Infinity;
  let maxy = -Infinity;
  for (const r of rooms) {
    const sx = screenX(r);
    const sy = screenY(r);
    if (sx < minx) minx = sx;
    if (sx > maxx) maxx = sx;
    if (sy < miny) miny = sy;
    if (sy > maxy) maxy = sy;
  }
  return { minx, miny, maxx, maxy };
}

// Sorted list of distinct levels (floors) present in a room list.
export function levelsOf(rooms: SlimRoom[]): number[] {
  const set = new Set<number>();
  for (const r of rooms) set.add(displayLevel(r));
  return [...set].sort((a, b) => a - b);
}

// Pick the most-populated level as the default active floor. Returns 0 for an
// empty list. On a tie, the lower level wins (stable).
export function defaultLevel(rooms: SlimRoom[]): number {
  if (rooms.length === 0) return 0;
  const count = new Map<number, number>();
  for (const r of rooms) count.set(displayLevel(r), (count.get(displayLevel(r)) || 0) + 1);
  let best = displayLevel(rooms[0]!);
  let bestCount = -1;
  for (const lvl of [...count.keys()].sort((a, b) => a - b)) {
    const c = count.get(lvl)!;
    if (c > bestCount) {
      bestCount = c;
      best = lvl;
    }
  }
  return best;
}

// Case-insensitive substring search over hints across a room list. Returns the
// matching rooms in list order.
export function searchByHint(rooms: SlimRoom[], query: string): SlimRoom[] {
  const q = query.trim().toLowerCase();
  if (!q) return [];
  return rooms.filter((r) => r.h.toLowerCase().includes(q));
}

// Resolve a target zone name against a set of known zone names, tolerating
// partial matches so NFC/spelling drift or truncation still lands. Exact match
// wins; else the first zone that contains or is contained by the target.
export function findZoneName(target: string, zoneNames: string[]): string | null {
  if (zoneNames.includes(target)) return target;
  return zoneNames.find((z) => z.includes(target) || target.includes(z)) ?? null;
}

// A zone entry from GET /api/map-sets/{id}/zones — an OBJECT `{zone, room_count}`,
// not a bare string. parseZoneList normalizes the response defensively (tolerates
// either shape) so the zone <select> never renders "[object Object]".
export interface ZoneInfo {
  zone: string;
  room_count: number;
}

export function parseZoneList(raw: unknown): ZoneInfo[] {
  if (!Array.isArray(raw)) return [];
  const out: ZoneInfo[] = [];
  for (const z of raw) {
    if (typeof z === 'string') {
      if (z) out.push({ zone: z, room_count: 0 });
    } else if (z && typeof z === 'object') {
      const zone = String((z as { zone?: unknown }).zone ?? '');
      if (zone) out.push({ zone, room_count: Number((z as { room_count?: unknown }).room_count ?? 0) });
    }
  }
  return out;
}
