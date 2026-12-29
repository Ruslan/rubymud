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

  const key = (zone: string, x: number, y: number, l: number) => `${zone}:${x},${y},${l}`;
  const blank = (zone: string, x: number, y: number, l: number): Cell => ({
    zone, x, y, l, hazard: "", strategy: "", note: "", battle_log: "", author: "", favorite: false, favorite_label: "", updated_at: null,
  });
  const cellJSON = (c: Cell) => {
    const name = ROOM_NAMES[key(c.zone, c.x, c.y, c.l)] ?? "";
    const exists = !!(c.hazard || c.strategy || c.note || c.battle_log || c.favorite);
    return {
      ok: true, map_set_id: 1, ...c, exists, room_exists: name !== "", room_name: name,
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
    fetchMock.mockReset();
    fetchMock.mockImplementation((rawURL: string, init?: RequestInit) => {
      const url = decodeURIComponent(rawURL);
      const method = init?.method ?? "GET";
      const body = init?.body ? JSON.parse(String(init.body)) as Record<string, unknown> : undefined;
      requests.push({ method, url, ...(body ? { body } : {}) });
      const q = new URL(`http://x${url}`).searchParams;
      if (url.includes("map-live-room")) return Promise.resolve(jsonRes({ seen: false }));
      if (url.endsWith("/api/map-sets/1/zones")) return Promise.resolve(jsonRes([{ zone: ZONE, room_count: 3 }, { zone: OTHER, room_count: 1 }]));
      if (url.includes("/death-traps")) return Promise.resolve(jsonRes([]));
      if (url.includes("/api/map-sets/1/knowledge?")) {
        const zone = q.get("zone");
        return Promise.resolve(jsonRes([...cells.values()].filter((c) => c.zone === zone).map((c) => ({
          x: c.x, y: c.y, l: c.l, hazard: c.hazard, strategy: c.strategy, note: c.note !== "", battle_log: c.battle_log !== "",
          favorite: c.favorite, label: c.favorite_label,
        })).filter((c) => c.hazard || c.strategy || c.note || c.battle_log || c.favorite)));
      }
      if (url.includes("/api/rooms?") && url.includes(`zone=${ZONE}`)) return Promise.resolve(jsonRes([glade(), well(), shop()]));
      if (url.includes("/api/rooms?") && url.includes(`zone=${OTHER}`)) return Promise.resolve(jsonRes([mill()]));
      if (url.startsWith("/api/sessions/7/map-cell-knowledge?")) {
        const [zone, x, y, l] = [q.get("zone")!, Number(q.get("x")), Number(q.get("y")), Number(q.get("l"))];
        return Promise.resolve(jsonRes(cellJSON(cells.get(key(zone, x, y, l)) ?? blank(zone, x, y, l))));
      }
      if (url === "/api/sessions/7/map-cell-knowledge" && method === "PATCH") {
        const b = body!;
        const { zone, x, y, l, ...fields } = b as { zone: string; x: number; y: number; l: number } & Partial<Cell>;
        for (const [f, v] of Object.entries(fields)) if (typeof v === "string" && [...v].length > 2048) return Promise.resolve(jsonRes({ error: `${f} is longer than 2048 characters` }, 400));
        setCell(zone, x, y, l, fields);
        return Promise.resolve(jsonRes(cellJSON(cells.get(key(zone, x, y, l))!)));
      }
      if (url === "/api/sessions/7/map-bookmark" && method === "POST") {
        const b = body as { zone: string; x: number; y: number; l: number; favorite: boolean; label?: string };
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
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => 1 });
    document.body.appendChild(pane.root);
  });

  afterEach(() => {
    pane.dispose();
    pane.root.remove();
    vi.restoreAllMocks();
  });

  type Internals = {
    currentZone: string;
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
    // Only the changed fields go; the agent's authorship is dropped by the player's edit.
    expect(patches()).toEqual([{ method: "PATCH", url: "/api/sessions/7/map-cell-knowledge", body: {
      zone: ZONE, x: 0, y: 1, l: 0, hazard: "слизни-тестировщики", strategy: "перейти колодец бегом", author: "",
    } }]);
    expect(dialog()).not.toBeNull();
    expect(saveButton().disabled).toBe(true);
    // The map marks the cell at once.
    expect(internals().renderer.knowledgeMark({ x: 0, y: 1, l: 0 })).toMatchObject({ hazard: true });

    // Ctrl+Enter saves an emptied field as "" (cleared).
    type("note", "");
    field("note").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true }));
    await vi.waitFor(() => expect(patches()).toHaveLength(2));
    expect(patches()[1]!.body).toEqual({ zone: ZONE, x: 0, y: 1, l: 0, note: "" });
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
    expect(patches().at(-1)!.body).toEqual({ zone: ZONE, x: 0, y: 2, l: 0, note: "продают стеклянные пуговицы по три штуки" });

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
    expect(requests.find((r) => r.url.endsWith("/map-bookmark"))?.body).toEqual({ zone: ZONE, x: 0, y: 2, l: 0, favorite: true });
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
    expect(requests.filter((r) => r.url.endsWith("/map-bookmark")).at(-1)?.body).toEqual({ zone: ZONE, x: 0, y: 2, l: 0, favorite: false });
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
    await vi.waitFor(() => expect(popover()?.textContent).toContain("No bookmarks in this map set yet."));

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
    expect(box().textContent).toContain("Your strategy: перейти колодец бегом");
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
});
