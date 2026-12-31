import { afterEach, describe, expect, it, vi } from "vitest";

import { MapRenderer } from "./renderer";
import type { SlimRoom } from "./types";

function canvas(): HTMLCanvasElement {
  const noop = () => {};
  const ctx = new Proxy({}, { get: () => noop, set: () => true }) as unknown as CanvasRenderingContext2D;
  const cv = document.createElement("canvas");
  vi.spyOn(cv, "getContext").mockReturnValue(ctx as never);
  Object.defineProperty(cv, "clientWidth", { value: 600, configurable: true });
  Object.defineProperty(cv, "clientHeight", { value: 400, configurable: true });
  return cv;
}

function slim(over: Partial<SlimRoom> = {}): SlimRoom {
  return {
    z: "Test Hamlet", t: null, h: "", x: 0, y: 0, l: 0, e: [], d: [], me: [], ch: 0, se: [],
    p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0,
    m: [], mb: [], g: [], gf: [], ...over,
  };
}

function paint(r: MapRenderer): void {
  (r as unknown as { paint(): void }).paint();
}

describe("paint record", () => {
  afterEach(() => {
    delete (globalThis as Record<string, unknown>).__rubymudMapProbe;
  });

  it("lists the walls the last paint drew, sorted, on the active floor only", () => {
    const r = new MapRenderer(canvas());
    r.setZone("Test Hamlet", [
      slim({ h: "Mill", x: 0, y: 1, mb: ["W", "N"] }),
      slim({ h: "Gate", mb: ["E"] }),
      slim({ h: "Cellar", l: -1, mb: ["U"] }),
    ]);
    r.centerOn(0, 0, 0);
    paint(r);
    expect(r.paintRecord()).toEqual({
      walls: ["Test Hamlet:0,0,0:E", "Test Hamlet:0,1,0:N", "Test Hamlet:0,1,0:W"],
      overlaps: [],
      deathTraps: [],
      knowledge: [],
      placeholders: [],
      previews: [],
      shifts: [],
    });
  });

  it("lists the placeholders and the add-room preview cells on the active floor", () => {
    const r = new MapRenderer(canvas());
    r.setZone("Test Hamlet", [slim({ h: "Gate" }), slim({ h: "", x: 0, y: 3, ph: true }), slim({ h: "", l: 1, ph: true })]);
    r.centerOn(0, 0, 0);
    r.setAddRoomPreview({ zone: "Test Hamlet", dir: "S", pipes: [{ x: 1, y: 0, l: 0 }], target: { x: 2, y: 0, l: 0 }, blocked: false });
    paint(r);
    expect(r.paintRecord().placeholders).toEqual(["Test Hamlet:0,3,0"]);
    expect(r.paintRecord().previews).toEqual(["1,0,0:pipe", "2,0,0:room"]);
    r.setAddRoomPreview({ zone: "Test Hamlet", dir: "S", pipes: [], target: { x: 1, y: 0, l: 0 }, blocked: true });
    paint(r);
    expect(r.paintRecord().previews).toEqual(["1,0,0:room:blocked"]);
    // Another zone's preview is not drawn here.
    r.setAddRoomPreview({ zone: "Elsewhere", dir: "S", pipes: [], target: { x: 1, y: 0, l: 0 }, blocked: false });
    paint(r);
    expect(r.paintRecord().previews).toEqual([]);
    r.setAddRoomPreview(null);
    paint(r);
    expect(r.paintRecord().previews).toEqual([]);
  });

  it("lists the shift preview: moved rooms, new corridor cells and refused cells on the active floor", () => {
    const r = new MapRenderer(canvas());
    r.setZone("Test Hamlet", [slim({ h: "Gate" }), slim({ h: "Mill", x: 1 })]);
    r.centerOn(0, 0, 0);
    r.setShiftPreview({ zone: "Test Hamlet", dir: "S", moved: [{ x: 3, y: 0, l: 0 }, { x: 3, y: 0, l: 1 }], pipes: [{ x: 1, y: 0, l: 0 }, { x: 2, y: 0, l: 0 }], refused: [], blocked: false });
    paint(r);
    expect(r.paintRecord().shifts).toEqual(["1,0,0:pipe", "2,0,0:pipe", "3,0,0:room"]);
    r.setShiftPreview({ zone: "Test Hamlet", dir: "E", moved: [{ x: 1, y: 1, l: 0 }], pipes: [], refused: [{ x: 1, y: 0, l: 0 }], blocked: true });
    paint(r);
    expect(r.paintRecord().shifts).toEqual(["1,0,0:refused", "1,1,0:room:blocked"]);
    // A death-trap mark copy is drawn as a ghost trap marker at its cell.
    r.setShiftPreview({ zone: "Test Hamlet", dir: "E", moved: [{ x: 0, y: 3, l: 0 }], pipes: [], refused: [], blocked: false, dtCopies: [{ x: 1, y: 3, l: 0 }, { x: 1, y: 3, l: 1 }] });
    paint(r);
    expect(r.paintRecord().shifts).toEqual(["0,3,0:room", "1,3,0:dt"]);
    r.setShiftPreview({ zone: "Elsewhere", dir: "S", moved: [{ x: 3, y: 0, l: 0 }], pipes: [], refused: [], blocked: false });
    paint(r);
    expect(r.paintRecord().shifts).toEqual([]);
    r.setShiftPreview(null);
    paint(r);
    expect(r.paintRecord().shifts).toEqual([]);
  });

  it("copies the record and the view into a probe only when the page defines one", () => {
    const r = new MapRenderer(canvas());
    r.setZone("Test Hamlet", [slim({ h: "Gate", mb: ["E"] })]);
    r.centerOn(0, 0, 0);
    paint(r);
    expect((globalThis as Record<string, unknown>).__rubymudMapProbe).toBeUndefined();

    const probe: Record<string, unknown> = {};
    (globalThis as Record<string, unknown>).__rubymudMapProbe = probe;
    paint(r);
    expect(probe).toMatchObject({ zone: "Test Hamlet", level: 0, cell: 30, marker: null, walls: ["Test Hamlet:0,0,0:E"], overlaps: [] });
    r.setMarker({ x: 0, y: 0, l: 0, color: "#54e888" });
    paint(r);
    expect(probe.marker).toBe("0,0,0");
    expect(probe.view).toEqual({ s: expect.any(Number), ox: expect.any(Number), oy: expect.any(Number) });
  });
});
