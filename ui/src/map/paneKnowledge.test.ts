import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fetchMock = vi.fn();
vi.mock("../dom", () => ({
  fetchWithToken: (url: string, init?: RequestInit) => fetchMock(url, init),
}));

import { MapPaneController, type MapWalkState } from "./pane";
import type { MapRenderer } from "./renderer";
import type { PlayerPosition, SlimRoom } from "./types";

// Room knowledge, bookmarks and the route card in the map pane, against an
// in-memory stand-in for the REST endpoints. Invented test location
// «Лощина проб» (E = y+1): the player stands on «Поляна у камня-ориентира»
// (0,0); east is «Колодец с синей крышкой» (0,1), then «Лавка стеклянных
// пуговиц» (0,2); north (-1,0) is an unknown cell. «Посёлок-образец» is
// another zone of the set.

const ZONE = "Лощина проб";
const OTHER = "Посёлок-образец";

function slim(over: Partial<SlimRoom> = {}): SlimRoom {
  return {
    z: ZONE, t: 1, h: "Поляна у камня-ориентира", x: 0, y: 0, l: 0, e: ["E"], d: [], ch: 0, se: [],
    p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0, m: [], mb: [], g: ["E"], gf: [], ...over,
  } as SlimRoom;
}
const glade = () => slim();
const well = () => slim({ h: "Колодец с синей крышкой", y: 1, e: ["W", "E"], g: ["W", "E"] });
const shop = () => slim({ h: "Лавка стеклянных пуговиц", y: 2, e: ["W"], g: ["W"] });
const mill = () => slim({ z: OTHER, h: "Чердак мельницы", x: 3, y: 3, l: 2, e: [], g: [] });

function pos(over: Partial<PlayerPosition> = {}): PlayerPosition {
  return { valid: true, zone: ZONE, x: 0, y: 0, l: 0, confidence: "green", pendingMoves: 0, eventDescribesCell: true, ...over };
}

function jsonRes(body: unknown, status = 200): Response {
  return { ok: status < 400, status, json: async () => body, text: async () => JSON.stringify(body) } as unknown as Response;
}

type Cell = {
  zone: string; x: number; y: number; l: number;
  hazard: string; strategy: string; note: string; battle_log: string; author: string;
  favorite: boolean; favorite_label: string; updated_at: string | null;
};

const ROOM_NAMES: Record<string, string> = {
  [`${ZONE}:0,0,0`]: "Поляна у камня-ориентира",
  [`${ZONE}:0,1,0`]: "Колодец с синей крышкой",
  [`${ZONE}:0,2,0`]: "Лавка стеклянных пуговиц",
  [`${OTHER}:3,3,2`]: "Чердак мельницы",
};

