import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fetchMock = vi.fn();
vi.mock("../dom", () => ({
  fetchWithToken: (url: string, init?: RequestInit) => fetchMock(url, init),
}));

import { isNeighbourOfPlayer, MapPaneController } from "./pane";
import { MapRenderer } from "./renderer";
import type { PlayerPosition, SlimRoom } from "./types";

// Death-trap marks and the one-step permission in the map pane. Invented
// geometry (N = x-1, E = y+1): the player stands on «Гранитный пятачок» at
// (0,0); «Тропа» is east at (0,1); north (-1,0) is an unknown cell.

function slim(over: Partial<SlimRoom> = {}): SlimRoom {
  return {
    z: "Пустошь", t: 1, h: "Гранитный пятачок", x: 0, y: 0, l: 0, e: ["N", "E"], d: [], ch: 0, se: [],
    p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0, m: [], mb: [], g: ["E"], gf: [], ...over,
  };
}

const path = () => slim({ h: "Тропа", y: 1, e: ["W"], g: ["W"] });

function pos(over: Partial<PlayerPosition> = {}): PlayerPosition {
  return { valid: true, zone: "Пустошь", x: 0, y: 0, l: 0, confidence: "green", pendingMoves: 0, eventDescribesCell: true, ...over };
}

function jsonRes(body: unknown): Response {
  return { ok: true, json: async () => body, text: async () => JSON.stringify(body) } as unknown as Response;
}

describe("isNeighbourOfPlayer", () => {
  it("is true only for the six grid neighbours of a valid position in the zone", () => {
    expect(isNeighbourOfPlayer(pos(), { z: "Пустошь", x: -1, y: 0, l: 0 })).toBe(true);
    expect(isNeighbourOfPlayer(pos(), { z: "Пустошь", x: 0, y: 0, l: 1 })).toBe(true);
    expect(isNeighbourOfPlayer(pos(), { z: "Пустошь", x: -1, y: 1, l: 0 })).toBe(false);
    expect(isNeighbourOfPlayer(pos(), { z: "Пустошь", x: 0, y: 0, l: 0 })).toBe(false);
    expect(isNeighbourOfPlayer(pos(), { z: "Иная", x: -1, y: 0, l: 0 })).toBe(false);
    expect(isNeighbourOfPlayer(pos({ valid: false }), { z: "Пустошь", x: -1, y: 0, l: 0 })).toBe(false);
    expect(isNeighbourOfPlayer(null, { z: "Пустошь", x: -1, y: 0, l: 0 })).toBe(false);
  });
});

