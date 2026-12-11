import { describe, expect, it, vi } from "vitest";

import { MapRenderer, blockedFaceDirs, countVerticalMarks } from "./renderer";
import type { SlimCorridor, SlimRoom } from "./types";

// A recording 2-D context: every stroke()/fill() is captured with the style in
// force and the path points since the last beginPath(), so a test can say "a
// red bar crosses the east face" or "no green stub runs east" without pixels.
interface Mark { op: "stroke" | "fill"; style: string; dash: number; points: Array<[number, number]> }

function recordingCanvas(): { canvas: HTMLCanvasElement; marks: Mark[] } {
  const marks: Mark[] = [];
  let points: Array<[number, number]> = [];
  let dash: number[] = [];
  const state: Record<string, unknown> = { fillStyle: "", strokeStyle: "", lineWidth: 0, font: "", textAlign: "", textBaseline: "" };
  const ctx = new Proxy(state, {
    get: (t, p) => {
      if (p in t) return t[p as string];
      switch (p) {
        case "beginPath": return () => { points = []; };
        case "moveTo": case "lineTo": return (x: number, y: number) => { points.push([x, y]); };
        case "setLineDash": return (d: number[]) => { dash = d; };
        case "stroke": return () => { marks.push({ op: "stroke", style: String(state.strokeStyle), dash: dash.length, points: [...points] }); };
        case "fill": return () => { marks.push({ op: "fill", style: String(state.fillStyle), dash: dash.length, points: [...points] }); };
        default: return () => {};
      }
    },
    set: (t, p, v) => { t[p as string] = v; return true; },
  }) as unknown as CanvasRenderingContext2D;
  const canvas = document.createElement("canvas");
  vi.spyOn(canvas, "getContext").mockReturnValue(ctx as never);
  Object.defineProperty(canvas, "clientWidth", { value: 600, configurable: true });
  Object.defineProperty(canvas, "clientHeight", { value: 400, configurable: true });
  canvas.getBoundingClientRect = () => ({ left: 0, top: 0, width: 600, height: 400, right: 600, bottom: 400, x: 0, y: 0, toJSON() {} });
  return { canvas, marks };
}

function slim(over: Partial<SlimRoom> = {}): SlimRoom {
  return {
    z: "Test Hamlet", t: null, h: "", x: 0, y: 0, l: 0, e: [], d: [], me: [], ch: 0, se: [],
    p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0,
    m: [], mb: [], g: [], gf: [], ...over,
  };
}

function corridor(over: Partial<SlimCorridor>): SlimCorridor {
  return { dir: "E", r: "manual", p: false, z: "Test Hamlet", x: 0, y: 1, l: 0, c: "e", ...over };
}

const RED = "#ff5d5d";
const STUB_GREEN = "rgba(47,138,82,.6)";

function paint(rooms: SlimRoom[], centre: SlimRoom): { renderer: MapRenderer; marks: Mark[]; centre: [number, number] } {
  const { canvas, marks } = recordingCanvas();
  const renderer = new MapRenderer(canvas);
  renderer.setZone("Test Hamlet", rooms);
  renderer.centerOn(centre.x, centre.y, centre.l);
  marks.length = 0;
  (renderer as unknown as { paint(): void }).paint();
  return { renderer, marks, centre: [300, 200] };
}

// A short segment that crosses the face: both ends sit to the east of the room
// centre and straddle its horizontal axis.
function redBarEast(marks: Mark[], cx: number, cy: number): boolean {
  return marks.some((m) => m.op === "stroke" && m.style === RED && m.points.length === 2 &&
    m.points.every(([x]) => x > cx + 5) && Math.sign(m.points[0][1] - cy) !== Math.sign(m.points[1][1] - cy));
}

function greenStubEast(marks: Mark[], cx: number, cy: number): boolean {
  return marks.some((m) => m.op === "stroke" && m.style === STUB_GREEN && m.points.length === 2 &&
    m.points[0][0] === cx && m.points[0][1] === cy && m.points[1][0] > cx && m.points[1][1] === cy);
}

