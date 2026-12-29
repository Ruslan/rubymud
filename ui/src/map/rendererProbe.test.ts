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
    });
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
    expect(probe).toMatchObject({ zone: "Test Hamlet", level: 0, cell: 30, walls: ["Test Hamlet:0,0,0:E"], overlaps: [] });
    expect(probe.view).toEqual({ s: expect.any(Number), ox: expect.any(Number), oy: expect.any(Number) });
  });
});
