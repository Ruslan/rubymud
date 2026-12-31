import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fetchMock = vi.fn();
vi.mock("../dom", () => ({
  fetchWithToken: (url: string, init?: RequestInit) => fetchMock(url, init),
}));

import { MapPaneController } from "./pane";
import { MapRenderer } from "./renderer";
import type { SlimRoom } from "./types";

// «Удлинить проход…» in the cell menu and «Сдвинуть…» in the zone manager:
// the preview cells on the canvas, the write and the status line with the undo
// hint. Room and zone names are invented.

function res(body: unknown): Response {
  return new Response(JSON.stringify(body), { status: 200 });
}

function stubCanvas(): void {
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
    () => new Proxy({}, { get: (t, p) => (p in t ? (t as never)[p] : () => {}) }) as unknown as CanvasRenderingContext2D,
  );
}

const gate: SlimRoom = {
  z: "Alpha", t: 1, h: "Stone Gate", x: 0, y: 0, l: 0, e: ["S"], d: [], ch: 2, se: [],
  p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0, m: [], mb: [], g: ["S"], gf: [],
};
const hall: SlimRoom = { ...gate, t: 2, h: "Long Hall", x: 1, e: ["N"], g: ["N"] };
const lone: SlimRoom = { ...gate, t: 3, h: "Lone Hut", x: 0, y: 5, e: [], g: [] };

const plan = (dry: boolean) => ({
  ok: true, revision: dry ? 3 : 4, zone: "Alpha", dir: "S", k: 2,
  moved: [{ x: 1, y: 0, l: 0 }], pipes: [{ x: 1, y: 0, l: 0 }, { x: 2, y: 0, l: 0 }],
  passages: [{ stay: { x: 0, y: 0, l: 0 }, moved: { x: 1, y: 0, l: 0 }, dir: "S" }],
  annotations: 0, inhabitants: 0, layouts: 0, portals: 0, ...(dry ? {} : { shifted: true, set_id: 1 }),
});

type Internal = {
  mapSetID: number;
  currentZone: string;
  renderer: MapRenderer & { onRoomClick?: (r: SlimRoom, x: number, y: number) => void; onSelectionChange?: (c: { x: number; y: number; l: number }[]) => void };
};

