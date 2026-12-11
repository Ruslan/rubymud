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

  it("explains how to get maps and opens Settings on Map Sets", async () => {
    mount([], "en");
    await settle();
    const empty = pane.root.querySelector<HTMLElement>(".map-pane__empty");
    expect(empty?.hidden).toBe(false);
    expect(empty?.textContent).toContain("No maps yet — import a ZIP of .mm2 files in Settings → Map Sets");
    empty!.querySelector<HTMLButtonElement>("button")!.click();
    expect(open).toHaveBeenCalledWith("/settings#map_sets", "settings");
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
