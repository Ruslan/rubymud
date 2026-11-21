import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fetchMock = vi.fn();
vi.mock("../dom", () => ({
  fetchWithToken: (url: string, init?: RequestInit) => fetchMock(url, init),
}));

import { newExitCandidate, newExitHintText } from "./cellMenu";
import { createMapperI18n } from "./i18n";
import { MapPaneController } from "./pane";
import { MapRenderer, NEW_EXIT_COLOR } from "./renderer";
import type { PlayerPosition, SlimRoom } from "./types";
import { parseRoomPosition } from "./wsPosition";

// A mapped cell whose live room block prints an exit the cell does not store:
// "a new exit opened here". Shown while the player stands there, written nowhere.

function slim(over: Partial<SlimRoom> = {}): SlimRoom {
  return {
    z: "Пустошь", t: 1, h: "Каменная площадка", x: 0, y: 0, l: 0, e: ["E", "S", "W"], d: [], ch: 0, se: [],
    p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0, m: [], mb: [], g: ["E", "S", "W"], gf: [], ...over,
  };
}

function pos(over: Partial<PlayerPosition> = {}): PlayerPosition {
  return {
    valid: true, zone: "Пустошь", x: 0, y: 0, l: 0, confidence: "yellow", pendingMoves: 0,
    eventDescribesCell: true, exitsNewLive: ["N"], ...over,
  };
}

describe("room_position exits_new_live", () => {
  it("is parsed from the wire and defaults to empty", () => {
    expect(parseRoomPosition({ position_valid: true, exits_new_live: ["N", "U"] }).exitsNewLive).toEqual(["N", "U"]);
    expect(parseRoomPosition({ position_valid: true }).exitsNewLive).toEqual([]);
  });
});

describe("newExitCandidate", () => {
  const rooms = [slim()];

  it("offers the player's mapped cell with the new directions", () => {
    expect(newExitCandidate(pos(), "Пустошь", rooms)).toEqual({ x: 0, y: 0, l: 0, dirs: ["N"] });
  });

  it("is null off a described, mapped cell of the displayed zone", () => {
    expect(newExitCandidate(null, "Пустошь", rooms)).toBeNull();
    expect(newExitCandidate(pos({ valid: false }), "Пустошь", rooms)).toBeNull();
    expect(newExitCandidate(pos({ eventDescribesCell: false }), "Пустошь", rooms)).toBeNull();
    expect(newExitCandidate(pos({ exitsNewLive: [] }), "Пустошь", rooms)).toBeNull();
    expect(newExitCandidate(pos({ zone: "Иная" }), "Пустошь", rooms)).toBeNull();
    expect(newExitCandidate(pos({ x: 5 }), "Пустошь", rooms)).toBeNull();
  });

  it("drops a direction the refreshed cell already stores (printed or CH)", () => {
    expect(newExitCandidate(pos(), "Пустошь", [slim({ e: ["N", "E", "S", "W"] })])).toBeNull();
    expect(newExitCandidate(pos({ exitsNewLive: ["N", "U"] }), "Пустошь", [slim({ ch: 1 })]))
      .toEqual({ x: 0, y: 0, l: 0, dirs: ["U"] });
  });

  it("drops what the cell itself stores: mutable exits, manual marks, recorded corridors", () => {
    const at = (over: Partial<SlimRoom>) => newExitCandidate(pos({ exitsNewLive: ["N", "U"] }), "Пустошь", [slim(over)]);
    expect(at({ me: ["N"] })).toEqual({ x: 0, y: 0, l: 0, dirs: ["U"] });
    expect(at({ m: ["N"] })).toEqual({ x: 0, y: 0, l: 0, dirs: ["U"] });
    expect(at({ mb: ["N"] })).toEqual({ x: 0, y: 0, l: 0, dirs: ["U"] });
    const corridor = (r: string, p: boolean) => ({ dir: "N", r, p, z: "Пустошь", x: -1, y: 0, l: 0, c: "" });
    expect(at({ co: [corridor("autorecord", true)] })).toEqual({ x: 0, y: 0, l: 0, dirs: ["U"] });
    // Any impassable row on the cell's own face is stored (the tracker refuses it).
    expect(at({ co: [corridor("reconciled", false)] })).toEqual({ x: 0, y: 0, l: 0, dirs: ["U"] });
    expect(at({ co: [corridor("parsed", false)] })).toEqual({ x: 0, y: 0, l: 0, dirs: ["U"] });
    expect(at({ co: [corridor("parsed", true)] })).toEqual({ x: 0, y: 0, l: 0, dirs: ["N", "U"] });
  });

  it("still offers a concealed (dashed) passage the room has started printing", () => {
    expect(newExitCandidate(pos(), "Пустошь", [slim({ g: ["N", "E", "S", "W"] })])).toEqual({ x: 0, y: 0, l: 0, dirs: ["N"] });
  });
});

