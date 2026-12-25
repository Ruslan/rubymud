import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fetchMock = vi.fn();
vi.mock("../dom", () => ({
  fetchWithToken: (url: string, init?: RequestInit) => fetchMock(url, init),
}));

import { MapPaneController } from "./pane";
import { ActiveMapSetRefresh } from "./activeMapSetRefresh";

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
  for (let i = 0; i < 6; i += 1) await new Promise((r) => setTimeout(r, 0));
}

describe("map pane without maps", () => {
  let pane: MapPaneController;
  let open: ReturnType<typeof vi.fn>;

  function mount(mapSets: unknown[], locale: string) {
    fetchMock.mockImplementation(async (url: string) => {
      if (url === "/api/map-sets") return jsonRes(mapSets);
      return jsonRes({ seen: false });
    });
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => null, locale });
    document.body.appendChild(pane.root);
  }

  beforeEach(() => {
    stubCanvas();
    fetchMock.mockReset();
    open = vi.fn();
    vi.stubGlobal("open", open);
  });

  afterEach(() => {
    pane.dispose();
    pane.root.remove();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("explains how to get maps and opens Settings on Map Sets for its session", async () => {
    mount([], "en");
    await settle();
    const empty = pane.root.querySelector<HTMLElement>(".map-pane__empty");
    expect(empty?.hidden).toBe(false);
    expect(empty?.textContent).toContain("No maps yet — import a ZIP of .mm2 files in Settings → Map Sets");
    empty!.querySelector<HTMLButtonElement>("button")!.click();
    expect(open).toHaveBeenCalledWith("/settings?session_id=7#map_sets", "settings");
  });

  it("is localized", async () => {
    mount([], "ru");
    await settle();
    expect(pane.root.querySelector(".map-pane__empty")?.textContent).toContain(
      "Карт пока нет — импортируйте ZIP с файлами .mm2 в Настройки → Наборы карт",
    );
  });

  it("is not shown when map sets exist but none is active", async () => {
    mount([{ id: 3, name: "World" }], "en");
    await settle();
    expect(pane.root.querySelector<HTMLElement>(".map-pane__empty")?.hidden ?? true).toBe(true);
    expect(pane.root.querySelector(".map-pane__status-text")?.textContent).toContain("No active map set");
  });
});

// main.ts answers every map_sets_changed WS event by re-reading the session's
// active set (ActiveMapSetRefresh) and reloading the map panes. An import in
// another tab must therefore move an open pane out of the empty state live.
describe("map pane after a map set import (map_sets_changed)", () => {
  let pane: MapPaneController;
  let mapSets: unknown[];
  let active: number | null;
  let shown: number | null;
  let refresh: ActiveMapSetRefresh;

  beforeEach(() => {
    stubCanvas();
    fetchMock.mockReset();
    vi.stubGlobal("open", vi.fn());
    mapSets = [];
    active = null;
    shown = null;
    fetchMock.mockImplementation(async (url: string) => {
      if (url === "/api/map-sets") return jsonRes(mapSets);
      if (url === "/api/map-sets/5/zones") return jsonRes([{ zone: "Test Glade", room_count: 2 }]);
      if (url.startsWith("/api/rooms")) return jsonRes([]);
      return jsonRes({ seen: false });
    });
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => shown, locale: "en" });
    document.body.appendChild(pane.root);
    refresh = new ActiveMapSetRefresh(
      async () => active,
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

  const empty = () => pane.root.querySelector<HTMLElement>(".map-pane__empty")!;

  it("loads the newly active set's zones", async () => {
    await settle();
    expect(empty().hidden).toBe(false);

    mapSets = [{ id: 5, name: "glade" }];
    active = 5;
    await refresh.refresh(true);
    await settle();

    expect(empty().hidden).toBe(true);
    const zone = pane.root.querySelector<HTMLSelectElement>(".map-pane__zone")!;
    expect(Array.from(zone.options).map((o) => o.textContent)).toEqual(["Test Glade (2)"]);
    expect(zone.value).toBe("Test Glade");
    expect(pane.root.querySelector(".map-pane__status-text")?.textContent ?? "").not.toContain("No active map set");
  });

  it("switches to the 'none active' status when the set was imported inactive", async () => {
    await settle();
    expect(empty().hidden).toBe(false);

    mapSets = [{ id: 5, name: "glade" }];
    await refresh.refresh(true);
    await settle();

    expect(empty().hidden).toBe(true);
    expect(pane.root.querySelector(".map-pane__status-text")?.textContent).toContain("No active map set");
  });
});

// A new EMPTY map set (Settings → Map Sets → Create empty map set): no zones
// yet, so nothing to click. The pane offers to anchor the player on the first
// cell of a named zone, then shows that (still empty) zone with the marker.
describe("map pane on an empty active map set", () => {
  let pane: MapPaneController;
  let anchorBodies: unknown[];

  beforeEach(() => {
    stubCanvas();
    fetchMock.mockReset();
    anchorBodies = [];
    fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
      if (url === "/api/map-sets/9/zones") return jsonRes([]);
      if (url.startsWith("/api/rooms")) return jsonRes([]);
      if (url === "/api/sessions/7/map-anchor") {
        anchorBodies.push(JSON.parse(String(init?.body)));
        return jsonRes({ ok: true, exact: false });
      }
      return jsonRes({ seen: false });
    });
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => 9, locale: "en" });
    document.body.appendChild(pane.root);
  });

  afterEach(() => {
    pane.dispose();
    pane.root.remove();
    vi.restoreAllMocks();
  });

  it("anchors on the first cell of the named zone and then shows that zone", async () => {
    await settle();
    const start = pane.root.querySelector<HTMLFormElement>(".map-pane__start")!;
    expect(start.hidden).toBe(false);
    expect(start.textContent).toContain("This map set is empty");
    const zone = start.querySelector<HTMLInputElement>(".map-pane__start-zone")!;
    expect(zone.value).toBe("Start");
    zone.value = "  Shore ";
    start.querySelector<HTMLButtonElement>("button")!.click();
    await settle();
    expect(anchorBodies).toEqual([{ zone: "Shore", x: 0, y: 0, l: 0 }]);
    expect(start.hidden).toBe(true);
    expect(pane.root.querySelector(".map-pane__status-text")?.textContent).toContain('Mapping started in zone "Shore"');

    await pane.onRoomPosition({ valid: true, zone: "Shore", x: 0, y: 0, l: 0, confidence: "yellow" } as never);
    await settle();
    expect(fetchMock.mock.calls.some(([url]) => String(url) === "/api/rooms?map_set=9&zone=Shore")).toBe(true);
  });

  it("refuses a blank zone name without anchoring", async () => {
    await settle();
    const start = pane.root.querySelector<HTMLFormElement>(".map-pane__start")!;
    start.querySelector<HTMLInputElement>(".map-pane__start-zone")!.value = "   ";
    start.querySelector<HTMLButtonElement>("button")!.click();
    await settle();
    expect(anchorBodies).toEqual([]);
    expect(pane.root.querySelector(".map-pane__status-text")?.textContent).toContain("Could not start mapping");
  });
});
