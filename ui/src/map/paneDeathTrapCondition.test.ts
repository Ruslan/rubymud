import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fetchMock = vi.fn();
vi.mock("../dom", () => ({
  fetchWithToken: (url: string, init?: RequestInit) => fetchMock(url, init),
}));

import { MapPaneController } from "./pane";
import { MapRenderer, dtConditionHolds } from "./renderer";
import { sessionVariableValues } from "../render";
import type { PlayerPosition, SlimRoom } from "./types";

// Conditional death traps in the map pane: the safety-condition editor in the
// cell menu, the orange drawing, and the "safe now" state that follows the
// session variables. Invented geometry (N = x-1, E = y+1): the player stands on
// «Гранитный пятачок» (0,0); «Тропа над пропастью» is east at (0,1); a native
// is_dt «Обрыв» south at (1,0); north (-1,0) is an unknown cell.

function slim(over: Partial<SlimRoom> = {}): SlimRoom {
  return {
    z: "Пустошь", t: 1, h: "Гранитный пятачок", x: 0, y: 0, l: 0, e: ["N", "E"], d: [], ch: 0, se: [],
    p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0, m: [], mb: [], g: ["E"], gf: [], ...over,
  };
}

const ledge = () => slim({ h: "Тропа над пропастью", y: 1, e: ["W"], g: ["W"] });
const cliff = () => slim({ h: "Обрыв", x: 1, y: 0, s: true, e: [] });

function pos(over: Partial<PlayerPosition> = {}): PlayerPosition {
  return { valid: true, zone: "Пустошь", x: 0, y: 0, l: 0, confidence: "green", pendingMoves: 0, eventDescribesCell: true, ...over };
}

function jsonRes(body: unknown): Response {
  return { ok: true, json: async () => body, text: async () => JSON.stringify(body) } as unknown as Response;
}

// A 2D context that remembers the fill colour of every fill() call.
function recordingContext(fills: string[]): CanvasRenderingContext2D {
  const state: Record<string, unknown> = {};
  return new Proxy(state, {
    get: (t, p) => {
      if (p === "fill") return () => fills.push(String(t.fillStyle));
      if (p in t) return t[p as string];
      return () => {};
    },
    set: (t, p, v) => {
      t[p as string] = v;
      return true;
    },
  }) as unknown as CanvasRenderingContext2D;
}

type Entry = { x: number; y: number; l: number; dt: boolean; condition?: { var: string; value: string } };