describe("blocked corridor faces", () => {
  // Gate (0,0) and Mill (0,1) are grid neighbours; the map recorded an exact
  // corridor between them, and the player then marked it blocked both ways.
  const gate = () => slim({ h: "Gate", x: 0, y: 0, e: ["E"], co: [corridor({ dir: "E", x: 0, y: 1 })] });
  const mill = () => slim({ h: "Mill", x: 0, y: 1, e: ["W"], co: [corridor({ dir: "W", x: 0, y: 0 })] });

  it("treats a hand-blocked corridor like a hand-drawn negation", () => {
    expect(blockedFaceDirs(gate())).toEqual(["E"]);
    // Passable corridors and reconciliation tombstones are not walls.
    expect(blockedFaceDirs(slim({ co: [corridor({ p: true })] }))).toEqual([]);
    expect(blockedFaceDirs(slim({ co: [corridor({ r: "reconciled", p: false })] }))).toEqual([]);
    expect(blockedFaceDirs(slim({ mb: ["N"], co: [corridor({ dir: "E" })] }))).toEqual(["N", "E"]);
  });

  it("draws the wall instead of an open stub on the source room's face", () => {
    const g = gate();
    const { renderer, marks } = paint([g, mill()], g);
    expect(redBarEast(marks, 300, 200)).toBe(true);
    expect(greenStubEast(marks, 300, 200)).toBe(false);
    expect(renderer.paintRecord().walls).toContain("Test Hamlet:0,0,0:E");
  });

  it("paints the wall above the player's position ring", () => {
    const { canvas, marks } = recordingCanvas();
    const renderer = new MapRenderer(canvas);
    renderer.setZone("Test Hamlet", [gate(), mill()]);
    renderer.setMarker({ x: 0, y: 0, l: 0, color: "#4ade80" });
    renderer.centerOn(0, 0, 0);
    marks.length = 0;
    (renderer as unknown as { paint(): void }).paint();
    const ring = marks.findIndex((m) => m.style === "#4ade80");
    const wall = marks.findIndex((m) => m.op === "stroke" && m.style === RED);
    expect(ring).toBeGreaterThanOrEqual(0);
    expect(wall).toBeGreaterThan(ring);
  });

  it("shows the reverse face from the other room's side too", () => {
    const { renderer } = paint([gate(), mill()], gate());
    expect(renderer.paintRecord().walls).toEqual(["Test Hamlet:0,0,0:E", "Test Hamlet:0,1,0:W"]);
  });

  it("keeps the wall when the corridor carries a door", () => {
    const g = slim({ h: "Gate", e: ["E"], d: ["E"], co: [corridor({ dir: "E", door: true, open_cmd: "open gate" })] });
    const { marks } = paint([g, mill()], g);
    expect(redBarEast(marks, 300, 200)).toBe(true);
    expect(greenStubEast(marks, 300, 200)).toBe(false);
  });

  it("walls a corridor whose rooms the layout put far apart, without a passage line", () => {
    const g = slim({ h: "Gate", e: ["E"], co: [corridor({ dir: "E", x: 3, y: 3 })] });
    const far = slim({ h: "Tower", x: 3, y: 3, px: 0, py: 6 });
    const { marks, renderer } = paint([g, far], g);
    expect(redBarEast(marks, 300, 200)).toBe(true);
    expect(marks.some((m) => m.op === "stroke" && m.style === "rgba(47,138,82,.75)")).toBe(false);
    expect(renderer.paintRecord().walls).toEqual(["Test Hamlet:0,0,0:E"]);
  });

  it("leaves an open corridor and a reconciliation tombstone unwalled", () => {
    const open = slim({ h: "Gate", e: ["E"], co: [corridor({ dir: "E", p: true })] });
    expect(paint([open, mill()], open).renderer.paintRecord().walls).toEqual(["Test Hamlet:0,1,0:W"]);
    const tomb = slim({ h: "Gate", e: ["E"], co: [corridor({ dir: "E", r: "reconciled" })] });
    const res = paint([tomb, slim({ h: "Mill", x: 0, y: 1 })], tomb);
    expect(res.renderer.paintRecord().walls).toEqual([]);
    expect(greenStubEast(res.marks, 300, 200)).toBe(true);
  });

  it("counts a blocked vertical corridor in the corner badge", () => {
    expect(countVerticalMarks(slim({ co: [corridor({ dir: "D", x: 0, y: 0, l: -1 })] }))).toEqual({ total: 1, open: 0, blocked: 1 });
  });
});

describe("rooms sharing a screen cell", () => {
  it("marks every display cell that more than one room is drawn on", () => {
    // Quay is drawn on Mill's logical cell by a layout row; Mill has none.
    const quay = slim({ h: "Quay", x: 4, y: 4, px: 0, py: 1 });
    const mill = slim({ h: "Mill", x: 0, y: 1 });
    const gate = slim({ h: "Gate", x: 0, y: 0 });
    const { renderer, marks } = paint([gate, mill, quay], gate);
    expect(renderer.paintRecord().overlaps).toEqual(["Test Hamlet:0,1,0:2"]);
    // The marker is painted in the warning colour on that cell (east of centre).
    expect(marks.some((m) => m.style === RED && m.points.length === 0 && m.op === "stroke")).toBe(true);
  });

  it("follows a zone refresh and marks only the active floor", () => {
    const gate = slim({ h: "Gate" });
    const quay = slim({ h: "Quay", x: 4, y: 4, px: 0, py: 0 });
    const { renderer } = paint([gate, quay], gate);
    expect(renderer.paintRecord().overlaps).toEqual(["Test Hamlet:0,0,0:2"]);
    // The refresh moved the quay to a floor of its own: nothing overlaps now.
    renderer.replaceRooms([gate, slim({ h: "Quay", x: 4, y: 4, px: 0, py: 0, pl: 1 })]);
    (renderer as unknown as { paint(): void }).paint();
    expect(renderer.paintRecord().overlaps).toEqual([]);
    renderer.replaceRooms([gate, slim({ h: "Quay", l: 1, x: 4, y: 4, px: 0, py: 0, pl: 0 })]);
    (renderer as unknown as { paint(): void }).paint();
    expect(renderer.paintRecord().overlaps).toEqual(["Test Hamlet:0,0,0:2"]);
  });

  it("records nothing when every room has its own cell", () => {
    const { renderer } = paint([slim({ h: "Gate" }), slim({ h: "Mill", y: 1 })], slim());
    expect(renderer.paintRecord().overlaps).toEqual([]);
  });

  it("publishes the record to an opt-in page probe", () => {
    const probe: Record<string, unknown> = {};
    (globalThis as Record<string, unknown>).__rubymudMapProbe = probe;
    try {
      const g = slim({ h: "Gate", e: ["E"], co: [corridor({ dir: "E" })] });
      paint([g, slim({ h: "Mill", x: 0, y: 1 })], g);
      expect(probe.walls).toEqual(["Test Hamlet:0,0,0:E"]);
      expect(probe.overlaps).toEqual([]);
    } finally {
      delete (globalThis as Record<string, unknown>).__rubymudMapProbe;
    }
  });
});