describe("map pane room knowledge", () => {
  let pane: MapPaneController;
  let cells: Map<string, Cell>;
  let requests: Array<{ method: string; url: string; body?: Record<string, unknown> }>;
  let pathReply: Record<string, unknown>;
  let walkReply: MapWalkState;
  // The session's active set as the server sees it, the pane's (what
  // getActiveMapSetID answers), and the sets with their fork sources.
  let serverSet: number;
  let paneSet: number;
  let mapSets: Array<{ id: number; forked_from_id: number | null }>;
  // The well is deleted from the map (a topology edit elsewhere).
  let wellGone: boolean;

  const key = (zone: string, x: number, y: number, l: number) => `${zone}:${x},${y},${l}`;
  const blank = (zone: string, x: number, y: number, l: number): Cell => ({
    zone, x, y, l, hazard: "", strategy: "", note: "", battle_log: "", author: "", favorite: false, favorite_label: "", updated_at: null,
  });
  const cellJSON = (c: Cell) => {
    const name = ROOM_NAMES[key(c.zone, c.x, c.y, c.l)] ?? "";
    const exists = !!(c.hazard || c.strategy || c.note || c.battle_log || c.favorite);
    return {
      ok: true, map_set_id: serverSet, ...c, exists, room_exists: name !== "", room_name: name,
      display_name: c.favorite_label || name, updated_at: exists ? c.updated_at : null,
    };
  };
  const setCell = (zone: string, x: number, y: number, l: number, over: Partial<Cell>) => {
    const k = key(zone, x, y, l);
    cells.set(k, { ...(cells.get(k) ?? blank(zone, x, y, l)), updated_at: "2026-12-29T10:00:00Z", ...over });
  };

  beforeEach(() => {
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
      () => new Proxy({}, { get: (t, p) => (p in t ? (t as never)[p] : () => {}) }) as unknown as CanvasRenderingContext2D,
    );
    cells = new Map();
    requests = [];
    pathReply = { reachable: false, reason: "no route" };
    walkReply = { active: true, epoch: 1, job_id: 3, current: 0, total: 2, state: "running" };
    serverSet = 1;
    paneSet = 1;
    mapSets = [{ id: 1, forked_from_id: null }];
    wellGone = false;
    fetchMock.mockReset();
    fetchMock.mockImplementation((rawURL: string, init?: RequestInit) => {
      const url = decodeURIComponent(rawURL);
      const method = init?.method ?? "GET";
      const body = init?.body ? JSON.parse(String(init.body)) as Record<string, unknown> : undefined;
      requests.push({ method, url, ...(body ? { body } : {}) });
      const q = new URL(`http://x${url}`).searchParams;
      if (url.includes("map-live-room")) return Promise.resolve(jsonRes({ seen: false }));
      if (url === "/api/map-sets") return Promise.resolve(jsonRes(mapSets.map((m) => ({ ...m, name: `set ${m.id}` }))));
      if (/\/api\/map-sets\/\d+\/zones$/.test(url)) return Promise.resolve(jsonRes([{ zone: ZONE, room_count: 3 }, { zone: OTHER, room_count: 1 }]));
      if (url.includes("/death-traps")) return Promise.resolve(jsonRes([]));
      if (/\/api\/map-sets\/\d+\/knowledge\?/.test(url)) {
        const zone = q.get("zone");
        return Promise.resolve(jsonRes([...cells.values()].filter((c) => c.zone === zone).map((c) => ({
          x: c.x, y: c.y, l: c.l, hazard: c.hazard, strategy: c.strategy, note: c.note !== "", battle_log: c.battle_log !== "",
          favorite: c.favorite, label: c.favorite_label,
        })).filter((c) => c.hazard || c.strategy || c.note || c.battle_log || c.favorite)));
      }
      if (url.includes("/api/rooms?") && url.includes(`zone=${ZONE}`)) return Promise.resolve(jsonRes(wellGone ? [glade(), shop()] : [glade(), well(), shop()]));
      if (url.includes("/api/rooms?") && url.includes(`zone=${OTHER}`)) return Promise.resolve(jsonRes([mill()]));
      if (url.startsWith("/api/sessions/7/map-cell-knowledge?")) {
        const [zone, x, y, l] = [q.get("zone")!, Number(q.get("x")), Number(q.get("y")), Number(q.get("l"))];
        return Promise.resolve(jsonRes(cellJSON(cells.get(key(zone, x, y, l)) ?? blank(zone, x, y, l))));
      }
      if (url === "/api/sessions/7/map-cell-knowledge" && method === "PATCH") {
        const b = body!;
        if (b.map_set_id !== undefined && b.map_set_id !== serverSet) {
          return Promise.resolve({ ok: false, status: 409, json: async () => ({}), text: async () => `the session's active map set changed (now ${serverSet}, this edit was for ${String(b.map_set_id)}); nothing was saved\n` } as unknown as Response);
        }
        const { zone, x, y, l, map_set_id: _set, ...fields } = b as { zone: string; x: number; y: number; l: number; map_set_id?: number } & Partial<Cell>;
        for (const [f, v] of Object.entries(fields)) if (typeof v === "string" && [...v].length > 2048) return Promise.resolve(jsonRes({ error: `${f} is longer than 2048 characters` }, 400));
        setCell(zone, x, y, l, fields);
        return Promise.resolve(jsonRes(cellJSON(cells.get(key(zone, x, y, l))!)));
      }
      if (url === "/api/sessions/7/map-bookmark" && method === "POST") {
        const b = body as { zone: string; x: number; y: number; l: number; favorite: boolean; label?: string; map_set_id?: number };
        if (b.map_set_id !== undefined && b.map_set_id !== serverSet) return Promise.resolve(jsonRes({ error: "set changed" }, 409));
        setCell(b.zone, b.x, b.y, b.l, b.favorite ? { favorite: true, ...(b.label !== undefined ? { favorite_label: b.label } : {}) } : { favorite: false, favorite_label: "" });
        return Promise.resolve(jsonRes(cellJSON(cells.get(key(b.zone, b.x, b.y, b.l))!)));
      }
      if (url === "/api/sessions/7/map-bookmarks") {
        return Promise.resolve(jsonRes({ ok: true, map_set_id: 1, bookmarks: [...cells.values()].filter((c) => c.favorite).map((c) => {
          const name = ROOM_NAMES[key(c.zone, c.x, c.y, c.l)] ?? "";
          return { zone: c.zone, x: c.x, y: c.y, l: c.l, name: c.favorite_label || name, label: c.favorite_label, order: 0, room_name: name, room_exists: name !== "", hazard: c.hazard, strategy: c.strategy, dt: false };
        }) }));
      }
      if (url === "/api/sessions/7/map-path") return Promise.resolve(jsonRes(pathReply));
      if (url === "/api/sessions/7/map-walk") return Promise.resolve(jsonRes(walkReply));
      if (url === "/api/sessions/7/map-walk/resume") return Promise.resolve(jsonRes({ ...walkReply, state: "running" }));
      throw new Error(`unexpected fetch ${method} ${url}`);
    });
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => paneSet });
    document.body.appendChild(pane.root);
  });

  afterEach(() => {
    pane.dispose();
    pane.root.remove();
    vi.restoreAllMocks();
  });

  type Internals = {
    currentZone: string;
    showZone(zone: string, opts: { resetView?: boolean }, generation: number): Promise<unknown>;
    nextLoadGeneration(): number;
    renderer: MapRenderer & { onEmptyCellClick?: (cell: { x: number; y: number; l: number }, x: number, y: number) => void; onRoomHover?: (room: SlimRoom | null, x: number, y: number) => void };
    openCellMenu(cell: { z: string; x: number; y: number; l: number }, room: SlimRoom | null, x: number, y: number): void;
  };
  const internals = () => pane as unknown as Internals;
  const menuItem = (label: string) => [...pane.root.querySelectorAll<HTMLButtonElement>(".map-cell-menu__item")].find((b) => b.textContent === label);
  const menuLabels = () => [...pane.root.querySelectorAll<HTMLElement>(".map-cell-menu__item, .map-cell-menu summary")].map((b) => b.textContent);
  const dialog = () => pane.root.querySelector<HTMLElement>(".map-knowledge-dialog");
  const field = (name: string) => dialog()!.querySelector<HTMLInputElement | HTMLTextAreaElement>(`.map-knowledge-notes [name="${name}"]`)!;
  const type = (name: string, value: string) => { const f = field(name); f.value = value; f.dispatchEvent(new Event("input", { bubbles: true })); };
  const saveButton = () => dialog()!.querySelector<HTMLButtonElement>(".map-knowledge-notes__save")!;
  const patches = () => requests.filter((r) => r.method === "PATCH");

  async function ready(): Promise<void> {
    await vi.waitFor(() => expect(internals().currentZone).toBe(ZONE));
    await pane.onRoomPosition(pos());
  }

  async function openKnowledge(room: SlimRoom): Promise<void> {
    internals().openCellMenu({ z: room.z, x: room.x, y: room.y, l: room.l }, room, 30, 30);
    menuItem("Knowledge…")!.click();
    await vi.waitFor(() => expect(field("hazard").disabled).toBe(false));
  }

  it("opens «Knowledge» on the notes tab, saves only the changed fields, stays open, and clears a field with an empty save", async () => {
    setCell(ZONE, 0, 1, 0, { note: "старая заметка", author: "agent" });
    await ready();
    await openKnowledge(well());
    const tabs = [...dialog()!.querySelectorAll('[role="tab"]')].map((t) => [t.textContent, t.getAttribute("aria-selected")]);
    expect(tabs).toEqual([["Notes", "true"], ["Inhabitants", "false"]]);
    expect(field("note").value).toBe("старая заметка");
    expect(dialog()!.textContent).toContain("by agent");
    expect(saveButton().disabled).toBe(true);

    type("hazard", "слизни-тестировщики");
    type("strategy", "перейти колодец бегом");
    expect(saveButton().disabled).toBe(false);
    expect(dialog()!.querySelectorAll(".map-knowledge-notes__label.is-dirty")).toHaveLength(2);
    saveButton().click();
    await vi.waitFor(() => expect(dialog()!.textContent).toContain("Saved."));
    // Only the changed fields go, with the set they were typed for. The
    // agent's note stays unedited, so the cell keeps the agent as its author.
    expect(patches()).toEqual([{ method: "PATCH", url: "/api/sessions/7/map-cell-knowledge", body: {
      zone: ZONE, x: 0, y: 1, l: 0, map_set_id: 1, hazard: "слизни-тестировщики", strategy: "перейти колодец бегом",
    } }]);
    expect(dialog()).not.toBeNull();
    expect(saveButton().disabled).toBe(true);
    // The map marks the cell at once.
    expect(internals().renderer.knowledgeMark({ x: 0, y: 1, l: 0 })).toMatchObject({ hazard: true });

    // Ctrl+Enter saves an emptied field as "" (cleared).
    type("note", "");
    field("note").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true }));
    await vi.waitFor(() => expect(patches()).toHaveLength(2));
    expect(patches()[1]!.body).toEqual({ zone: ZONE, x: 0, y: 1, l: 0, map_set_id: 1, note: "" });
    expect(cells.get(key(ZONE, 0, 1, 0))?.note).toBe("");
  });

  it("asks before closing over unsaved notes: keep editing, discard, or save and close", async () => {
    await ready();
    await openKnowledge(shop());
    type("note", "продают стеклянные пуговицы по три штуки");
    const guard = () => dialog()?.querySelector<HTMLElement>(".map-knowledge-notes__guard");

    // Esc and a click outside do not lose the text.
    dialog()!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    expect(dialog()).not.toBeNull();
    expect(guard()!.hidden).toBe(false);
    expect(guard()!.textContent).toContain("The notes have unsaved changes.");
    guard()!.querySelector<HTMLButtonElement>(".map-knowledge-notes__keep")!.click();
    expect(guard()!.hidden).toBe(true);
    const backdrop = pane.root.querySelector<HTMLElement>(".map-knowledge-dialog-backdrop")!;
    backdrop.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
    expect(dialog()).not.toBeNull();
    expect(guard()!.hidden).toBe(false);

    guard()!.querySelector<HTMLButtonElement>(".map-knowledge-notes__save-close")!.click();
    await vi.waitFor(() => expect(dialog()).toBeNull());
    expect(patches().at(-1)!.body).toEqual({ zone: ZONE, x: 0, y: 2, l: 0, map_set_id: 1, note: "продают стеклянные пуговицы по три штуки" });

    // Discard closes without a write.
    await openKnowledge(shop());
    type("note", "черновик");
    dialog()!.querySelector<HTMLButtonElement>(".map-knowledge-notes__close")!.click();
    guard()!.querySelector<HTMLButtonElement>(".map-knowledge-notes__discard")!.click();
    expect(dialog()).toBeNull();
    expect(patches()).toHaveLength(1);
    expect(cells.get(key(ZONE, 0, 2, 0))?.note).toBe("продают стеклянные пуговицы по три штуки");
  });

  it("shows a refused save and keeps the text", async () => {
    await ready();
    await openKnowledge(shop());
    // The field caps typing; a pasted overlong text still meets the server's 400.
    field("note").maxLength = 5000;
    type("note", "я".repeat(2049));
    saveButton().click();
    await vi.waitFor(() => expect(dialog()!.querySelector(".map-knowledge-notes__message")?.textContent).toContain("note is longer than 2048 characters"));
    expect(field("note").value).toHaveLength(2049);
    expect(saveButton().disabled).toBe(false);
  });

  it("takes a live change from another tab into untouched fields and keeps the player's edits", async () => {
    setCell(ZONE, 0, 1, 0, { hazard: "слизни", strategy: "бегом" });
    await ready();
    await openKnowledge(well());
    type("strategy", "бегом, но тихо");
    // Another tab (or the agent) writes both fields; annotations_changed arrives.
    setCell(ZONE, 0, 1, 0, { hazard: "слизни-тестировщики", strategy: "обойти по краю", author: "agent" });
    pane.onAnnotationsChanged(1, ZONE, { x: 0, y: 1, l: 0 });
    await vi.waitFor(() => expect(field("hazard").value).toBe("слизни-тестировщики"));
    expect(field("strategy").value).toBe("бегом, но тихо");
    expect(dialog()!.textContent).toContain("Changed elsewhere while you were editing: Strategy: what to do in this room.");
    // Another cell's change leaves the dialog alone.
    const gets = () => requests.filter((r) => r.url.startsWith("/api/sessions/7/map-cell-knowledge?")).length;
    const before = gets();
    pane.onAnnotationsChanged(1, ZONE, { x: 0, y: 2, l: 0 });
    await Promise.resolve();
    expect(gets()).toBe(before);
    // The map's tip follows the new hazard.
    await vi.waitFor(() => expect(internals().renderer.knowledgeMark({ x: 0, y: 1, l: 0 })).toBeTruthy());
    internals().renderer.onRoomHover?.(well(), 10, 10);
    const tip = pane.root.querySelector(".map-pane__tip")!;
    expect(tip.querySelector(".map-tip__hazard")?.textContent).toBe("⚠ Hazard: слизни-тестировщики");
    expect(tip.querySelector(".map-tip__strategy")?.textContent).toBe("Strategy: обойти по краю");
  });

  it("keeps knowledge on an empty coordinate: notes tab only, and the cell keeps its menu", async () => {
    await ready();
    const north = { x: -1, y: 0, l: 0 };
    internals().renderer.onEmptyCellClick?.(north, 40, 40);
    menuItem("Knowledge…")!.click();
    await vi.waitFor(() => expect(field("hazard").disabled).toBe(false));
    expect([...dialog()!.querySelectorAll('[role="tab"]')].map((t) => t.textContent)).toEqual(["Notes"]);
    expect(dialog()!.textContent).toContain("Cell · Лощина проб (-1,0,0)");
    expect(dialog()!.textContent).toContain("No room is recorded at this cell");
    type("hazard", "обрыв без перил");
    saveButton().click();
    await vi.waitFor(() => expect(dialog()!.textContent).toContain("Saved."));
    expect(patches()).toHaveLength(1);
    dialog()!.querySelector<HTMLButtonElement>(".map-knowledge-notes__close")!.click();
    expect(dialog()).toBeNull();

    // Far from the player now: the cell still opens a menu, because it has knowledge.
    await pane.onRoomPosition(pos({ y: 2 }));
    internals().renderer.onEmptyCellClick?.(north, 40, 40);
    expect(menuItem("Knowledge…")).toBeTruthy();
  });

  it("draws markers for hazard, other knowledge and bookmarks, and none for an empty zone", async () => {
    setCell(ZONE, 0, 1, 0, { hazard: "слизни" });
    setCell(ZONE, 0, 2, 0, { note: "пуговицы", favorite: true });
    setCell(ZONE, -1, 0, 0, { battle_log: "две тени" });
    await ready();
    await vi.waitFor(() => expect(internals().renderer.knowledgeMark({ x: 0, y: 2, l: 0 })).toBeTruthy());
    const r = internals().renderer;
    expect(r.knowledgeMark({ x: 0, y: 1, l: 0 })).toEqual({ x: 0, y: 1, l: 0, hazard: true, info: false, favorite: false });
    expect(r.knowledgeMark({ x: 0, y: 2, l: 0 })).toEqual({ x: 0, y: 2, l: 0, hazard: false, info: true, favorite: true });
    expect(r.knowledgeMark({ x: -1, y: 0, l: 0 })).toEqual({ x: -1, y: 0, l: 0, hazard: false, info: true, favorite: false });
    expect(r.knowledgeMark({ x: 0, y: 0, l: 0 })).toBeUndefined();
  });

  it("adds, renames and removes a bookmark from the cell menu's star", async () => {
    await ready();
    internals().openCellMenu({ z: ZONE, x: 0, y: 2, l: 0 }, shop(), 30, 30);
    menuItem("☆ Add bookmark")!.click();
    await vi.waitFor(() => expect(pane.root.querySelector(".map-pane__status-text")?.textContent).toBe('Bookmark added: "Лавка стеклянных пуговиц"'));
    expect(requests.find((r) => r.url.endsWith("/map-bookmark"))?.body).toEqual({ zone: ZONE, x: 0, y: 2, l: 0, favorite: true, map_set_id: 1 });
    expect(internals().renderer.knowledgeMark({ x: 0, y: 2, l: 0 })?.favorite).toBe(true);

    internals().openCellMenu({ z: ZONE, x: 0, y: 2, l: 0 }, shop(), 30, 30);
    expect(menuLabels()).toContain("★ Bookmark: Лавка стеклянных пуговиц");
    expect(menuItem("☆ Add bookmark")).toBeUndefined();
    const label = pane.root.querySelector<HTMLInputElement>(".map-cell-menu__bookmark-label")!;
    expect(label.placeholder).toBe("Лавка стеклянных пуговиц");
    label.value = "  Пуговицы  ";
    menuItem("Save name")!.click();
    await vi.waitFor(() => expect(pane.root.querySelector(".map-pane__status-text")?.textContent).toBe('Bookmark renamed: "Пуговицы"'));
    expect(cells.get(key(ZONE, 0, 2, 0))?.favorite_label).toBe("Пуговицы");

    internals().openCellMenu({ z: ZONE, x: 0, y: 2, l: 0 }, shop(), 30, 30);
    expect(menuLabels()).toContain("★ Bookmark: Пуговицы");
    menuItem("Remove bookmark")!.click();
    await vi.waitFor(() => expect(cells.get(key(ZONE, 0, 2, 0))?.favorite).toBe(false));
    expect(requests.filter((r) => r.url.endsWith("/map-bookmark")).at(-1)?.body).toEqual({ zone: ZONE, x: 0, y: 2, l: 0, favorite: false, map_set_id: 1 });
  });

  it("lists bookmarks with a search; a pick shows the room and its route card and sends nothing", async () => {
    setCell(ZONE, 0, 2, 0, { favorite: true, favorite_label: "Пуговицы", hazard: "" });
    setCell(OTHER, 3, 3, 2, { favorite: true });
    await ready();
    const star = pane.root.querySelector<HTMLButtonElement>(".map-pane__bookmarks")!;
    expect(star.getAttribute("aria-label")).toBe("Bookmarks");
    star.click();
    const popover = () => pane.root.querySelector<HTMLElement>(".map-pane__bookmarks-popover");
    await vi.waitFor(() => expect(popover()?.querySelectorAll(".map-bookmarks__item")).toHaveLength(2));
    const rows = () => [...popover()!.querySelectorAll(".map-bookmarks__item")].map((b) => b.textContent);
    expect(rows()).toEqual(["ПуговицыЛощина проб · floor 0", "Чердак мельницыПосёлок-образец · floor 2"]);
    const search = popover()!.querySelector<HTMLInputElement>(".map-bookmarks__search")!;
    search.value = "посёлок 2";
    search.dispatchEvent(new Event("input"));
    expect(rows()).toEqual(["Чердак мельницыПосёлок-образец · floor 2"]);
    search.value = "нигде";
    search.dispatchEvent(new Event("input"));
    expect(popover()!.textContent).toContain('No bookmark matches "нигде".');
    search.value = "чердак";
    search.dispatchEvent(new Event("input"));

    pathReply = {
      reachable: true, steps: [{ step: 1, zone: ZONE }, { step: 2, zone: OTHER, portal: true }], zones: [ZONE, OTHER], portals: 1,
      warnings: [{ step: 2, zone: OTHER, x: 3, y: 3, l: 2, hint: "Чердак мельницы", hazard: "", strategy: "поздороваться с мельником" }],
    };
    popover()!.querySelector<HTMLButtonElement>(".map-bookmarks__item")!.click();
    await vi.waitFor(() => expect(internals().currentZone).toBe(OTHER));
    expect(popover()).toBeNull();
    expect(internals().renderer.level).toBe(2);
    const card = () => pane.root.querySelector<HTMLElement>(".map-route-card");
    await vi.waitFor(() => expect(card()?.textContent).toContain("2 steps"));
    expect(card()!.textContent).toContain('Route to "Чердак мельницы"');
    expect(card()!.textContent).toContain("Zones: Лощина проб → Посёлок-образец");
    expect(card()!.textContent).toContain("1 portal");
    expect(card()!.textContent).toContain("Strategy: поздороваться с мельником");
    expect(requests.find((r) => r.url === "/api/sessions/7/map-path")?.body).toEqual({ to: { zone: OTHER, x: 3, y: 3, l: 2 } });
    // Nothing went to the game.
    expect(requests.some((r) => r.url.includes("/map-walk"))).toBe(false);
  });

  it("starts the walk from the route card with the stop-before-hazard flag, and refuses a blocked one", async () => {
    await ready();
    pathReply = {
      reachable: true, steps: [{ step: 1, zone: ZONE }, { step: 2, zone: ZONE }], zones: [ZONE], portals: 0,
      warnings: [{ step: 1, zone: ZONE, x: 0, y: 1, l: 0, hint: "Колодец с синей крышкой", hazard: "слизни-тестировщики", strategy: "перейти колодец бегом" }],
    };
    internals().openCellMenu({ z: ZONE, x: 0, y: 2, l: 0 }, shop(), 30, 30);
    menuItem("Route card…")!.click();
    const card = () => pane.root.querySelector<HTMLElement>(".map-route-card");
    await vi.waitFor(() => expect(card()?.querySelector(".map-route-card__warning--hazard")?.textContent).toContain("Step 1"));
    expect(card()!.querySelector<HTMLInputElement>(".map-route-card__stop-box")!.checked).toBe(true);
    card()!.querySelector<HTMLButtonElement>(".map-route-card__go")!.click();
    await vi.waitFor(() => expect(card()).toBeNull());
    expect(requests.find((r) => r.url === "/api/sessions/7/map-walk")?.body).toEqual({
      to: { zone: ZONE, x: 0, y: 2, l: 0 }, stop_before_hazard: true,
    });
    expect(pane.root.querySelector(".map-pane__walk-stop")?.hasAttribute("hidden")).toBe(false);

    // A death-trap target: «Go» is disabled and says why.
    pathReply = { reachable: false, dt: true, reason: "target is a death trap" };
    internals().openCellMenu({ z: ZONE, x: 0, y: 1, l: 0 }, well(), 30, 30);
    menuItem("Route card…")!.click();
    await vi.waitFor(() => expect(card()?.querySelector(".map-route-card__reason")?.textContent).toBe("target is a death trap"));
    expect(card()!.querySelector<HTMLButtonElement>(".map-route-card__go")!.disabled).toBe(true);
  });

  it("refreshes an open route card and bookmark list on annotations_changed", async () => {
    await ready();
    pathReply = { reachable: true, steps: [{ step: 1, zone: ZONE }], zones: [ZONE], portals: 0, warnings: [] };
    internals().openCellMenu({ z: ZONE, x: 0, y: 1, l: 0 }, well(), 30, 30);
    menuItem("Route card…")!.click();
    const card = () => pane.root.querySelector<HTMLElement>(".map-route-card");
    await vi.waitFor(() => expect(card()?.textContent).toContain("No hazard or strategy is recorded on the route."));
    pane.root.querySelector<HTMLButtonElement>(".map-pane__bookmarks")!.click();
    const popover = () => pane.root.querySelector<HTMLElement>(".map-pane__bookmarks-popover");
    await vi.waitFor(() => expect(popover()?.textContent).toContain("No bookmarks yet."));

    // The agent writes a hazard and a bookmark through MCP.
    setCell(ZONE, 0, 1, 0, { hazard: "слизни-тестировщики", favorite: true });
    pathReply = { ...pathReply, warnings: [{ step: 1, zone: ZONE, x: 0, y: 1, l: 0, hint: "Колодец с синей крышкой", hazard: "слизни-тестировщики", strategy: "" }] };
    pane.onAnnotationsChanged(1, ZONE, { x: 0, y: 1, l: 0 });
    await vi.waitFor(() => expect(card()?.textContent).toContain("⚠ слизни-тестировщики"));
    await vi.waitFor(() => expect(popover()?.querySelectorAll(".map-bookmarks__item")).toHaveLength(1));
    await vi.waitFor(() => expect(internals().renderer.knowledgeMark({ x: 0, y: 1, l: 0 })?.hazard).toBe(true));
  });

  it("shows what is ahead when the walk pauses before a hazard, and continues through it", async () => {
    await ready();
    const box = () => pane.root.querySelector<HTMLElement>(".map-pane__walk-ahead")!;
    expect(box().hidden).toBe(true);
    pane.onMapWalk({ active: true, epoch: 1, job_id: 3, current: 0, total: 2, state: "running", stop_before_hazard: true });
    expect(box().hidden).toBe(true);
    pane.onMapWalk({
      active: true, epoch: 1, job_id: 3, current: 1, total: 2, state: "paused", can_resume: true, revision: 2, stop_before_hazard: true,
      reason: "paused before a hazard: Колодец с синей крышкой {Лощина проб 0,1,0}",
      ahead: { zone: ZONE, x: 0, y: 1, l: 0, hint: "Колодец с синей крышкой", hazard: "слизни-тестировщики", strategy: "перейти колодец бегом", step: 2 },
    });
    expect(box().hidden).toBe(false);
    expect(box().textContent).toContain("Paused before a hazard — step 2 of 2");
    expect(box().textContent).toContain("Колодец с синей крышкой · Лощина проб (0,1,0)");
    expect(box().textContent).toContain("⚠ слизни-тестировщики");
    expect(box().textContent).toContain("Strategy: перейти колодец бегом");
    walkReply = { active: true, epoch: 1, job_id: 3, current: 1, total: 2, state: "running", revision: 3 };
    box().querySelector<HTMLButtonElement>(".map-pane__walk-ahead-resume")!.click();
    await vi.waitFor(() => expect(requests.some((r) => r.url === "/api/sessions/7/map-walk/resume")).toBe(true));
    await vi.waitFor(() => expect(box().hidden).toBe(true));
  });

  it("relabels the new controls on a language switch", async () => {
    await ready();
    pane.setLocale("ru");
    const star = pane.root.querySelector<HTMLButtonElement>(".map-pane__bookmarks")!;
    expect(star.title).toBe("Закладки");
    internals().openCellMenu({ z: ZONE, x: 0, y: 2, l: 0 }, shop(), 30, 30);
    expect(menuItem("☆ В закладки")).toBeTruthy();
    expect(menuItem("Карточка маршрута…")).toBeTruthy();
    menuItem("Знания…")!.click();
    await vi.waitFor(() => expect(field("hazard").disabled).toBe(false));
    expect([...dialog()!.querySelectorAll('[role="tab"]')].map((t) => t.textContent)).toEqual(["Заметки", "Обитатели"]);
    expect(dialog()!.textContent).toContain("Стратегия: что делать в этой комнате");
    type("note", "черновик");
    pane.setLocale("en");
    // The open dialog relabels in place and keeps the unsaved text.
    expect(field("note").value).toBe("черновик");
    expect(dialog()!.textContent).toContain("Strategy: what to do in this room");
  });
  // An agent wrote a multi-line hazard (CR LF, as some clients send it) and a
  // strategy; the player opens the cell and edits only the note. Nothing the
  // player did not touch may look edited or be sent back — not the hazard's
  // line breaks, not the agent's authorship.
  it("never sends untouched agent text: a multi-line hazard and strategy stay, only the note goes", async () => {
    setCell(ZONE, 0, 1, 0, {
      hazard: "слизни-тестировщики\r\nна дне колодца", strategy: "перейти бегом\nне пить воду", author: "агент-проб",
    });
    await ready();
    await openKnowledge(well());
    expect(field("hazard").tagName).toBe("TEXTAREA");
    expect(field("hazard").value).toBe("слизни-тестировщики\nна дне колодца");
    expect((field("hazard") as HTMLTextAreaElement).rows).toBe(2);
    expect(field("strategy").value).toBe("перейти бегом\nне пить воду");
    expect(dialog()!.querySelectorAll(".map-knowledge-notes__label.is-dirty")).toHaveLength(0);
    expect(saveButton().disabled).toBe(true);
    // Enter in the hazard is a line break, never a save.
    field("hazard").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    expect(patches()).toHaveLength(0);

    type("note", "в колодце лежит ведро");
    field("note").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true }));
    await vi.waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]!.body).toEqual({ zone: ZONE, x: 0, y: 1, l: 0, map_set_id: 1, note: "в колодце лежит ведро" });
    expect(cells.get(key(ZONE, 0, 1, 0))).toMatchObject({ author: "агент-проб", hazard: "слизни-тестировщики\r\nна дне колодца" });
    // A live refetch of the same text (still CR LF) leaves the form clean.
    pane.onAnnotationsChanged(1, ZONE, { x: 0, y: 1, l: 0 });
    await vi.waitFor(() => expect(requests.filter((r) => r.url.startsWith("/api/sessions/7/map-cell-knowledge?")).length).toBeGreaterThan(1));
    expect(dialog()!.querySelectorAll(".map-knowledge-notes__label.is-dirty")).toHaveLength(0);
  });

  // The hazard is one row for one line and grows with its text — on opening,
  // on a live change from the agent and while typing — up to four rows.
  it("sizes the hazard to its lines on open, on a live change and while typing", async () => {
    setCell(ZONE, 0, 1, 0, { hazard: "слизни\r\nна дне", author: "агент-проб" });
    await ready();
    await openKnowledge(well());
    const hazard = () => field("hazard") as HTMLTextAreaElement;
    expect(hazard().rows).toBe(2);
    setCell(ZONE, 0, 1, 0, { hazard: "слизни\nна дне\nи на стенах" });
    pane.onAnnotationsChanged(1, ZONE, { x: 0, y: 1, l: 0 });
    await vi.waitFor(() => expect(hazard().value).toBe("слизни\nна дне\nи на стенах"));
    expect(hazard().rows).toBe(3);
    type("hazard", "1\n2\n3\n4\n5\n6");
    expect(hazard().rows).toBe(4);
    type("hazard", "одна строка");
    expect(hazard().rows).toBe(1);
  });

  // The author names who wrote the cell's text: it becomes the player's only
  // when the save rewrites all of it.
  it("clears the author only when the save rewrites every field that has text", async () => {
    setCell(ZONE, 0, 1, 0, { hazard: "сквозняк", strategy: "держаться стены", author: "агент-проб" });
    await ready();
    await openKnowledge(well());
    type("hazard", "сильный сквозняк");
    saveButton().click();
    await vi.waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]!.body).not.toHaveProperty("author");
    await vi.waitFor(() => expect(saveButton().disabled).toBe(true));
    type("hazard", "");
    type("strategy", "идти по левой стене");
    saveButton().click();
    await vi.waitFor(() => expect(patches()).toHaveLength(2));
    expect(patches()[1]!.body).toEqual({ zone: ZONE, x: 0, y: 1, l: 0, map_set_id: 1, hazard: "", strategy: "идти по левой стене", author: "" });
  });

  // An agent annotating a zone sends one annotations_changed per cell. The
  // pane refetches once after the burst, not once per event.
  it("refetches once after a burst of 40 annotations_changed", async () => {
    await ready();
    pathReply = { reachable: true, steps: [{ step: 1, zone: ZONE }], zones: [ZONE], portals: 0, warnings: [] };
    internals().openCellMenu({ z: ZONE, x: 0, y: 2, l: 0 }, shop(), 30, 30);
    menuItem("Route card…")!.click();
    await vi.waitFor(() => expect(pane.root.querySelector(".map-route-card")?.textContent).toContain("No hazard or strategy"));
    pane.root.querySelector<HTMLButtonElement>(".map-pane__bookmarks")!.click();
    await vi.waitFor(() => expect(pane.root.querySelector(".map-pane__bookmarks-popover")?.textContent).toContain("No bookmarks yet."));
    await openKnowledge(well());
    expect(pane.root.querySelector(".map-route-card")).not.toBeNull();
    expect(pane.root.querySelector(".map-pane__bookmarks-popover")).not.toBeNull();
    const before = requests.length;
    const fetched = (part: string) => requests.slice(before).filter((r) => r.url.includes(part)).length;
    for (let i = 0; i < 40; i++) {
      const zone = i % 4 === 3 ? OTHER : ZONE;
      pane.onAnnotationsChanged(1, zone, { x: i % 3 === 0 ? 0 : 5 + i, y: 1, l: 0 });
    }
    expect(requests.length).toBe(before);
    await new Promise((r) => setTimeout(r, MapPaneController.ANNOTATIONS_DEBOUNCE_MS + 150));
    expect(fetched(`/knowledge?zone=${ZONE}`)).toBe(1);
    expect(fetched(`/knowledge?zone=${OTHER}`)).toBe(0);
    expect(fetched("/death-traps")).toBe(1);
    expect(fetched("/map-bookmarks")).toBe(1);
    expect(fetched("/map-path")).toBe(1);
    expect(fetched("/map-cell-knowledge?")).toBe(1);
  });

  it("shows the knowledge tip on an empty coordinate", async () => {
    setCell(ZONE, -1, 0, 0, { hazard: "провал под мхом", note: "x" });
    await ready();
    await vi.waitFor(() => expect(internals().renderer.knowledgeMark({ x: -1, y: 0, l: 0 })).toBeTruthy());
    const r = internals().renderer as MapRenderer & { onKnowledgeCellHover?: (cell: { x: number; y: number; l: number }, x: number, y: number) => void };
    r.onKnowledgeCellHover!({ x: -1, y: 0, l: 0 }, 40, 40);
    const tip = pane.root.querySelector<HTMLElement>(".map-pane__tip")!;
    expect(tip.style.opacity).toBe("1");
    expect(tip.textContent).toContain("No room · (-1,0,0)");
    expect(tip.textContent).toContain("⚠ Hazard: провал под мхом");
    expect(tip.textContent).toContain("📝 note");
  });

  it("keeps unsaved notes over a zone switch", async () => {
    await ready();
    await openKnowledge(well());
    type("note", "черновик про колодец");
    await internals().showZone(OTHER, { resetView: true }, internals().nextLoadGeneration());
    expect(internals().currentZone).toBe(OTHER);
    expect(dialog()).not.toBeNull();
    expect(field("note").value).toBe("черновик про колодец");
    saveButton().click();
    await vi.waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]!.body).toMatchObject({ zone: ZONE, x: 0, y: 1, l: 0, note: "черновик про колодец" });
  });

  it("keeps unsaved notes, as notes only, when the room is deleted", async () => {
    await ready();
    await openKnowledge(well());
    type("note", "черновик про колодец");
    wellGone = true;
    await pane.refreshRooms();
    expect(dialog()).not.toBeNull();
    expect([...dialog()!.querySelectorAll('[role="tab"]')].map((t) => t.textContent)).toEqual(["Notes"]);
    expect(field("note").value).toBe("черновик про колодец");
    expect(saveButton().disabled).toBe(false);
  });

  // The session switches to an unrelated set while the notes are unsaved: the
  // text stays on screen and is never saved into the new set.
  it("keeps unsaved notes over a map-set switch and refuses to save them there", async () => {
    await ready();
    await openKnowledge(well());
    type("note", "черновик для первого набора");
    serverSet = 2;
    paneSet = 2;
    mapSets = [{ id: 1, forked_from_id: null }, { id: 2, forked_from_id: null }];
    await pane.reload();
    await vi.waitFor(() => expect(dialog()?.textContent).toContain("The active map set changed"));
    expect(field("note").value).toBe("черновик для первого набора");
    expect(saveButton().disabled).toBe(true);
    expect([...dialog()!.querySelectorAll('[role="tab"]')].map((t) => t.textContent)).toEqual(["Notes"]);
    field("note").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true }));
    await new Promise((r) => setTimeout(r, 20));
    expect(patches()).toHaveLength(0);
    // Without unsaved text a switch simply closes the dialog.
    dialog()!.querySelector<HTMLButtonElement>(".map-knowledge-notes__close")!.click();
    dialog()!.querySelector<HTMLButtonElement>(".map-knowledge-notes__discard")!.click();
    expect(dialog()).toBeNull();
  });

  // A copy-on-write fork of the set (the first topology write on a frozen
  // set) is the same map under a new id: the notes follow it and save there.
  it("rebinds unsaved notes to a copy-on-write fork of the set", async () => {
    await ready();
    await openKnowledge(well());
    type("note", "черновик до копии");
    serverSet = 2;
    paneSet = 2;
    mapSets = [{ id: 1, forked_from_id: null }, { id: 2, forked_from_id: 1 }];
    await pane.reload();
    await vi.waitFor(() => expect(requests.some((r) => r.url === "/api/map-sets")).toBe(true));
    await vi.waitFor(() => expect(saveButton().disabled).toBe(false));
    expect(dialog()!.textContent).not.toContain("The active map set changed");
    expect(field("note").value).toBe("черновик до копии");
    saveButton().click();
    await vi.waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]!.body).toMatchObject({ map_set_id: 2, note: "черновик до копии" });
    await vi.waitFor(() => expect(dialog()!.textContent).toContain("Saved."));
  });

  // The pane's own zone operation forks the shown set: a dialog bound to
  // that set follows the copy; text already held from an earlier set does not
  // become saveable because some later set was forked.
  it("rebinds on its own copy-on-write fork only a dialog bound to the forked set", async () => {
    const refreshAfterZoneOperation = (id: number) =>
      (pane as unknown as { refreshAfterZoneOperation(id: number, s: string, t: string, e: boolean): Promise<void> })
        .refreshAfterZoneOperation(id, ZONE, ZONE, false);
    await ready();
    await openKnowledge(well());
    type("note", "черновик для набора A");
    // A → C: a real switch, the text is held.
    serverSet = 3;
    paneSet = 3;
    mapSets = [{ id: 1, forked_from_id: null }, { id: 3, forked_from_id: null }];
    await pane.reload();
    await vi.waitFor(() => expect(dialog()?.textContent).toContain("The active map set changed"));
    // A zone operation forks C into D.
    serverSet = 4;
    paneSet = 4;
    mapSets = [...mapSets, { id: 4, forked_from_id: 3 }];
    await refreshAfterZoneOperation(4);
    await new Promise((r) => setTimeout(r, 20));
    expect(dialog()?.textContent).toContain("The active map set changed");
    expect(field("note").value).toBe("черновик для набора A");
    expect(saveButton().disabled).toBe(true);
    field("note").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true }));
    await new Promise((r) => setTimeout(r, 20));
    expect(patches()).toHaveLength(0);
  });

  it("follows its own copy-on-write fork with a dialog bound to the forked set", async () => {
    await ready();
    await openKnowledge(well());
    type("note", "черновик до правки зоны");
    serverSet = 2;
    mapSets = [{ id: 1, forked_from_id: null }, { id: 2, forked_from_id: 1 }];
    await (pane as unknown as { refreshAfterZoneOperation(id: number, s: string, t: string, e: boolean): Promise<void> })
      .refreshAfterZoneOperation(2, ZONE, ZONE, false);
    paneSet = 2;
    await vi.waitFor(() => expect(saveButton().disabled).toBe(false));
    saveButton().click();
    await vi.waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]!.body).toMatchObject({ map_set_id: 2, note: "черновик до правки зоны" });
  });

  // The server switched sets before the pane heard of it: the save names the
  // set it was typed for, the server refuses (409), and the text stays.
  it("shows a 409 for a save into a set that is no longer active, and keeps the text", async () => {
    await ready();
    await openKnowledge(well());
    type("note", "черновик");
    serverSet = 2;
    saveButton().click();
    await vi.waitFor(() => expect(dialog()!.textContent).toContain("Not saved:"));
    expect(dialog()!.textContent).toContain("nothing was saved");
    expect(field("note").value).toBe("черновик");
    expect(saveButton().disabled).toBe(true);
    expect(cells.get(key(ZONE, 0, 1, 0))?.note ?? "").toBe("");
  });

  // One pipe hop may cross several hazard cells: the box shows them all; an
  // agent's strategy names its author; the box is no live region itself and
  // the announcer speaks once per pause, not on every map_walk message.
  it("lists every hazard of the hop, says when they were cleared, and announces once per pause", async () => {
    await ready();
    const box = () => pane.root.querySelector<HTMLElement>(".map-pane__walk-ahead")!;
    const announce = () => pane.root.querySelector<HTMLElement>(".map-pane__walk-ahead-announce")!;
    expect(box().getAttribute("role")).not.toBe("alert");
    expect(announce().getAttribute("aria-live")).toBe("assertive");
    const paused: MapWalkState = {
      active: true, epoch: 1, job_id: 3, current: 1, total: 3, state: "paused", can_resume: true, revision: 2, stop_before_hazard: true,
      ahead: {
        zone: ZONE, x: 0, y: 1, l: 0, hint: "Колодец с синей крышкой", hazard: "слизни", strategy: "бегом", author: "агент-проб", step: 2,
        also: [{ zone: ZONE, x: 0, y: 2, l: 0, hint: "Лавка стеклянных пуговиц", hazard: "битое стекло" }],
      },
    };
    pane.onMapWalk(paused);
    expect(box().querySelectorAll(".map-pane__walk-ahead-cell")).toHaveLength(2);
    expect(box().textContent).toContain("Paused before 2 hazard cells of one move");
    expect(box().textContent).toContain("Strategy (агент-проб): бегом");
    expect(box().textContent).toContain("⚠ битое стекло");
    expect(announce().textContent).toContain("⚠ слизни");
    announce().textContent = "";
    pane.onMapWalk({ ...paused, revision: 3 });
    expect(announce().textContent).toBe("");

    // The hazards were cleared meanwhile: still paused, nothing ahead.
    pane.onMapWalk({ ...paused, revision: 4, ahead: undefined as never, reason_code: "mapper.walk.hazard_cleared", reason: "paused before a hazard that has since been cleared; continue the route" });
    expect(box().hidden).toBe(false);
    expect(box().textContent).toContain("The hazard ahead has since been cleared.");
    expect(box().querySelector<HTMLButtonElement>(".map-pane__walk-ahead-resume")!.disabled).toBe(false);
    expect(announce().textContent).toContain("cleared");
  });
});
