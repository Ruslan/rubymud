import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fetchMock = vi.fn();
vi.mock("../dom", () => ({
  fetchWithToken: (url: string, init?: RequestInit) => fetchMock(url, init),
}));

import { MapPaneController } from "./pane";
import { ActiveMapSetRefresh } from "./activeMapSetRefresh";
import type { PlayerPosition, SlimRoom } from "./types";

function jsonRes(body: unknown): Response {
  return { ok: true, json: async () => body, text: async () => JSON.stringify(body) } as unknown as Response;
}

function stubCanvas(): void {
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
    () =>
      new Proxy({}, { get: (t, p) => (p in t ? (t as never)[p] : () => {}) }) as unknown as CanvasRenderingContext2D,
  );
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

async function settle() {
  for (let i = 0; i < 8; i += 1) await new Promise((r) => setTimeout(r, 0));
}

function room(overrides: Partial<SlimRoom>): SlimRoom {
  return {
    z: "Mossy Den", t: 1, h: "room", x: 0, y: 0, l: 0, e: [], d: [], ch: 0, se: [],
    p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0, m: [], mb: [], g: [], gf: [],
    ...overrides,
  };
}

const playerInDen: PlayerPosition = {
  valid: true, confidence: "green", zone: "Mossy Den", x: 0, y: 0, l: 0, pendingMoves: 0,
};

// A page reload (F5) with a CONNECTED session: main.ts mounts the map pane
// before /api/sessions/{id}/active-map-set has answered (so the pane starts with
// "No active map set"), then ActiveMapSetRefresh reloads it, and the attach
// restore delivers a room_position while that reload's zone list is still in
// flight. Whatever order the replies land in, the zone list and the status must
// end up describing the active set.
describe("map pane load order after a reload with a connected session", () => {
  let pane: MapPaneController;
  let shown: number | null;
  let zonesReply: ReturnType<typeof deferred<Response>>;
  let zones: unknown[];
  let refresh: ActiveMapSetRefresh;

  beforeEach(() => {
    stubCanvas();
    fetchMock.mockReset();
    vi.stubGlobal("open", vi.fn());
    shown = null;
    zones = [{ zone: "Mossy Den", room_count: 1 }, { zone: "Quiet Ford", room_count: 3 }];
    zonesReply = deferred<Response>();
    fetchMock.mockImplementation(async (url: string) => {
      if (url === "/api/map-sets") return jsonRes([{ id: 5, name: "den" }]);
      if (url === "/api/map-sets/5/zones") return zonesReply.promise;
      if (url.includes("zone=Mossy%20Den")) return jsonRes([room({})]);
      if (url.startsWith("/api/rooms")) return jsonRes([]);
      return jsonRes({ seen: false });
    });
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => shown, locale: "en" });
    document.body.appendChild(pane.root);
    refresh = new ActiveMapSetRefresh(
      async () => 5,
      () => shown,
      (next) => { shown = next; },
      (preserveView) => void pane.reload({ preserveView: preserveView === true }),
    );
  });

  afterEach(() => {
    pane.dispose();
    pane.root.remove();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  const zoneSelect = () => pane.root.querySelector<HTMLSelectElement>(".map-pane__zone")!;
  const status = () => pane.root.querySelector(".map-pane__status-text")?.textContent ?? "";
  const shownZone = () => (pane as unknown as { currentZone: string }).currentZone;

  it("fills the zone list when the position lands before the zone list", async () => {
    await settle();
    expect(status()).toContain("No active map set");

    await refresh.refresh();
    await pane.onRoomPosition(playerInDen);
    await settle();
    zonesReply.resolve(jsonRes(zones));
    await settle();

    expect(Array.from(zoneSelect().options).map((o) => o.value)).toEqual(["Mossy Den", "Quiet Ford"]);
    expect(zoneSelect().value).toBe("Mossy Den");
    expect(shownZone()).toBe("Mossy Den");
    expect(status()).not.toContain("No active map set");
  });

  it("fills the zone list when the zone list lands before the position", async () => {
    await settle();
    await refresh.refresh();
    zonesReply.resolve(jsonRes(zones));
    await settle();
    await pane.onRoomPosition(playerInDen);
    await settle();

    expect(Array.from(zoneSelect().options).map((o) => o.value)).toEqual(["Mossy Den", "Quiet Ford"]);
    expect(zoneSelect().value).toBe("Mossy Den");
    expect(shownZone()).toBe("Mossy Den");
    expect(status()).not.toContain("No active map set");
  });

  it("a refresh's zone list still lands when a followed position moved the view meanwhile", async () => {
    await settle();
    await refresh.refresh();
    zonesReply.resolve(jsonRes(zones));
    await settle();
    await pane.onRoomPosition(playerInDen);
    await settle();

    // rooms_changed: the same set is refreshed; its list is slow, and the
    // player walks into the other zone before it answers.
    zonesReply = deferred<Response>();
    const refreshed = pane.refreshRooms();
    await pane.onRoomPosition({ ...playerInDen, zone: "Quiet Ford", x: 2 });
    await settle();
    zonesReply.resolve(jsonRes([{ zone: "Mossy Den", room_count: 1 }, { zone: "Quiet Ford", room_count: 4 }]));
    await refreshed;
    await settle();

    expect(Array.from(zoneSelect().options).map((o) => o.textContent)).toEqual(["Mossy Den (1)", "Quiet Ford (4)"]);
    expect(shownZone()).toBe("Quiet Ford");
    expect(zoneSelect().value).toBe("Quiet Ford");
  });

  it("an empty set still shows the anchored zone and clears the status", async () => {
    zones = [];
    await settle();
    await refresh.refresh();
    await pane.onRoomPosition(playerInDen);
    await settle();
    zonesReply.resolve(jsonRes(zones));
    await settle();

    expect(shownZone()).toBe("Mossy Den");
    expect(pane.root.querySelector<HTMLFormElement>(".map-pane__start")!.hidden).toBe(true);
    expect(status()).not.toContain("No active map set");
  });
});
