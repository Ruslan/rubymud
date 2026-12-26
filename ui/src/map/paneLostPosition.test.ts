import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fetchMock = vi.fn();
vi.mock("../dom", () => ({
  fetchWithToken: (url: string, init?: RequestInit) => fetchMock(url, init),
}));

import { MapPaneController } from "./pane";

function jsonRes(body: unknown): Response {
  return { ok: true, json: async () => body, text: async () => JSON.stringify(body) } as unknown as Response;
}

function stubCanvas(): void {
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
    () =>
      new Proxy({}, { get: (t, p) => (p in t ? (t as never)[p] : () => {}) }) as unknown as CanvasRenderingContext2D,
  );
}

async function settle() {
  for (let i = 0; i < 8; i += 1) await new Promise((r) => setTimeout(r, 0));
}

// A player who took a portal into an unmapped area on a map set that already
// has zones: the tracker is lost (red), so recording is refused everywhere. The
// pane offers to start a new zone with the live room, or to record it on an
// empty cell of an existing zone. Synthetic names.
describe("map pane when the position is lost on a non-empty map set", () => {
  let pane: MapPaneController;
  let calls: Array<{ url: string; body: unknown }>;

  beforeEach(() => {
    stubCanvas();
    fetchMock.mockReset();
    calls = [];
    fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
      if (url === "/api/map-sets/9/zones") return jsonRes([{ zone: "Meadow", room_count: 1 }]);
      if (url.startsWith("/api/rooms")) return jsonRes([{ z: "Meadow", t: null, h: "A Meadow", x: 0, y: 0, l: 0, e: ["N"], d: [], me: [], ch: 1, p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0, se: [], m: [], mb: [], g: [], gf: [] }]);
      if (url === "/api/sessions/7/map-anchor") {
        calls.push({ url, body: JSON.parse(String(init?.body)) });
        return jsonRes({ ok: true, exact: false });
      }
      if (url === "/api/sessions/7/map-record-room") {
        calls.push({ url, body: JSON.parse(String(init?.body)) });
        return jsonRes({ applied: true, created: true });
      }
      if (url.endsWith("/map-live-room")) return jsonRes({ seen: false });
      return jsonRes({});
    });
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => 9, locale: "en" });
    // A text-mode room format other than RMUD (Alter Aeon without kxwt).
    pane.setMapperFormat("builtin:alter-aeon");
    document.body.appendChild(pane.root);
  });

  afterEach(() => {
    pane.dispose();
    pane.root.remove();
    vi.restoreAllMocks();
  });

  function lost(): HTMLFormElement {
    return pane.root.querySelector<HTMLFormElement>(".map-pane__lost")!;
  }

  it("offers a new zone for the live room and records it as that zone's first room", async () => {
    await settle();
    expect(lost().hidden).toBe(true);
    await pane.onRoomPosition({ valid: false, zone: "", x: 0, y: 0, l: 0, confidence: "red", pendingMoves: 0 } as never);
    pane.onRoomEvent({ hint: "Inside a Hollow Stump", desc: "Dry leaves.", exits: "up" });
    await settle();
    expect(lost().hidden).toBe(false);
    expect(lost().textContent).toContain("Inside a Hollow Stump");
    const zone = lost().querySelector<HTMLInputElement>(".map-pane__lost-zone")!;
    zone.value = "Meadow";
    lost().querySelector<HTMLButtonElement>("button")!.click();
    await settle();
    expect(calls).toEqual([]);
    expect(pane.root.querySelector(".map-pane__status-text")?.textContent).toContain('Zone "Meadow" already exists');
    zone.value = " Stump Hollow ";
    lost().querySelector<HTMLButtonElement>("button")!.click();
    await settle();
    expect(calls).toEqual([
      { url: "/api/sessions/7/map-anchor", body: { zone: "Stump Hollow", x: 0, y: 0, l: 0 } },
      { url: "/api/sessions/7/map-record-room", body: { zone: "Stump Hollow", x: 0, y: 0, l: 0 } },
    ]);
  });

  it("is not offered while the position is known, or without a live room", async () => {
    await settle();
    await pane.onRoomPosition({ valid: false, zone: "", x: 0, y: 0, l: 0, confidence: "red", pendingMoves: 0 } as never);
    await settle();
    expect(lost().hidden).toBe(true);
    pane.onRoomEvent({ hint: "Inside a Hollow Stump", desc: "Dry leaves.", exits: "up" });
    await settle();
    expect(lost().hidden).toBe(false);
    await pane.onRoomPosition({ valid: true, zone: "Meadow", x: 0, y: 0, l: 0, confidence: "green", pendingMoves: 0 } as never);
    await settle();
    expect(lost().hidden).toBe(true);
  });

  it("offers them for Alter Aeon and custom formats", async () => {
    for (const format of ["builtin:alter-aeon", "db:12"]) {
      pane.setMapperFormat(format);
      await pane.onRoomPosition({ valid: true, zone: "Meadow", x: 0, y: 0, l: 0, confidence: "red", pendingMoves: 0 } as never);
      pane.onRoomEvent({ hint: "Inside a Hollow Stump", desc: "Dry leaves.", exits: "up" });
      await settle();
      expect(lost().hidden, format).toBe(false);
    }
  });

  it("offers neither on RMUD or diku-en, nor before the room format is known", async () => {
    for (const format of ["builtin:rmud", "builtin:diku-en", ""]) {
      pane.setMapperFormat(format);
      await pane.onRoomPosition({ valid: true, zone: "Meadow", x: 0, y: 0, l: 0, confidence: "red", pendingMoves: 0 } as never);
      pane.onRoomEvent({ hint: "Inside a Hollow Stump", desc: "Dry leaves.", exits: "up" });
      await settle();
      expect(lost().hidden, format).toBe(true);
      (pane as unknown as { openCellMenu: (c: unknown, r: unknown, x: number, y: number, o: unknown) => void })
        .openCellMenu({ z: "Meadow", x: 3, y: 1, l: 0 }, null, 10, 10, { empty: true });
      const item = [...document.querySelectorAll<HTMLButtonElement>(".map-cell-menu button")]
        .find((b) => b.textContent?.includes("Record the live room here"));
      expect(item, format).toBeUndefined();
    }
  });

  it("records the live room on an empty cell of an existing zone from its cell menu", async () => {
    await settle();
    await pane.onRoomPosition({ valid: true, zone: "Meadow", x: 0, y: 0, l: 0, confidence: "red", pendingMoves: 0 } as never);
    pane.onRoomEvent({ hint: "Inside a Hollow Stump", desc: "Dry leaves.", exits: "up" });
    await settle();
    (pane as unknown as { openCellMenu: (c: unknown, r: unknown, x: number, y: number, o: unknown) => void })
      .openCellMenu({ z: "Meadow", x: 3, y: 1, l: 0 }, null, 10, 10, { empty: true });
    const item = [...document.querySelectorAll<HTMLButtonElement>(".map-cell-menu button")]
      .find((b) => b.textContent?.includes("Record the live room here"));
    expect(item).toBeTruthy();
    item!.click();
    await settle();
    expect(calls).toEqual([
      { url: "/api/sessions/7/map-anchor", body: { zone: "Meadow", x: 3, y: 1, l: 0 } },
      { url: "/api/sessions/7/map-record-room", body: { zone: "Meadow", x: 3, y: 1, l: 0 } },
    ]);
  });
});