describe("map pane: conditional death traps", () => {
  let pane: MapPaneController;
  let entries: Entry[];
  let writes: Array<{ url: string; body: Record<string, unknown> }>;
  let fills: string[];

  beforeEach(() => {
    fills = [];
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(() => recordingContext(fills));
    entries = [];
    writes = [];
    fetchMock.mockReset();
    fetchMock.mockImplementation((url: string, init?: RequestInit) => {
      if (init?.method === "POST") {
        const body = JSON.parse(String(init.body));
        writes.push({ url, body });
        if (url.includes("map-cell-dt")) {
          const prev = entries.find((c) => c.x === body.x && c.y === body.y && c.l === body.l);
          entries = entries.filter((c) => c !== prev);
          const native = body.x === 1 && body.y === 0;
          const next: Entry = { x: body.x, y: body.y, l: body.l, dt: body.dt ?? prev?.dt ?? false };
          if (body.condition !== undefined) {
            if (body.condition) next.condition = body.condition;
          } else if (prev?.condition && next.dt) next.condition = prev.condition;
          if (next.dt || next.condition) entries.push(next);
          return Promise.resolve(jsonRes({ ok: true, map_set_id: 1, dt: next.dt, native_dt: native, condition: next.condition ?? null, reason: "ok" }));
        }
        if (url.includes("map-path")) {
          return Promise.resolve(jsonRes({
            reachable: true, directions: ["e", "e"], summary: "2 steps",
            conditional_traps: [{ zone: "Пустошь", x: 0, y: 1, l: 0, var: "fly", value: "1" }],
          }));
        }
      }
      if (url.includes("map-live-room")) return Promise.resolve(jsonRes({ seen: false }));
      if (url.includes("/death-traps")) return Promise.resolve(jsonRes(entries));
      if (url.includes("/zones")) return Promise.resolve(jsonRes([{ zone: "Пустошь", room_count: 3 }]));
      if (url.includes("zone=")) return Promise.resolve(jsonRes([slim(), ledge(), cliff()]));
      throw new Error(`unexpected fetch ${url}`);
    });
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => 1, setInputText: () => {} });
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
    showTip(room: SlimRoom | null, x: number, y: number): void;
  };
  const internals = () => pane as unknown as Internals;
  const editor = () => pane.root.querySelector<HTMLDetailsElement>(".map-cell-menu__dt-cond");
  const q = <T extends Element>(sel: string) => pane.root.querySelector<T>(sel);
  const paint = () => (internals().renderer as unknown as { paint(): void }).paint();
  const ledgeCell = { z: "Пустошь", x: 0, y: 1, l: 0 };

  async function ready(): Promise<void> {
    await vi.waitFor(() => expect(internals().currentZone).toBe("Пустошь"));
    await pane.onRoomPosition(pos());
  }

  async function reopenOnLedge(): Promise<void> {
    await new Promise((r) => setTimeout(r, 0));
    internals().openCellMenu(ledgeCell, ledge(), 20, 20);
  }

  it("marks an unmarked room together with its condition, then edits and clears the condition", async () => {
    await ready();
    internals().openCellMenu(ledgeCell, ledge(), 20, 20);
    expect(editor()?.querySelector("summary")?.textContent).toBe("Safety condition…");
    q<HTMLInputElement>(".map-cell-menu__dt-cond-var")!.value = " fly ";
    q<HTMLInputElement>(".map-cell-menu__dt-cond-value")!.value = "1";
    const save = q<HTMLButtonElement>(".map-cell-menu__dt-cond-save")!;
    expect(save.textContent).toBe("Mark as death trap with this condition");
    save.click();
    await vi.waitFor(() => expect(internals().renderer.trapState(ledgeCell)).toBe("conditional"));
    expect(writes.at(-1)).toEqual({ url: "/api/sessions/7/map-cell-dt", body: { zone: "Пустошь", x: 0, y: 1, l: 0, dt: true, condition: { var: "fly", value: "1" } } });
    expect(q(".map-cell-menu")).toBeNull();

    // Marked now: the editor shows the condition and saves it without dt.
    await reopenOnLedge();
    expect(editor()?.querySelector("summary")?.textContent).toBe("Safe while fly = 1…");
    expect(q<HTMLInputElement>(".map-cell-menu__dt-cond-var")!.value).toBe("fly");
    expect(q<HTMLButtonElement>(".map-cell-menu__dt-cond-save")!.textContent).toBe("Save condition");
    q<HTMLInputElement>(".map-cell-menu__dt-cond-value")!.value = "да";
    q<HTMLButtonElement>(".map-cell-menu__dt-cond-save")!.click();
    await vi.waitFor(() => expect(internals().renderer.deathTrapCondition(ledgeCell)).toEqual({ var: "fly", value: "да" }));
    expect(writes.at(-1)!.body).toEqual({ zone: "Пустошь", x: 0, y: 1, l: 0, condition: { var: "fly", value: "да" } });

    await reopenOnLedge();
    q<HTMLButtonElement>(".map-cell-menu__dt-cond-clear")!.click();
    await vi.waitFor(() => expect(internals().renderer.trapState(ledgeCell)).toBe("deadly"));
    expect(writes.at(-1)!.body).toEqual({ zone: "Пустошь", x: 0, y: 1, l: 0, condition: null });
    await reopenOnLedge();
    expect(q(".map-cell-menu__dt-cond-clear")).toBeNull();
  });

  it("refuses an empty variable name in the editor and posts nothing", async () => {
    await ready();
    internals().openCellMenu(ledgeCell, ledge(), 20, 20);
    q<HTMLInputElement>(".map-cell-menu__dt-cond-var")!.value = "   ";
    q<HTMLInputElement>(".map-cell-menu__dt-cond-value")!.value = "1";
    q<HTMLButtonElement>(".map-cell-menu__dt-cond-save")!.click();
    expect(q(".map-cell-menu__dt-cond-error")?.textContent).toBe("Enter the variable name.");
    expect(q(".map-cell-menu")).not.toBeNull();
    expect(writes).toEqual([]);
  });

  it("gives a native death trap a condition without marking it", async () => {
    await ready();
    internals().openCellMenu({ z: "Пустошь", x: 1, y: 0, l: 0 }, cliff(), 20, 20);
    expect([...pane.root.querySelectorAll(".map-cell-menu__item")].map((b) => b.textContent)).not.toContain("Mark as death trap");
    expect(q<HTMLButtonElement>(".map-cell-menu__dt-cond-save")!.textContent).toBe("Save condition");
    q<HTMLInputElement>(".map-cell-menu__dt-cond-var")!.value = "fly";
    q<HTMLInputElement>(".map-cell-menu__dt-cond-value")!.value = "1";
    q<HTMLButtonElement>(".map-cell-menu__dt-cond-save")!.click();
    await vi.waitFor(() => expect(internals().renderer.trapState({ x: 1, y: 0, l: 0 }, true)).toBe("conditional"));
    expect(writes.at(-1)!.body).toEqual({ zone: "Пустошь", x: 1, y: 0, l: 0, condition: { var: "fly", value: "1" } });
    expect(internals().renderer.isDeathTrapMarked({ x: 1, y: 0, l: 0 })).toBe(false);
  });

  it("draws a conditional trap orange, an unconditional one red, and a safe one faint", async () => {
    entries = [{ x: 0, y: 1, l: 0, dt: true, condition: { var: "fly", value: "1" } }];
    await ready();
    await vi.waitFor(() => expect(internals().renderer.trapState({ x: 0, y: 1, l: 0 })).toBe("conditional"));
    fills.length = 0;
    paint();
    expect(internals().renderer.paintRecord().deathTraps).toEqual(["Пустошь:0,1,0:room:cond", "Пустошь:1,0,0:room"]);
    expect(fills).toContain("rgba(255,153,51,.9)"); // the conditional ledge
    expect(fills).toContain("rgba(255,93,93,.9)"); // the native cliff

    // The variables arrive: the condition holds, the trap is safe now.
    pane.setTrapVariables(new Map([["fly", "1"]]));
    expect(internals().renderer.trapState({ x: 0, y: 1, l: 0 })).toBe("safe");
    fills.length = 0;
    paint();
    expect(internals().renderer.paintRecord().deathTraps).toEqual(["Пустошь:0,1,0:room:safe", "Пустошь:1,0,0:room"]);
    expect(fills).toContain("rgba(255,153,51,.3)");
    expect(fills).not.toContain("rgba(255,153,51,.9)");

    // And back: deadly again once the variable changes.
    pane.setTrapVariables(new Map([["fly", "0"]]));
    expect(internals().renderer.trapState({ x: 0, y: 1, l: 0 })).toBe("conditional");
  });

  it("says in the tooltip whether the condition holds now", async () => {
    entries = [{ x: 0, y: 1, l: 0, dt: true, condition: { var: "fly", value: "1" } }];
    await ready();
    await vi.waitFor(() => expect(internals().renderer.trapState({ x: 0, y: 1, l: 0 })).toBe("conditional"));
    const tip = () => pane.root.querySelector(".map-tip__dt-cond")?.textContent;
    internals().showTip(ledge(), 10, 10);
    expect(tip()).toBe("⚠ death trap unless fly = 1 · deadly now");
    pane.setTrapVariables(new Map([["fly", "1"]]));
    internals().showTip(ledge(), 10, 10);
    expect(tip()).toBe("⚠ death trap unless fly = 1 · safe now");
    expect(pane.root.querySelector(".map-tip__dt-safe")).not.toBeNull();
    pane.setLocale("ru");
    internals().showTip(ledge(), 10, 10);
    expect(tip()).toBe("⚠ смертельная ловушка, если не fly = 1 · сейчас безопасна");
  });

  it("names the conditional trap a route goes through", async () => {
    await ready();
    internals().openCellMenu({ z: "Пустошь", x: 0, y: 1, l: 0 }, ledge(), 20, 20);
    [...pane.root.querySelectorAll<HTMLButtonElement>(".map-cell-menu__item")].find((b) => b.textContent === "Insert route into chat")!.click();
    await vi.waitFor(() => expect(pane.root.querySelector(".map-pane__status-text")?.textContent)
      .toContain("⚠ goes through a conditional death trap (fly = 1): safe only while that holds"));
  });
});

describe("session variable values for the map", () => {
  it("keeps only values the session holds, and compares them exactly", () => {
    const vars = sessionVariableValues([
      { name: "fly", value: "1", default_value: "0", declared: true, has_value: true, uses_default: false },
      { name: "swim", value: "1", default_value: "1", declared: true, has_value: false, uses_default: true },
    ]);
    expect([...vars]).toEqual([["fly", "1"]]);
    expect(dtConditionHolds({ var: "fly", value: "1" }, vars)).toBe(true);
    expect(dtConditionHolds({ var: "swim", value: "1" }, vars)).toBe(false);
    expect(dtConditionHolds({ var: "fly", value: "1 " }, vars)).toBe(false);
    expect([...sessionVariableValues([{ key: "fly", value: "0" }])]).toEqual([["fly", "0"]]);
  });
});
