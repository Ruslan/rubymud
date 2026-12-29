// Room knowledge on the map pane: the per-zone markers, the bookmark list and
// the route card's model. Pure data shaping only; the DOM lives in
// routeCard.ts, bookmarks.ts and the Knowledge dialog's notes tab.

/** One annotated cell of a zone (GET /api/map-sets/{id}/knowledge?zone=). */
export interface ZoneKnowledgeEntry {
  x: number;
  y: number;
  l: number;
  hazard: string;
  strategy: string;
  note: boolean;
  battle_log: boolean;
  favorite: boolean;
  label: string;
}

/** One bookmark of the active set (GET /api/sessions/{id}/map-bookmarks). */
export interface BookmarkEntry {
  zone: string;
  x: number;
  y: number;
  l: number;
  name: string;
  label: string;
  order: number;
  room_name: string;
  room_exists: boolean;
  hazard: string;
  strategy: string;
  dt: boolean;
}

/** The hazard cell a paused map walk stopped before (map_walk walk_ahead). */
/** One hazard cell a paused walk stands before. */
export interface MapWalkAheadCell {
  zone: string;
  x: number;
  y: number;
  l: number;
  hint?: string;
  hazard: string;
  strategy?: string;
  // Who wrote the cell's knowledge (an agent, or "" for the player).
  author?: string;
}

// What a walk paused before: the first hazard cell of the next hop (top
// level, as the server sends it) and `also`, the other hazard cells of the
// same hop — one pipe hop is one command, so all of them are passed at once.
export interface MapWalkAhead extends MapWalkAheadCell {
  step: number;
  also?: MapWalkAheadCell[];
}

/** The pause reason once every hazard the walk paused before was cleared. */
export const WALK_HAZARD_CLEARED_CODE = "mapper.walk.hazard_cleared";

const str = (v: unknown): string => (typeof v === "string" ? v : "");
const int = (v: unknown): number | null => (typeof v === "number" && Number.isInteger(v) ? v : null);

export function parseZoneKnowledge(data: unknown): ZoneKnowledgeEntry[] {
  if (!Array.isArray(data)) return [];
  const out: ZoneKnowledgeEntry[] = [];
  for (const item of data) {
    if (!item || typeof item !== "object") continue;
    const o = item as Record<string, unknown>;
    const x = int(o.x), y = int(o.y), l = int(o.l);
    if (x === null || y === null || l === null) continue;
    out.push({
      x, y, l,
      hazard: str(o.hazard), strategy: str(o.strategy),
      note: o.note === true, battle_log: o.battle_log === true,
      favorite: o.favorite === true, label: str(o.label),
    });
  }
  return out;
}

export function parseBookmarks(data: unknown): BookmarkEntry[] {
  const list = data && typeof data === "object" ? (data as { bookmarks?: unknown }).bookmarks : null;
  if (!Array.isArray(list)) return [];
  const out: BookmarkEntry[] = [];
  for (const item of list) {
    if (!item || typeof item !== "object") continue;
    const o = item as Record<string, unknown>;
    const x = int(o.x), y = int(o.y), l = int(o.l);
    if (x === null || y === null || l === null || typeof o.zone !== "string") continue;
    out.push({
      zone: o.zone, x, y, l,
      name: str(o.name), label: str(o.label), order: int(o.order) ?? 0,
      room_name: str(o.room_name), room_exists: o.room_exists === true,
      hazard: str(o.hazard), strategy: str(o.strategy), dt: o.dt === true,
    });
  }
  return out;
}

function parseAheadCell(data: unknown): MapWalkAheadCell | undefined {
  if (!data || typeof data !== "object") return undefined;
  const o = data as Record<string, unknown>;
  const x = int(o.x), y = int(o.y), l = int(o.l);
  if (x === null || y === null || l === null || typeof o.zone !== "string") return undefined;
  const cell: MapWalkAheadCell = { zone: o.zone, x, y, l, hazard: str(o.hazard) };
  if (typeof o.hint === "string" && o.hint) cell.hint = o.hint;
  if (typeof o.strategy === "string" && o.strategy) cell.strategy = o.strategy;
  if (typeof o.author === "string" && o.author) cell.author = o.author;
  return cell;
}

export function parseWalkAhead(data: unknown): MapWalkAhead | undefined {
  const first = parseAheadCell(data);
  if (!first) return undefined;
  const o = data as Record<string, unknown>;
  const ahead: MapWalkAhead = { ...first, step: int(o.step) ?? 0 };
  if (Array.isArray(o.also)) {
    const also = o.also.map(parseAheadCell).filter((c): c is MapWalkAheadCell => c !== undefined);
    if (also.length > 0) ahead.also = also;
  }
  return ahead;
}