describe("map pane «Stretch passage…» and «Shift…»", () => {
  let pane: MapPaneController;

  beforeEach(() => {
    stubCanvas();
    fetchMock.mockReset();
    fetchMock.mockImplementation((url: string, init?: RequestInit) => {
      if (url.includes("map-rooms-shift")) {
        const body = JSON.parse(String(init?.body ?? "{}"));
        return Promise.resolve(res(plan(!!body.dry_run)));
      }
      if (url.includes("zone=Alpha")) return Promise.resolve(res([gate, hall, lone]));
      return Promise.resolve(res({ seen: false }));
    });
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => null });
    document.body.appendChild(pane.root);
    const internal = pane as unknown as Internal;
    internal.mapSetID = 1;
    internal.currentZone = "Alpha";
    internal.renderer.setZone("Alpha", [gate, hall, lone]);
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
  const shifts = () => {
    (internal().renderer as unknown as { paint(): void }).paint();
    return internal().renderer.paintRecord().shifts;
  };
  const writes = () => fetchMock.mock.calls
    .filter(([url]) => String(url).includes("map-rooms-shift"))
    .map(([, init]) => JSON.parse(String(init?.body)));

  it("offers the cell-menu item for a room with a passage, disabled with the reason without one", () => {
    click(gate);
    const item = pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__stretch")!;
    expect(item.textContent).toBe("Stretch passage…");
    expect(item.disabled).toBe(false);
    click(lone);
    const none = pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__stretch")!;
    expect(none.disabled).toBe(true);
    expect(none.title).toBe("No passage north, south, east or west to a neighbouring room");
  });

  it("stretches from the cell menu: preview on the canvas, write, status with the undo hint", async () => {
    click(gate);
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__stretch")!.click();
    await settle();
    const dialog = pane.root.querySelector<HTMLDialogElement>(".map-shift")!;
    expect(dialog).not.toBeNull();
    expect([...dialog.querySelectorAll<HTMLOptionElement>(".map-shift__dir option")].map((o) => o.value)).toEqual(["S"]);
    expect(writes()[0]).toEqual({ zone: "Alpha", dir: "S", k: 1, from: { x: 0, y: 0, l: 0 }, dry_run: true });
    expect(shifts()).toEqual(["1,0,0:pipe", "2,0,0:pipe", "3,0,0:room"]);
    dialog.querySelector<HTMLButtonElement>(".map-shift__submit")!.click();
    await settle();
    expect(writes()[1]).toEqual({ zone: "Alpha", dir: "S", k: 1, from: { x: 0, y: 0, l: 0 }, expected_revision: 3 });
    expect(pane.root.querySelector(".map-shift")).toBeNull();
    expect(shifts()).toEqual([]);
    expect(pane.root.querySelector(".map-pane__status-text")!.textContent)
      .toBe("Shifted 1 room by 2 cells south; new corridor: 2 cells; Undo is in the cell menu");
  });

  it("names rooms that move on another floor in the summary", async () => {
    fetchMock.mockImplementation((url: string) => {
      if (url.includes("map-rooms-shift")) return Promise.resolve(res({ ...plan(true), moved: [{ x: 1, y: 0, l: 0 }, { x: 1, y: 0, l: 1 }] }));
      return Promise.resolve(res({ seen: false }));
    });
    click(gate);
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__stretch")!.click();
    await settle();
    expect(pane.root.querySelector(".map-shift__summary")!.textContent)
      .toBe("Shift: 1 room by 2 cells south; also 1 room on level 1, not shown on this floor; stretched: 1 passage, new corridor: 2 cells");
  });

  it("closes the dialog and clears its preview when the floor changes, without moving the focus", async () => {
    click(gate);
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__stretch")!.click();
    await settle();
    expect(pane.root.querySelector(".map-shift")).not.toBeNull();
    expect(shifts()).not.toEqual([]);
    const outside = document.createElement("button");
    document.body.appendChild(outside);
    outside.focus();
    (internal().renderer as unknown as { onLevelChange?: () => void }).onLevelChange?.();
    expect(pane.root.querySelector(".map-shift")).toBeNull();
    expect(shifts()).toEqual([]);
    expect(document.activeElement).toBe(outside);
    outside.remove();
  });

  it("shifts the selected rooms from the zone manager next to «Move to zone…»", async () => {
    const manager = [...pane.root.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.title === "Zone manager")!;
    manager.click();
    const popover = pane.root.querySelector(".map-pane__manager-popover")!;
    const buttons = [...popover.querySelectorAll<HTMLButtonElement>(".map-pane__zone-command")].map((b) => b.textContent);
    expect(buttons).toEqual(["Move to zone…", "Shift…", "Rename zone…"]);
    const shift = popover.querySelector<HTMLButtonElement>(".map-pane__shift-command")!;
    expect(shift.disabled).toBe(true); // nothing selected yet
    internal().renderer.onSelectionChange?.([{ x: 1, y: 0, l: 0 }]);
    expect(shift.disabled).toBe(false);
    shift.click();
    await settle();
    expect(pane.root.querySelector(".map-pane__manager-popover")).toBeNull();
    const dialog = pane.root.querySelector<HTMLDialogElement>(".map-shift")!;
    expect([...dialog.querySelectorAll<HTMLOptionElement>(".map-shift__dir option")].map((o) => o.value)).toEqual(["N", "S", "E", "W"]);
    expect(writes()[0]).toEqual({ zone: "Alpha", dir: "N", k: 1, rooms: [{ x: 1, y: 0, l: 0 }], dry_run: true });
    dialog.querySelector<HTMLButtonElement>(".map-shift__submit")!.click();
    await settle();
    expect(writes()[1]).toMatchObject({ rooms: [{ x: 1, y: 0, l: 0 }], expected_revision: 3 });
    // The selection named the old cells: it is gone after the shift.
    expect(shift.disabled).toBe(true);
    expect(pane.root.querySelector(".map-pane__status-text")!.textContent).toContain("Undo is in the cell menu");
  });
});
