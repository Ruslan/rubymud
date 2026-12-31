import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fetchMock = vi.fn();
vi.mock("../dom", () => ({
  fetchWithToken: (url: string, init?: RequestInit) => fetchMock(url, init),
}));

import { MapPaneController } from "./pane";
import { MapRenderer } from "./renderer";
import type { SlimRoom } from "./types";

// «Add room…» in the map pane: the cell-menu item on a real room (never on a
// corridor cell), the dialog's preview cells on the canvas, the status line
// with the undo hint, and the placeholder's dashed square and tooltip. Room
// and zone names are invented.

function res(body: unknown): Response {
  return new Response(JSON.stringify(body), { status: 200 });
}

function stubCanvas(): void {
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
    () => new Proxy({}, { get: (t, p) => (p in t ? (t as never)[p] : () => {}) }) as unknown as CanvasRenderingContext2D,
  );
}

const porch: SlimRoom = {
  z: "Alpha", t: 1, h: "Sandy Porch", x: 0, y: 0, l: 0, e: ["N"], d: [], ch: 1, se: [],
  p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0, m: [], mb: [], g: [], gf: [],
};
const pipe: SlimRoom = { ...porch, h: "", x: 5, p: true, ch: 3, e: [] };
const placeholder: SlimRoom = { ...porch, h: "", x: 3, e: ["N"], ph: true };

type Internal = {
  mapSetID: number;
  currentZone: string;
  renderer: MapRenderer & { onRoomClick?: (r: SlimRoom, x: number, y: number) => void; onLevelChange?: () => void };
  showTip(room: SlimRoom | null, x: number, y: number): void;
};

describe("map pane «Add room…»", () => {
  let pane: MapPaneController;

  beforeEach(() => {
    stubCanvas();
    fetchMock.mockReset();
    fetchMock.mockImplementation((url: string, init?: RequestInit) => {
      if (url.includes("map-room-add")) {
        const body = JSON.parse(String(init?.body ?? "{}"));
        if (body.dry_run) return Promise.resolve(res({ directions: ["N", "S", "E", "W", "U", "D"], revision: 2, max_length: 30 }));
        return Promise.resolve(res({ created: true, set_id: 1, target: { zone: "Alpha", x: 3, y: 0, l: 0 }, pipes: [{}, {}], source_exit_added: true, hidden_exit: false }));
      }
      if (url.includes("zone=Alpha")) return Promise.resolve(res([porch, pipe]));
      if (url.includes("zone=Beta")) return Promise.resolve(res([]));
      return Promise.resolve(res({ seen: false }));
    });
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => null });
    document.body.appendChild(pane.root);
    const internal = pane as unknown as Internal;
    internal.mapSetID = 1;
    internal.currentZone = "Alpha";
    internal.renderer.setZone("Alpha", [porch, pipe]);
  });

  afterEach(() => {
    pane.dispose();
    pane.root.remove();
    vi.restoreAllMocks();
  });

  const internal = (): Internal => pane as unknown as Internal;
  const click = (r: SlimRoom): void => internal().renderer.onRoomClick?.(r, 100, 120);
  const settle = async (): Promise<void> => {
    for (let i = 0; i < 6; i++) await new Promise((resolve) => setTimeout(resolve, 0));
  };
  const paintRecord = () => {
    (internal().renderer as unknown as { paint(): void }).paint();
    return internal().renderer.paintRecord();
  };

  it("offers the item on a real room only", () => {
    click(porch);
    const item = pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__add-room");
    expect(item?.textContent).toBe("Add room…");
    click(pipe);
    expect(pane.root.querySelector(".map-cell-menu__add-room")).toBeNull();
  });

  it("previews the passage on the canvas and reports the outcome with the undo hint", async () => {
    click(porch);
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__add-room")!.click();
    await settle();
    const dialog = pane.root.querySelector<HTMLDialogElement>(".map-add-room")!;
    expect(dialog).not.toBeNull();
    expect(paintRecord().previews).toEqual(["-1,0,0:room"]);
    const dir = dialog.querySelector<HTMLSelectElement>(".map-add-room__dir")!;
    dir.value = "S";
    dir.dispatchEvent(new Event("change", { bubbles: true }));
    expect(paintRecord().previews).toEqual(["1,0,0:room"]);
    const length = dialog.querySelector<HTMLInputElement>(".map-add-room__length")!;
    length.value = "3";
    length.dispatchEvent(new Event("input", { bubbles: true }));
    expect(paintRecord().previews).toEqual(["1,0,0:pipe", "2,0,0:pipe", "3,0,0:room"]);
    // Through the corridor cell at x=5: blocked, drawn red.
    length.value = "6";
    length.dispatchEvent(new Event("input", { bubbles: true }));
    expect(paintRecord().previews).toContain("5,0,0:pipe:blocked");
    expect(dialog.querySelector(".map-add-room__preview")!.textContent).toBe("Blocked: (5,0,0) already holds a room");
    length.value = "3";
    length.dispatchEvent(new Event("input", { bubbles: true }));
    dialog.querySelector<HTMLButtonElement>(".map-add-room__submit")!.click();
    await settle();
    const write = fetchMock.mock.calls.find(([url, init]) => String(url).includes("map-room-add") && !JSON.parse(String(init?.body)).dry_run)!;
    expect(JSON.parse(String(write[1].body))).toMatchObject({ zone: "Alpha", x: 0, y: 0, l: 0, dir: "S", length: 3, expected_revision: 2 });
    expect(pane.root.querySelector(".map-add-room")).toBeNull();
    expect(paintRecord().previews).toEqual([]);
    expect(pane.root.querySelector(".map-pane__status-text")!.textContent)
      .toBe("Room added at (3,0,0) with a corridor of 2 cells; Undo is in the cell menu");
  });

  it("closes the dialog and its preview when the floor, the zone, the language or the map set changes", async () => {
    const open = async () => {
      click(porch);
      pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__add-room")!.click();
      await settle();
      expect(pane.root.querySelector(".map-add-room")).not.toBeNull();
      expect(paintRecord().previews.length).toBeGreaterThan(0);
    };
    const closed = () => {
      expect(pane.root.querySelector(".map-add-room")).toBeNull();
      expect(paintRecord().previews).toEqual([]);
    };
    const pane_ = internal() as unknown as Internal & {
      loadMapSet(opts: { mapSetID?: number }): Promise<void>;
      showZone(zone: string, opts: { resetView: boolean }): Promise<unknown>;
    };
    await open();
    internal().renderer.onLevelChange?.();
    closed();
    await open();
    const shown = pane_.showZone("Beta", { resetView: true });
    closed();
    await shown;
    internal().currentZone = "Alpha";
    internal().renderer.setZone("Alpha", [porch, pipe]);
    await open();
    pane.setLocale("ru");
    closed();
    pane.setLocale("en");
    await open();
    void pane_.loadMapSet({ mapSetID: 99 });
    closed();
  });

  it("draws a placeholder dashed and says how to fill it in the tooltip", () => {
    internal().renderer.setZone("Alpha", [porch, pipe, placeholder]);
    expect(paintRecord().placeholders).toEqual(["Alpha:3,0,0"]);
    internal().showTip(placeholder, 10, 10);
    const tip = pane.root.querySelector(".map-pane__tip")!;
    expect(tip.textContent).toContain("(unnamed)");
    expect(tip.querySelector(".map-tip__placeholder")!.textContent).toContain("Placeholder — not confirmed yet");
    internal().showTip(porch, 10, 10);
    expect(tip.querySelector(".map-tip__placeholder")).toBeNull();
  });
});
