import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fetchMock = vi.fn();
vi.mock("../dom", () => ({
  fetchWithToken: (url: string, init?: RequestInit) => fetchMock(url, init),
}));

import { MapPaneController } from "./pane";
import type { SlimRoom } from "./geometry";

function jsonRes(body: unknown): Response {
  return { ok: true, json: async () => body, text: async () => JSON.stringify(body) } as unknown as Response;
}

async function settle() {
  for (let i = 0; i < 8; i += 1) await new Promise((r) => setTimeout(r, 0));
}

function room(zone: string, h: string, l: number): SlimRoom {
  return { z: zone, t: null, h, x: 0, y: 0, l, e: ["N"], d: [], me: [], ch: 1, p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0, se: [], m: [], mb: [], g: [], gf: [] } as unknown as SlimRoom;
}

// The hover tip names the room under a still pointer. When the map moves the
// rooms away by itself (follow into another zone or floor), the tip of the old
// view must not stay over the new one. Synthetic names.
describe("map pane hover tip on a zone or floor switch", () => {
  let pane: MapPaneController;
  let zones: string[];

  beforeEach(() => {
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
      () =>
        new Proxy({}, { get: (t, p) => (p in t ? (t as never)[p] : () => {}) }) as unknown as CanvasRenderingContext2D,
    );
    fetchMock.mockReset();
    zones = ["Meadow"];
    fetchMock.mockImplementation(async (url: string) => {
      if (url === "/api/map-sets/9/zones") return jsonRes(zones.map((zone) => ({ zone, room_count: 2 })));
      if (url.startsWith("/api/rooms")) {
        const zone = new URL(url, "http://x").searchParams.get("zone")!;
        return jsonRes([room(zone, "A Low Room", 0), room(zone, "A High Room", 1)]);
      }
      if (url.endsWith("/map-live-room")) return jsonRes({ seen: false });
      return jsonRes({});
    });
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => 9, locale: "en" });
    document.body.appendChild(pane.root);
  });

  afterEach(() => {
    pane.dispose();
    pane.root.remove();
    vi.restoreAllMocks();
  });

  const tip = () => pane.root.querySelector<HTMLElement>(".map-pane__tip")!;
  const shownZone = () => (pane as unknown as { currentZone: string }).currentZone;
  // The renderer's hover hit, as a real mousemove over a room reports it.
  function hover(h: string): void {
    const r = pane as unknown as { renderer: { onRoomHover?: (room: SlimRoom, x: number, y: number) => void } };
    r.renderer.onRoomHover?.(room(shownZone(), h, 0), 10, 10);
    expect(tip().style.opacity).toBe("1");
  }
  const at = (zone: string, l: number) =>
    pane.onRoomPosition({ valid: true, zone, x: 0, y: 0, l, confidence: "green", pendingMoves: 0 } as never);

  it("hides when follow switches to a zone that appears later", async () => {
    await settle();
    await at("Meadow", 0);
    await settle();
    hover("A Low Room");
    await at("Copper Area", 0);
    zones = ["Meadow", "Copper Area"];
    await pane.refreshRooms();
    await settle();
    expect(shownZone()).toBe("Copper Area");
    expect(tip().style.opacity).toBe("0");
  });

  it("hides when follow switches to a known zone", async () => {
    await settle();
    zones = ["Meadow", "Copper Area"];
    await pane.refreshRooms();
    await at("Meadow", 0);
    await settle();
    hover("A Low Room");
    await at("Copper Area", 0);
    await settle();
    expect(shownZone()).toBe("Copper Area");
    expect(tip().style.opacity).toBe("0");
  });

  it("hides when follow switches the floor", async () => {
    await settle();
    await at("Meadow", 0);
    await settle();
    hover("A Low Room");
    await at("Meadow", 1);
    await settle();
    expect(tip().style.opacity).toBe("0");
  });

  it("hides when the floor stack switches the floor", async () => {
    await settle();
    await at("Meadow", 0);
    await settle();
    hover("A Low Room");
    (pane as unknown as { renderer: { setLevel(l: number): void } }).renderer.setLevel(1);
    expect(tip().style.opacity).toBe("0");
  });
});
