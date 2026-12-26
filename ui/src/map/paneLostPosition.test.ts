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
  let zones: string[];

  beforeEach(() => {
    stubCanvas();
    fetchMock.mockReset();
    calls = [];
    zones = ["Meadow"];
    fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
      if (url === "/api/map-sets/9/zones") return jsonRes(zones.map((zone) => ({ zone, room_count: 1 })));
      if (url.startsWith("/api/rooms")) return jsonRes([{ z: new URL(url, "http://x").searchParams.get("zone"), t: null, h: "A Meadow", x: 0, y: 0, l: 0, e: ["N"], d: [], me: [], ch: 1, p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0, se: [], m: [], mb: [], g: [], gf: [] }]);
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
  // The renderer's empty-cell hit, as a real click on the canvas reports it.
  function clickEmpty(cell: { x: number; y: number; l: number }): void {
    (pane as unknown as { renderer: { onEmptyCellClick?: (c: typeof cell, x: number, y: number) => void } })
      .renderer.onEmptyCellClick?.(cell, 10, 10);
  }
  function recordHere(): HTMLButtonElement | undefined {
    return [...document.querySelectorAll<HTMLButtonElement>(".map-cell-menu button")]
      .find((b) => b.textContent?.includes("Record the live room here"));
  }
  const shownZone = () => (pane as unknown as { currentZone: string }).currentZone;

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
      clickEmpty({ x: 1, y: 0, l: 0 });
      expect(recordHere(), format).toBeUndefined();
    }
  });

  it("records the live room on any empty cell of an existing zone from its cell menu", async () => {
    await settle();
    // A far empty cell, not next to the last (red) position.
    await pane.onRoomPosition({ valid: true, zone: "Meadow", x: 0, y: 0, l: 0, confidence: "red", pendingMoves: 0 } as never);
    pane.onRoomEvent({ hint: "Inside a Hollow Stump", desc: "Dry leaves.", exits: "up" });
    await settle();
    clickEmpty({ x: 3, y: 1, l: 0 });
    const item = recordHere();
    expect(item).toBeTruthy();
    item!.click();
    await settle();
    expect(calls).toEqual([
      { url: "/api/sessions/7/map-anchor", body: { zone: "Meadow", x: 3, y: 1, l: 0 } },
      { url: "/api/sessions/7/map-record-room", body: { zone: "Meadow", x: 3, y: 1, l: 0 } },
    ]);
  });

  it("keeps a far empty cell inert while the position is known", async () => {
    await settle();
    await pane.onRoomPosition({ valid: true, zone: "Meadow", x: 0, y: 0, l: 0, confidence: "green", pendingMoves: 0 } as never);
    pane.onRoomEvent({ hint: "A Meadow", desc: "Grass.", exits: "north" });
    await settle();
    clickEmpty({ x: 3, y: 1, l: 0 });
    expect(document.querySelector(".map-cell-menu")).toBeNull();
  });

  // The status line and the banner stack in one dock instead of overlapping.
  it("stacks the status line with the banner", async () => {
    await settle();
    await pane.onRoomPosition({ valid: false, zone: "", x: 0, y: 0, l: 0, confidence: "red", pendingMoves: 0 } as never);
    pane.onRoomEvent({ hint: "Inside a Hollow Stump", desc: "Dry leaves.", exits: "up" });
    await settle();
    const status = pane.root.querySelector<HTMLElement>(".map-pane__status")!;
    expect(lost().hidden).toBe(false);
    expect(status.parentElement).toBe(lost().parentElement);
    expect(status.parentElement?.classList.contains("map-pane__dock")).toBe(true);
  });

  // «New zone here»: the player is anchored in a zone the pane's list does not
  // know yet; the refresh after its first room brings it, and the map follows.
  it("follows the player into the zone New zone here created", async () => {
    await settle();
    expect(shownZone()).toBe("Meadow");
    await pane.onRoomPosition({ valid: false, zone: "", x: 0, y: 0, l: 0, confidence: "red", pendingMoves: 0 } as never);
    pane.onRoomEvent({ hint: "Inside a Hollow Stump", desc: "Dry leaves.", exits: "up" });
    await settle();
    lost().querySelector<HTMLInputElement>(".map-pane__lost-zone")!.value = "Stump Hollow";
    lost().querySelector<HTMLButtonElement>("button")!.click();
    await settle();
    // The anchor's position comes first, the zone list does not have it yet.
    await pane.onRoomPosition({ valid: true, zone: "Stump Hollow", x: 0, y: 0, l: 0, confidence: "green", pendingMoves: 0 } as never);
    await settle();
    expect(shownZone()).toBe("Meadow");
    zones = ["Meadow", "Stump Hollow"];
    await pane.refreshRooms(); // rooms_changed of the recorded room
    await settle();
    expect(shownZone()).toBe("Stump Hollow");
  });

  // A kxwt area zone appears the same way; with follow off the view stays.
  it("follows into a newly created zone only while following", async () => {
    await settle();
    const follow = pane.root.querySelector<HTMLInputElement>(".map-pane__follow input")!;
    follow.checked = false;
    await pane.onRoomPosition({ valid: true, zone: "Copper Area", x: 0, y: 0, l: 0, confidence: "green", pendingMoves: 0 } as never);
    zones = ["Meadow", "Copper Area"];
    await pane.refreshRooms();
    await settle();
    expect(shownZone()).toBe("Meadow");
    follow.checked = true;
    await pane.onRoomPosition({ valid: true, zone: "Tin Area", x: 0, y: 0, l: 0, confidence: "green", pendingMoves: 0 } as never);
    zones = ["Meadow", "Copper Area", "Tin Area"];
    await pane.refreshRooms();
    await settle();
    expect(shownZone()).toBe("Tin Area");
  });
});