/** Every hazard cell of a pause, the first included. */
export function aheadCells(ahead: MapWalkAhead): MapWalkAheadCell[] {
  return [ahead, ...(ahead.also ?? [])];
}

export function cellKey(c: { x: number; y: number; l: number }): string {
  return `${c.x},${c.y},${c.l}`;
}

/** Whether a zone entry carries anything besides a bookmark. */
export function hasNotes(e: ZoneKnowledgeEntry): boolean {
  return e.hazard !== "" || e.strategy !== "" || e.note || e.battle_log;
}

/** Shorten free text for a one-line view (hover tip, list), on a code point. */
export function clipText(text: string, max: number): string {
  const flat = text.replace(/\s+/g, " ").trim();
  const chars = [...flat];
  return chars.length <= max ? flat : `${chars.slice(0, Math.max(1, max - 1)).join("")}…`;
}

/** Search folding as the server does it: Unicode lower case, ё read as е. */
export function foldSearch(text: string): string {
  return text.toLocaleLowerCase().replace(/ё/g, "е");
}

/**
 * Filters bookmarks by a query: every whitespace-separated word must occur in
 * the bookmark's name, room name or zone, or, for a number, equal its floor.
 * Order is kept (the server's stable order).
 */
export function filterBookmarks(list: readonly BookmarkEntry[], query: string): BookmarkEntry[] {
  const words = foldSearch(query).split(/\s+/).filter(Boolean);
  if (words.length === 0) return [...list];
  return list.filter((b) => {
    const hay = foldSearch(`${b.name}\n${b.room_name}\n${b.zone}`);
    return words.every((w) => hay.includes(w) || (/^-?\d+$/.test(w) && Number(w) === b.l));
  });
}

/** POST map-path as the route card reads it. */
export interface RouteCardResponse {
  reachable: boolean;
  here?: boolean;
  reason?: string;
  dt?: boolean;
  no_room?: boolean;
  trap_only?: boolean;
  vetoed_only?: boolean;
  doors?: number;
  locked?: number;
  delayed_openings?: number;
  open_delay_ms?: number;
  steps?: Array<{ step: number; zone: string; portal?: boolean; seam?: boolean; door?: string }>;
  zones?: string[];
  portals?: number;
  warnings?: Array<{ step: number; zone: string; x: number; y: number; l: number; hint?: string; hazard?: string; strategy?: string }>;
  conditional_traps?: Array<{ zone: string; x: number; y: number; l: number; var: string; value: string }>;
}

export interface RouteWarning {
  step: number;
  zone: string;
  x: number;
  y: number;
  l: number;
  hint: string;
  hazard: string;
  strategy: string;
}

export type RouteCardModel =
  | { kind: "ready"; steps: number; zones: string[]; portals: number; doors: number; locked: number;
    delayed: number; delayMS: number; warnings: RouteWarning[]; hazards: number; conditions: string[] }
  | { kind: "blocked"; reason: "here" | "dt" | "no_room" | "server"; text: string };

/**
 * Shapes a map-path answer for the card. A blocked route has a reason and
 * «Идти» is disabled; the route itself is never recomputed on the client.
 */
export function routeCardModel(res: RouteCardResponse): RouteCardModel {
  if (!res.reachable) {
    if (res.dt) return { kind: "blocked", reason: "dt", text: "" };
    if (res.no_room) return { kind: "blocked", reason: "no_room", text: "" };
    return { kind: "blocked", reason: "server", text: res.reason ?? "" };
  }
  if (res.here || (res.steps?.length ?? 0) === 0) return { kind: "blocked", reason: "here", text: "" };
  const warnings: RouteWarning[] = (res.warnings ?? []).map((w) => ({
    step: w.step, zone: w.zone, x: w.x, y: w.y, l: w.l,
    hint: w.hint ?? "", hazard: w.hazard ?? "", strategy: w.strategy ?? "",
  }));
  const conditions = [...new Set((res.conditional_traps ?? []).map((c) => `${c.var} = ${c.value}`))];
  return {
    kind: "ready",
    steps: res.steps?.length ?? 0,
    zones: res.zones ?? [],
    portals: res.portals ?? 0,
    doors: res.doors ?? 0,
    locked: res.locked ?? 0,
    delayed: res.delayed_openings ?? 0,
    delayMS: res.open_delay_ms ?? 0,
    warnings,
    hazards: warnings.filter((w) => w.hazard !== "").length,
    conditions,
  };
}
