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
  id: 11, z: "Alpha", t: 1, h: "Stone Gate", x: 0, y: 0, l: 0, e: ["S"], d: [], ch: 2, se: [],
  p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0, m: [], mb: [], g: ["S"], gf: [],
};
const hall: SlimRoom = { ...gate, id: 12, t: 2, h: "Long Hall", x: 1, e: ["N"], g: ["N"] };
const lone: SlimRoom = { ...gate, id: 13, t: 3, h: "Lone Hut", x: 0, y: 5, e: [], g: [] };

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

  // After a shift (here: another tab's, seen as rooms_changed) Long Hall stands
  // three cells further south and Lone Hut at its old cell.
  const afterShift = (): void => {
    const moved = [gate, { ...hall, x: 4 }, { ...lone, x: 1, y: 0 }];
    (pane as unknown as { config: { getActiveMapSetID: () => number } }).config.getActiveMapSetID = () => 1;
    fetchMock.mockImplementation((url: string) => {
      if (url.includes("/zones")) return Promise.resolve(res([{ zone: "Alpha", room_count: 3 }]));
      if (url.includes("zone=Alpha")) return Promise.resolve(res(moved));
      if (url.includes("map-bookmarks")) return Promise.resolve(res({ bookmarks: [] }));
      if (url.includes("map-cell-knowledge")) return Promise.resolve(res({ annotation: null, inhabitants: [], next_cursor: null }));
      return Promise.resolve(res({ seen: false }));
    });
  };

  it("closes the route card and the Knowledge window whose room left its cell, and reloads the bookmarks", async () => {
    const p = pane as unknown as {
      openRouteCard(t: { zone: string; x: number; y: number; l: number; name: string }): void;
      openKnowledge(cell: { z: string; x: number; y: number; l: number }, room: SlimRoom | null): void;
      zoneCache: Map<string, SlimRoom[]>;
    };
    p.zoneCache.set("Alpha", [gate, hall, lone]);
    p.openRouteCard({ zone: "Alpha", x: 1, y: 0, l: 0, name: "Long Hall" });
    p.openKnowledge({ z: "Alpha", x: 1, y: 0, l: 0 }, hall);
    await settle();
    expect(pane.root.querySelector(".map-route-card")).not.toBeNull();
    expect(document.querySelector(".map-knowledge-dialog")).not.toBeNull();
    [...pane.root.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.title === "Bookmarks")!.click();
    await settle();
    afterShift();
    const bookmarkReads = () => fetchMock.mock.calls.filter(([url]) => String(url).includes("map-bookmarks")).length;
    const readsBefore = bookmarkReads();
    await pane.refreshRooms();
    await settle();
    expect(pane.root.querySelector(".map-route-card")).toBeNull();
    expect(document.querySelector(".map-knowledge-dialog")).toBeNull();
    expect(pane.root.querySelector(".map-pane__status-text")!.textContent)
      .toBe("The Knowledge window closed: its room is no longer in that cell. The route card closed: its room is no longer in that cell.");
    expect(bookmarkReads()).toBe(readsBefore + 1);
  });

  // «Обновить комнату» renames Long Hall in place (another name and tag, the
  // same room): neither window may say its room left.
  it("keeps the route card and the Knowledge window of a room renamed in place", async () => {
    const p = pane as unknown as {
      openRouteCard(t: { zone: string; x: number; y: number; l: number; name: string }): void;
      openKnowledge(cell: { z: string; x: number; y: number; l: number }, room: SlimRoom | null): void;
      zoneCache: Map<string, SlimRoom[]>;
    };
    p.zoneCache.set("Alpha", [gate, hall, lone]);
    p.openRouteCard({ zone: "Alpha", x: 1, y: 0, l: 0, name: "Long Hall" });
    p.openKnowledge({ z: "Alpha", x: 1, y: 0, l: 0 }, hall);
    await settle();
    afterShift();
    const renamed = [gate, { ...hall, h: "Grand Hall", t: 7 }, lone];
    const route = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation((url: string, init?: RequestInit) =>
      url.includes("zone=Alpha") ? Promise.resolve(res(renamed)) : route(url, init));
    await pane.refreshRooms();
    await settle();
    expect(pane.root.querySelector(".map-route-card")).not.toBeNull();
    expect(document.querySelector(".map-knowledge-dialog")).not.toBeNull();
    expect(pane.root.querySelector(".map-pane__status-text")?.textContent ?? "").not.toContain("no longer in that cell");
  });

  // A fork renumbers rooms: the Knowledge window that follows one takes its
  // room's id there again, so a later rename is still the same room.
  it("binds the Knowledge window's room id again after following a fork", async () => {
    const p = pane as unknown as {
      openKnowledge(cell: { z: string; x: number; y: number; l: number }, room: SlimRoom | null): void;
      zoneCache: Map<string, SlimRoom[]>;
      knowledgeDialog: { rebindMapSet(id: number): void; openRoom(): { roomID?: number; mapSetID: number } | null };
      config: { getActiveMapSetID: () => number };
    };
    p.zoneCache.set("Alpha", [gate, hall, lone]);
    p.openKnowledge({ z: "Alpha", x: 1, y: 0, l: 0 }, hall);
    await settle();
    expect(p.knowledgeDialog.openRoom()?.roomID).toBe(12);
    afterShift();
    internal().mapSetID = 2;
    p.config.getActiveMapSetID = () => 2;
    p.knowledgeDialog.rebindMapSet(2);
    expect(p.knowledgeDialog.openRoom()?.roomID).toBeUndefined();
    const forked = [{ ...gate, id: 21 }, { ...hall, id: 22 }, { ...lone, id: 23 }];
    const route = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation((url: string, init?: RequestInit) =>
      url.includes("zone=Alpha") ? Promise.resolve(res(forked)) : route(url, init));
    await pane.refreshRooms();
    await settle();
    expect(p.knowledgeDialog.openRoom()).toMatchObject({ mapSetID: 2, roomID: 22 });
    fetchMock.mockImplementation((url: string, init?: RequestInit) =>
      url.includes("zone=Alpha") ? Promise.resolve(res([forked[0], { ...forked[1], h: "Grand Hall" }, forked[2]])) : route(url, init));
    await pane.refreshRooms();
    await settle();
    expect(document.querySelector(".map-knowledge-dialog")).not.toBeNull();
  });

  it("keeps the route card of a room that stayed and asks for the route again", async () => {
    const p = pane as unknown as { openRouteCard(t: { zone: string; x: number; y: number; l: number; name: string }): void; zoneCache: Map<string, SlimRoom[]> };
    p.zoneCache.set("Alpha", [gate, hall, lone]);
    p.openRouteCard({ zone: "Alpha", x: 0, y: 0, l: 0, name: "Stone Gate" });
    await settle();
    afterShift();
    const before = fetchMock.mock.calls.filter(([url]) => String(url).includes("map-path")).length;
    await pane.refreshRooms();
    await settle();
    expect(pane.root.querySelector(".map-route-card")).not.toBeNull();
    expect(fetchMock.mock.calls.filter(([url]) => String(url).includes("map-path")).length).toBe(before + 1);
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