describe("newExitHintText", () => {
  it("names the directions in both locales with plural agreement", () => {
    expect(newExitHintText(["N"], createMapperI18n("en"))).toBe("New exit opened: north");
    expect(newExitHintText(["N", "U"], createMapperI18n("en"))).toBe("New exits opened: north, up");
    expect(newExitHintText(["N"], createMapperI18n("ru"))).toBe("Открылся новый выход: север");
    expect(newExitHintText(["N", "D"], createMapperI18n("ru"))).toBe("Открылись новые выходы: север, вниз");
  });
});

function fakeCanvas(): { cv: HTMLCanvasElement; ctx: CanvasRenderingContext2D } {
  const noop = () => {};
  const ctx = new Proxy(
    {
      fillStyle: "", strokeStyle: "", lineWidth: 0, font: "", textAlign: "", textBaseline: "", shadowBlur: 0, shadowColor: "",
      setLineDash: noop, beginPath: noop, moveTo: noop, lineTo: noop, stroke: noop, fill: noop,
    },
    { get: (t, p) => (p in t ? (t as never)[p] : noop) },
  ) as unknown as CanvasRenderingContext2D;
  const cv = document.createElement("canvas");
  vi.spyOn(cv, "getContext").mockReturnValue(ctx as never);
  Object.defineProperty(cv, "clientWidth", { value: 600, configurable: true });
  Object.defineProperty(cv, "clientHeight", { value: 400, configurable: true });
  return { cv, ctx };
}

// Records every stroke/fill with the style it was drawn in.
function recordPaint(ctx: CanvasRenderingContext2D) {
  const calls: { op: string; style: string; dashed: boolean; pts: number[][] }[] = [];
  let stroke = "", fill = "", dashed = false, pts: number[][] = [];
  Object.defineProperty(ctx, "strokeStyle", { configurable: true, get: () => stroke, set: (v) => { stroke = String(v); } });
  Object.defineProperty(ctx, "fillStyle", { configurable: true, get: () => fill, set: (v) => { fill = String(v); } });
  vi.spyOn(ctx, "setLineDash").mockImplementation((d) => { dashed = d.length > 0; });
  vi.spyOn(ctx, "beginPath").mockImplementation(() => { pts = []; });
  vi.spyOn(ctx, "moveTo").mockImplementation((x, y) => { pts.push([x, y]); });
  vi.spyOn(ctx, "lineTo").mockImplementation((x, y) => { pts.push([x, y]); });
  vi.spyOn(ctx, "stroke").mockImplementation(() => { calls.push({ op: "stroke", style: stroke, dashed, pts: [...pts] }); });
  vi.spyOn(ctx, "fill").mockImplementation(() => { calls.push({ op: "fill", style: fill, dashed, pts: [...pts] }); });
  return calls;
}