describe("map pane death-trap marks", () => {
  let pane: MapPaneController;
  let marks: Array<{ x: number; y: number; l: number }>;
  let writes: Array<{ url: string; body: unknown }>;

  beforeEach(() => {
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
      () => new Proxy({}, { get: (t, p) => (p in t ? (t as never)[p] : () => {}) }) as unknown as CanvasRenderingContext2D,
    );
    marks = [];
    writes = [];
    fetchMock.mockReset();
    fetchMock.mockImplementation((url: string, init?: RequestInit) => {
      if (init?.method === "POST") {
        const body = JSON.parse(String(init.body));
        writes.push({ url, body });
        if (url.includes("map-cell-dt")) {
          marks = marks.filter((c) => !(c.x === body.x && c.y === body.y && c.l === body.l));
          if (body.dt) marks.push({ x: body.x, y: body.y, l: body.l });
          return Promise.resolve(jsonRes({ ok: true, dt: body.dt, map_set_id: 1, reason: body.dt ? "cell marked as a death trap" : "death-trap mark removed" }));
        }
        if (url.includes("map-dt-allow")) return Promise.resolve(jsonRes({ armed: body.armed }));
        if (url.includes("map-path")) {
          return Promise.resolve(jsonRes({ reachable: false, trap_only: true, reason: "no route: the only known way goes through a death trap", reason_code: "mapper.route_only_through_death_trap" }));
        }
        if (url.includes("map-walk")) {
          return Promise.resolve(jsonRes({ active: false, current: 0, total: 0, state: "stopped", reason: "target is a death trap", reason_code: "mapper.target_death_trap" }));
        }
      }
      if (url.includes("map-live-room")) return Promise.resolve(jsonRes({ seen: false }));
      if (url.includes("/death-traps")) return Promise.resolve(jsonRes(marks));
      if (url.includes("/zones")) return Promise.resolve(jsonRes([{ zone: "Пустошь", room_count: 2 }]));
      if (url.includes("zone=")) return Promise.resolve(jsonRes([slim(), path(), slim({ h: "Обрыв", x: 1, y: 0, s: true, e: [] })]));
      throw new Error(`unexpected fetch ${url}`);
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
    renderer: MapRenderer & { onEmptyCellClick?: (cell: { x: number; y: number; l: number }, x: number, y: number) => void };
    openCellMenu(cell: { z: string; x: number; y: number; l: number }, room: SlimRoom | null, x: number, y: number): void;
  };
  const internals = () => pane as unknown as Internals;
  const items = () => [...pane.root.querySelectorAll<HTMLButtonElement>(".map-cell-menu__item")].map((b) => b.textContent);
  const item = (label: string) => [...pane.root.querySelectorAll<HTMLButtonElement>(".map-cell-menu__item")].find((b) => b.textContent === label);
  const north = { x: -1, y: 0, l: 0 };

  async function ready(): Promise<void> {
    await vi.waitFor(() => expect(internals().currentZone).toBe("Пустошь"));
    await pane.onRoomPosition(pos());
  }

  it("marks the unknown neighbour from its own menu, draws it, and takes the mark back", async () => {
    await ready();
    internals().renderer.onEmptyCellClick?.(north, 40, 40);
    expect(pane.root.querySelector(".map-cell-menu")).not.toBeNull();
    // Nothing to record or route on an unmarked empty neighbour.
    expect(items()).toContain("Mark as death trap");
    expect(items()).not.toContain("Record room here");
    expect(items()).not.toContain("Start route");

    item("Mark as death trap")!.click();
    await vi.waitFor(() => expect(internals().renderer.isDeathTrapMarked(north)).toBe(true));
    expect(writes).toEqual([{ url: "/api/sessions/7/map-cell-dt", body: { zone: "Пустошь", x: -1, y: 0, l: 0, dt: true } }]);
    expect(pane.root.querySelector(".map-pane__status")?.textContent).toContain("cell marked as a death trap");

    // A marked cell keeps its menu: unmark, and the route actions (the server
    // refuses them and the pane says why).
    internals().renderer.onEmptyCellClick?.(north, 40, 40);
    expect(items()).toContain("Remove death-trap mark");
    expect(items()).not.toContain("Mark as death trap");
    item("Start route")!.click();
    await vi.waitFor(() => expect(pane.root.querySelector(".map-pane__status")?.textContent).toContain("target is a death trap"));

    internals().renderer.onEmptyCellClick?.(north, 40, 40);
    item("Remove death-trap mark")!.click();
    await vi.waitFor(() => expect(internals().renderer.isDeathTrapMarked(north)).toBe(false));
    expect(writes.filter((w) => w.url.includes("map-cell-dt")).at(-1)?.body).toEqual({ zone: "Пустошь", x: -1, y: 0, l: 0, dt: false });
  });

  it("shows a trap-only refusal of the path as it is, and inserts nothing", async () => {
    await ready();
    internals().openCellMenu({ z: "Пустошь", x: 0, y: 1, l: 0 }, path(), 20, 20);
    item("Insert route into chat")!.click();
    await vi.waitFor(() => expect(pane.root.querySelector(".map-pane__status-text")?.textContent).toBe("no route: the only known way goes through a death trap"));
  });

  it("opens no menu on an empty cell that is neither next to the player nor marked", async () => {
    await ready();
    internals().renderer.onEmptyCellClick?.({ x: -3, y: 4, l: 0 }, 40, 40);
    expect(pane.root.querySelector(".map-cell-menu")).toBeNull();
  });

  it("offers the mark on a room, the unmark on a marked room and nothing on a native death trap", async () => {
    marks = [{ x: 0, y: 1, l: 0 }];
    await ready();
    await vi.waitFor(() => expect(internals().renderer.isDeathTrapMarked({ x: 0, y: 1, l: 0 })).toBe(true));
    internals().openCellMenu({ z: "Пустошь", x: 0, y: 0, l: 0 }, slim(), 20, 20);
    expect(items()).toContain("Mark as death trap");
    internals().openCellMenu({ z: "Пустошь", x: 0, y: 1, l: 0 }, path(), 20, 20);
    expect(items()).toContain("Remove death-trap mark");
    const cliff = slim({ h: "Обрыв", x: 1, y: 0, s: true, e: [] });
    internals().openCellMenu({ z: "Пустошь", x: 1, y: 0, l: 0 }, cliff, 20, 20);
    expect(items()).not.toContain("Mark as death trap");
    expect(items()).not.toContain("Remove death-trap mark");
  });

  it("refetches the zone's marks when another tab changes one", async () => {
    await ready();
    marks = [{ x: -1, y: 0, l: 0 }];
    pane.onAnnotationsChanged(1, "Пустошь");
    await vi.waitFor(() => expect(internals().renderer.isDeathTrapMarked(north)).toBe(true));
    pane.onAnnotationsChanged(2, "Пустошь"); // another set: ignored
    expect(fetchMock.mock.calls.filter(([url]) => String(url).includes("/map-sets/2/"))).toEqual([]);
  });

  it("lets only the latest marks request land", async () => {
    await ready();
    const base = fetchMock.getMockImplementation()!;
    let releaseStale: (() => void) | null = null;
    let calls = 0;
    fetchMock.mockImplementation((url: string, init?: RequestInit) => {
      if (!url.includes("/death-traps")) return base(url, init);
      calls++;
      if (calls === 1) {
        // The first answer is slow and stale: it still has the old mark.
        return new Promise<Response>((resolve) => { releaseStale = () => resolve(jsonRes([{ x: -1, y: 0, l: 0 }])); });
      }
      return Promise.resolve(jsonRes([]));
    });
    // Two changes far enough apart to refetch twice (a burst refetches once).
    pane.onAnnotationsChanged(1, "Пустошь");
    await vi.waitFor(() => expect(calls).toBe(1));
    pane.onAnnotationsChanged(1, "Пустошь");
    await vi.waitFor(() => expect(calls).toBe(2));
    await new Promise((r) => setTimeout(r, 0));
    releaseStale!();
    await new Promise((r) => setTimeout(r, 0));
    await new Promise((r) => setTimeout(r, 0));
    expect(internals().renderer.isDeathTrapMarked(north)).toBe(false);
  });
});

describe("map pane one-step death-trap permission", () => {
  let pane: MapPaneController;

  beforeEach(() => {
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
      () => new Proxy({}, { get: (t, p) => (p in t ? (t as never)[p] : () => {}) }) as unknown as CanvasRenderingContext2D,
    );
    fetchMock.mockReset();
    fetchMock.mockImplementation((url: string, init?: RequestInit) => {
      if (url.includes("map-dt-allow")) return Promise.resolve(jsonRes({ armed: JSON.parse(String(init?.body)).armed }));
      return Promise.resolve(jsonRes({ seen: false }));
    });
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => null });
    document.body.appendChild(pane.root);
  });

  afterEach(() => {
    pane.dispose();
    pane.root.remove();
    vi.restoreAllMocks();
  });

  const button = () => pane.root.querySelector<HTMLButtonElement>(".map-pane__bar .map-pane__dt-allow")!;

  it("shows the server state, toggles it through the API and follows the locale", async () => {
    expect(button().textContent).toBe("Allow step into trap");
    expect(button().getAttribute("aria-pressed")).toBe("false");
    expect(button().classList.contains("on")).toBe(false);

    // Armed from anywhere (another tab, #dtallow): the pane only reflects it.
    pane.onDeathTrapAllow(true);
    expect(button().textContent).toBe("Trap step allowed");
    expect(button().getAttribute("aria-pressed")).toBe("true");
    expect(button().classList.contains("on")).toBe(true);

    // Pressed while armed: withdraw.
    button().click();
    await vi.waitFor(() => expect(button().getAttribute("aria-pressed")).toBe("false"));
    const post = fetchMock.mock.calls.find(([url]) => String(url).includes("map-dt-allow"))!;
    expect(post[0]).toBe("/api/sessions/7/map-dt-allow");
    expect(JSON.parse(String(post[1]?.body))).toEqual({ armed: false });

    button().click();
    await vi.waitFor(() => expect(button().getAttribute("aria-pressed")).toBe("true"));

    pane.setLocale("ru");
    expect(button().textContent).toBe("Шаг в ловушку разрешён");
    pane.onDeathTrapAllow(false);
    expect(button().textContent).toBe("Разрешить шаг в ловушку");
  });

  it("drops a permission change older than the last one applied", () => {
    pane.onDeathTrapAllow(true, { seq: 5 });
    pane.onDeathTrapAllow(false, { seq: 4 }); // a broadcast that lost the race
    expect(button().getAttribute("aria-pressed")).toBe("true");
    pane.onDeathTrapAllow(false, { seq: 6 });
    expect(button().getAttribute("aria-pressed")).toBe("false");
    pane.onDeathTrapAllow(true, { seq: 7 });
    pane.onDeathTrapAllow(false); // the local reset on disconnect always applies
    expect(button().getAttribute("aria-pressed")).toBe("false");
    // A new session (reconnect, restart) restarts its sequence under a newer
    // epoch: it wins, and a late message of the old one does not.
    pane.onDeathTrapAllow(false, { seq: 9, epoch: 100 });
    pane.onDeathTrapAllow(true, { seq: 1, epoch: 200 });
    expect(button().getAttribute("aria-pressed")).toBe("true");
    pane.onDeathTrapAllow(false, { seq: 10, epoch: 100 });
    expect(button().getAttribute("aria-pressed")).toBe("true");
  });

  it("counts the armed permission down", () => {
    vi.useFakeTimers();
    try {
      pane.onDeathTrapAllow(true, { seq: 1, leftMS: 60_000 });
      expect(button().textContent).toBe("Trap step allowed · 60 s");
      expect(button().dataset.left).toBe("60");
      vi.advanceTimersByTime(3_000);
      expect(button().textContent).toBe("Trap step allowed · 57 s");
      pane.onDeathTrapAllow(false, { seq: 2 });
      expect(button().dataset.left).toBeUndefined();
      expect(button().textContent).toBe("Allow step into trap");
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("MapRenderer death-trap marks", () => {
  function recordingRenderer() {
    const calls: Array<{ op: string; style: string; dashed: boolean; pts: number[][] }> = [];
    let stroke = "", fill = "", dashed = false, pts: number[][] = [];
    const state: Record<string, unknown> = { lineWidth: 0, font: "", textAlign: "", textBaseline: "" };
    const ctx = new Proxy(state, {
      get: (t, p) => {
        if (p === "strokeStyle") return stroke;
        if (p === "fillStyle") return fill;
        if (p in t) return t[p as string];
        switch (p) {
          case "setLineDash": return (d: number[]) => { dashed = d.length > 0; };
          case "beginPath": return () => { pts = []; };
          case "moveTo": case "lineTo": return (x: number, y: number) => { pts.push([x, y]); };
          case "stroke": return () => { calls.push({ op: "stroke", style: stroke, dashed, pts: [...pts] }); };
          case "fill": return () => { calls.push({ op: "fill", style: fill, dashed, pts: [...pts] }); };
          default: return () => {};
        }
      },
      set: (t, p, v) => {
        if (p === "strokeStyle") stroke = String(v);
        else if (p === "fillStyle") fill = String(v);
        else t[p as string] = v;
        return true;
      },
    }) as unknown as CanvasRenderingContext2D;
    const cv = document.createElement("canvas");
    vi.spyOn(cv, "getContext").mockReturnValue(ctx as never);
    Object.defineProperty(cv, "clientWidth", { value: 600, configurable: true });
    Object.defineProperty(cv, "clientHeight", { value: 400, configurable: true });
    cv.getBoundingClientRect = () => ({ left: 0, top: 0, width: 600, height: 400, right: 600, bottom: 400, x: 0, y: 0, toJSON() {} });
    const r = new MapRenderer(cv);
    const paint = () => { calls.length = 0; (r as unknown as { paint(): void }).paint(); };
    return { r, cv, calls, paint };
  }

  afterEach(() => vi.restoreAllMocks());

  it("draws a marked empty coordinate with its own red cross and a marked room as a death trap", () => {
    const { r, calls, paint } = recordingRenderer();
    r.setZone("Пустошь", [slim(), path()]);
    r.centerOn(0, 0, 0);
    paint();
    expect(calls.some((c) => c.style === "rgba(255,93,93,.9)")).toBe(false);
    expect(r.paintRecord().deathTraps).toEqual([]);

    r.setDeathTraps([{ x: -1, y: 0, l: 0 }, { x: 0, y: 1, l: 0 }, { x: 5, y: 5, l: 2 }]);
    paint();
    // The empty mark: a dashed red square and two solid red diagonals, centred
    // one cell north (screen up) of the player's room.
    const view = (r as unknown as { view: { s: number; ox: number; oy: number } }).view;
    const step = 30 * view.s;
    const cx = 0 * step + view.ox, cy = -1 * step + view.oy;
    const diagonals = calls.filter((c) => c.op === "stroke" && c.style === "rgba(255,93,93,.9)" && !c.dashed && c.pts.length === 2 &&
      Math.abs((c.pts[0]![0]! + c.pts[1]![0]!) / 2 - cx) < 0.01 && Math.abs((c.pts[0]![1]! + c.pts[1]![1]!) / 2 - cy) < 0.01);
    expect(diagonals).toHaveLength(2);
    expect(calls.some((c) => c.op === "stroke" && c.style === "rgba(255,93,93,.9)" && c.dashed)).toBe(true);
    // The marked room is filled in the death-trap red like a native is_dt room;
    // the mark on another floor is not drawn here.
    expect(r.paintRecord().deathTraps).toEqual(["Пустошь:-1,0,0:empty", "Пустошь:0,1,0:room"]);
  });

  it("reports a click on an empty cell with its logical coordinate, and not on a room", () => {
    const { r, cv } = recordingRenderer();
    r.setZone("Пустошь", [slim(), path()]);
    r.centerOn(0, 0, 0);
    const clicked: Array<{ x: number; y: number; l: number }> = [];
    const rooms: string[] = [];
    r.onEmptyCellClick = (cell) => clicked.push(cell);
    r.onRoomClick = (room) => rooms.push(room.h);
    const view = (r as unknown as { view: { s: number; ox: number; oy: number } }).view;
    const step = 30 * view.s;
    const click = (x: number, y: number) => {
      cv.dispatchEvent(new MouseEvent("mousedown", { clientX: x, clientY: y, button: 0, bubbles: true }));
      window.dispatchEvent(new MouseEvent("mouseup", { clientX: x, clientY: y, button: 0, bubbles: true }));
      cv.dispatchEvent(new MouseEvent("click", { clientX: x, clientY: y, button: 0, bubbles: true }));
    };
    click(view.ox, view.oy - step); // north of the room: empty
    click(view.ox, view.oy); // the room itself
    expect(clicked[0]).toEqual({ x: -1, y: 0, l: 0 });
    expect(rooms[0]).toBe("Гранитный пятачок");
  });
});