describe("MapRenderer new-exit highlight", () => {
  function setup() {
    const { cv, ctx } = fakeCanvas();
    const calls = recordPaint(ctx);
    const r = new MapRenderer(cv);
    r.setZone("Пустошь", [slim({ g: ["N", "E", "S", "W"] }), slim({ x: -1, h: "Тропа", e: ["S"], g: ["S"] })]);
    (r as unknown as { view: { s: number; ox: number; oy: number } }).view = { s: 1, ox: 300, oy: 200 };
    return { r, calls, paint: () => (r as unknown as { paint(): void }).paint() };
  }

  it("draws a solid accent stub with an arrowhead over the concealed dashed stub", () => {
    const { r, calls, paint } = setup();
    r.setNewExits({ zone: "Пустошь", x: 0, y: 0, l: 0, dirs: ["N"] });
    calls.length = 0;
    paint();

    const dashedN = calls.findIndex((c) => c.op === "stroke" && c.dashed && c.pts.some(([x, y]) => x === 300 && y < 200));
    const accent = calls.filter((c) => c.style === NEW_EXIT_COLOR);
    expect(accent.some((c) => c.op === "stroke" && !c.dashed)).toBe(true);
    expect(accent.some((c) => c.op === "fill" && c.pts.length >= 3)).toBe(true); // arrowhead
    // North is screen-up: every accent point sits above the cell centre.
    expect(accent.every((c) => c.pts.every(([, y]) => y < 200))).toBe(true);
    // Painted after (on top of) the dashed concealed-passage stub.
    expect(dashedN).toBeGreaterThanOrEqual(0);
    expect(calls.findIndex((c) => c.style === NEW_EXIT_COLOR)).toBeGreaterThan(dashedN);
  });

  it("uses a colour distinct from every other topology mark", () => {
    expect(NEW_EXIT_COLOR).not.toMatch(/47,138,82|84,232,136|#54e888|#f0b64e|#ff5d5d/i);
  });

  it("draws vertical exits as arrows and ignores another floor or zone", () => {
    const { r, calls, paint } = setup();
    r.setNewExits({ zone: "Пустошь", x: 0, y: 0, l: 0, dirs: ["U"] });
    calls.length = 0;
    paint();
    expect(calls.some((c) => c.style === NEW_EXIT_COLOR && c.op === "fill")).toBe(true);

    r.setNewExits({ zone: "Иная", x: 0, y: 0, l: 0, dirs: ["N"] });
    calls.length = 0;
    paint();
    expect(calls.some((c) => c.style === NEW_EXIT_COLOR)).toBe(false);

    r.setNewExits({ zone: "Пустошь", x: 0, y: 0, l: 3, dirs: ["N"] });
    calls.length = 0;
    paint();
    expect(calls.some((c) => c.style === NEW_EXIT_COLOR)).toBe(false);
  });

  it("does not schedule a repaint for an identical highlight", () => {
    const { r } = setup();
    const raf = vi.spyOn(window, "requestAnimationFrame").mockImplementation(() => 1);
    r.setNewExits({ zone: "Пустошь", x: 0, y: 0, l: 0, dirs: ["N"] });
    const first = raf.mock.calls.length;
    (r as unknown as { renderScheduled: boolean }).renderScheduled = false;
    r.setNewExits({ zone: "Пустошь", x: 0, y: 0, l: 0, dirs: ["N"] });
    expect(raf.mock.calls.length).toBe(first);
  });
});

function jsonRes(body: unknown): Response {
  return { ok: true, json: async () => body, text: async () => JSON.stringify(body) } as unknown as Response;
}

describe("map pane new-exit hint", () => {
  let pane: MapPaneController;

  beforeEach(() => {
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
      () => new Proxy({}, { get: (t, p) => (p in t ? (t as never)[p] : () => {}) }) as unknown as CanvasRenderingContext2D,
    );
    fetchMock.mockReset();
    fetchMock.mockImplementation((url: string) => {
      if (url.includes("map-live-room")) return Promise.resolve(jsonRes({ seen: false }));
      if (url.includes("/zones")) return Promise.resolve(jsonRes([{ zone: "Пустошь", room_count: 2 }]));
      if (url.includes("zone=")) return Promise.resolve(jsonRes([slim(), slim({ x: -1, h: "Тропа", e: ["S"], g: ["S"] })]));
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

  function hint(): HTMLElement {
    const el = pane.root.querySelector<HTMLElement>(".map-pane__new-exit");
    if (!el) throw new Error("new-exit hint not mounted");
    return el;
  }
  const hintText = () => hint().querySelector<HTMLElement>(".map-pane__new-exit-text")?.textContent;
  const hintIcon = () => hint().querySelector<HTMLElement>(".map-pane__new-exit-icon");

  it("shows while standing on the cell and hides once the player leaves", async () => {
    await vi.waitFor(() => expect((pane as unknown as { currentZone: string }).currentZone).toBe("Пустошь"));
    expect(hint().hidden).toBe(true);

    await pane.onRoomPosition(pos());
    expect(hint().hidden).toBe(false);
    expect(hintText()).toBe("New exit opened: north");
    // The box itself must not catch pointer input over the map; only the small
    // icon carries the explanation, and it does not point at a button that may
    // not exist on this confidence.
    expect(hint().title).toBe("");
    expect(hintIcon()?.title).toBe("Nothing has been written to the map. Walk through it, or add it to this cell from the cell menu.");
    expect(hint().getAttribute("role")).toBe("status");

    await pane.onRoomPosition(pos({ x: -1, confidence: "green", exitsNewLive: [] }));
    expect(hint().hidden).toBe(true);
  });

  it("follows the locale and never writes to the map", async () => {
    await vi.waitFor(() => expect((pane as unknown as { currentZone: string }).currentZone).toBe("Пустошь"));
    await pane.onRoomPosition(pos());
    pane.setLocale("ru");
    expect(hintText()).toBe("Открылся новый выход: север");
    expect(hintIcon()?.title).toBe("На карту ничего не записано. Пройдите в него или добавьте его в клетку через меню клетки.");
    const writes = fetchMock.mock.calls.filter(([, init]) => init?.method && init.method !== "GET");
    expect(writes).toEqual([]);
  });

  it("offers a one-click add of the new exit on the player's cell, green included", async () => {
    await vi.waitFor(() => expect((pane as unknown as { currentZone: string }).currentZone).toBe("Пустошь"));
    await pane.onRoomPosition(pos({ confidence: "green", exitsAddedLive: [] }));
    const open = (cell: SlimRoom) => (pane as unknown as {
      openCellMenu(cell: SlimRoom, room: SlimRoom, x: number, y: number): void;
    }).openCellMenu(cell, cell, 20, 20);
    const addItem = () => [...pane.root.querySelectorAll<HTMLButtonElement>(".map-cell-menu__item")]
      .find((b) => b.textContent === "Add exit to this cell: north");

    open(slim({ x: -1, h: "Тропа", e: ["S"], g: ["S"] }));
    expect(addItem()).toBeUndefined(); // not on another cell

    open(slim());
    const btn = addItem();
    expect(btn).toBeDefined();
    fetchMock.mockImplementation((url: string) => {
      if (url.includes("map-cell-patch")) return Promise.resolve(jsonRes({ ok: true }));
      return Promise.resolve(jsonRes([]));
    });
    btn!.click();
    await vi.waitFor(() => expect(fetchMock.mock.calls.some(([url]) => String(url).includes("map-cell-patch"))).toBe(true));
    const [, init] = fetchMock.mock.calls.find(([url]) => String(url).includes("map-cell-patch"))!;
    expect(JSON.parse(init.body)).toEqual({ zone: "Пустошь", x: 0, y: 0, l: 0, add_exits: ["N"], remove_exits: [] });
  });

  it("re-checks an open add-exit item at click time and does nothing when stale", async () => {
    await vi.waitFor(() => expect((pane as unknown as { currentZone: string }).currentZone).toBe("Пустошь"));
    const open = (cell: SlimRoom) => (pane as unknown as {
      openCellMenu(cell: SlimRoom, room: SlimRoom, x: number, y: number): void;
    }).openCellMenu(cell, cell, 20, 20);
    const addItem = () => [...pane.root.querySelectorAll<HTMLButtonElement>(".map-cell-menu__item")]
      .find((b) => b.textContent === "Add exit to this cell: north");
    const patched = () => fetchMock.mock.calls.some(([url]) => String(url).includes("map-cell-patch"));
    const settle = () => new Promise((r) => setTimeout(r, 0));

    for (const later of [
      pos({ x: -1, confidence: "green", exitsNewLive: [] }), // the player moved
      pos({ confidence: "red", eventDescribesCell: false }), // lost on this cell
      pos({ confidence: "green", exitsNewLive: [] }), // already stored meanwhile
    ]) {
      await pane.onRoomPosition(pos({ confidence: "green" }));
      open(slim());
      const btn = addItem();
      expect(btn).toBeDefined();
      await pane.onRoomPosition(later);
      fetchMock.mockClear();
      btn!.click();
      await settle();
      expect(patched()).toBe(false);
      expect(pane.root.querySelector(".map-cell-menu")).toBeNull();
    }
  });
});
