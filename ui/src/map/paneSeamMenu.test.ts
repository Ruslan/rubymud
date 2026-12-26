import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fetchMock = vi.fn();
vi.mock("../dom", () => ({
  fetchWithToken: (url: string, init?: RequestInit) => fetchMock(url, init),
}));

import { MapPaneController } from "./pane";
import type { SlimRoom } from "./types";

function jsonRes(body: unknown): Response {
  return {
    ok: true,
    json: async () => body,
    text: async () => JSON.stringify(body),
  } as unknown as Response;
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

function stubCanvas(): void {
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
    () =>
      new Proxy(
        { fillStyle: "", strokeStyle: "", lineWidth: 0, font: "", textAlign: "", textBaseline: "" },
        { get: (t, p) => (p in t ? (t as never)[p] : () => {}) },
      ) as unknown as CanvasRenderingContext2D,
  );
}

const room: SlimRoom = {
  z: "Город", t: 1, h: "Восточная застава",
  x: 0, y: 0, l: 0, e: [], d: [], ch: 0, se: [],
  p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0,
  m: [], mb: [], g: [], gf: [],
};

describe("map pane seam chooser", () => {
  let pane: MapPaneController;

  beforeEach(() => {
    stubCanvas();
    fetchMock.mockReset();
    fetchMock.mockResolvedValue(jsonRes({ seen: false }));
    pane = new MapPaneController({
      sessionID: 7,
      getActiveMapSetID: () => null,
    });
    document.body.appendChild(pane.root);
  });

  afterEach(() => {
    pane.dispose();
    pane.root.remove();
    vi.restoreAllMocks();
  });

  function clickRoom(value: SlimRoom): void {
    const renderer = (pane as unknown as {
      renderer: {
        onRoomClick?: (
          room: SlimRoom,
          clientX: number,
          clientY: number,
        ) => void;
      };
    }).renderer;
    renderer.onRoomClick?.(value, 100, 120);
  }

  function seamRoom(entries: Array<[string, string, number]>, attrs: Partial<SlimRoom["se"][number]> = {}): SlimRoom {
    return { ...room, se: entries.map(([tz, c, tt], o) => ({
      o, k: "seam", r: "parsed", p: true, tz, tt, c,
      z: tz, x: o + 1, y: o + 2, l: 0,
      ...attrs,
    })) };
  }

  function gridContact(overrides: Partial<NonNullable<SlimRoom["xz"]>[number]> = {}): NonNullable<SlimRoom["xz"]>[number] {
    return {
      dir: "E", r: "manual", p: true, z: "Ленвитар", x: 3, y: 4, l: 0,
      ...overrides,
    };
  }

  it("renders cross-zone grid links in both directions beside a dead seam", () => {
    (pane as unknown as { zoneNames: string[] }).zoneNames = ["Город", "Ленвитар"];
    const forward: SlimRoom = {
      ...room,
      se: [{ o: 0, k: "seam", r: "parsed", p: true, tz: "Южный Тальмур", c: "на запад" }],
      xz: [gridContact()],
    };
    const reverse: SlimRoom = {
      ...room,
      z: "Ленвитар",
      x: 3,
      y: 4,
      xz: [gridContact({ dir: "W", z: "Город", x: 0, y: 0 })],
    };

    clickRoom(forward);
    const forwardGrid = pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__grid-item");
    expect(forwardGrid?.textContent).toBe("E → Ленвитар (3,4,0)");
    expect(forwardGrid?.disabled).toBe(false);
    expect(pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-item")?.textContent)
      .toBe("на запад → Южный Тальмур");

    const jumpGrid = vi.spyOn(
      pane as unknown as {
        jumpGrid: (contact: unknown, room: SlimRoom) => Promise<void>;
      },
      "jumpGrid",
    );
    forwardGrid?.click();
    expect(jumpGrid).toHaveBeenCalledWith(gridContact(), forward);

    clickRoom(reverse);
    const reverseGrid = pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__grid-item");
    expect(reverseGrid?.textContent).toBe("W → Город (0,0,0)");
    reverseGrid?.click();
    expect(jumpGrid).toHaveBeenCalledWith(
      gridContact({ dir: "W", z: "Город", x: 0, y: 0 }),
      reverse,
    );
  });

  it("disables blocked, empty, and unknown exact grid targets", () => {
    (pane as unknown as { zoneNames: string[] }).zoneNames = ["Город", "Ленвитар"];
    clickRoom({
      ...room,
      xz: [
        gridContact({ p: false }),
        gridContact({ z: "" }),
        gridContact({ z: "Лен" }),
      ],
    });

    const buttons = [...pane.root.querySelectorAll<HTMLButtonElement>(
      ".map-cell-menu__grid-item",
    )];
    expect(buttons).toHaveLength(3);
    expect(buttons.map((button) => button.disabled)).toEqual([true, true, true]);
    expect(buttons.map((button) => button.title)).toEqual([
      "Grid edge is blocked",
      "Grid target zone is missing",
      "Grid target zone is missing",
    ]);
  });

  it("rejects a similar zone name instead of fuzzy-jumping to it", async () => {
    const internal = pane as unknown as {
      zoneNames: string[];
      jumpGrid: (contact: NonNullable<SlimRoom["xz"]>[number], room: SlimRoom) => Promise<void>;
      renderer: { centerOn: (x: number, y: number, l: number) => void };
    };
    internal.zoneNames = ["Город", "Ленвитар"];
    const center = vi.spyOn(internal.renderer, "centerOn");

    await internal.jumpGrid(gridContact({ z: "Лен" }), room);

    expect(center).not.toHaveBeenCalled();
    expect(fetchMock).not.toHaveBeenCalledWith(
      expect.stringContaining("zone="),
      expect.anything(),
    );
    expect((pane as unknown as { statusText: HTMLElement }).statusText.textContent)
      .toBe('Grid target zone "Лен" not found');
  });

  it("jumps a grid contact to its exact endpoint in the target zone", async () => {
    const internal = pane as unknown as {
      mapSetID: number;
      zoneNames: string[];
      currentZone: string;
      jumpGrid: (contact: NonNullable<SlimRoom["xz"]>[number], room: SlimRoom) => Promise<void>;
      renderer: { centerOn: (x: number, y: number, l: number) => void };
    };
    internal.mapSetID = 1;
    internal.zoneNames = ["Город", "Ленвитар"];
    internal.currentZone = "Город";
    const contact = gridContact();
    const center = vi.spyOn(internal.renderer, "centerOn");
    fetchMock.mockImplementation((url: string) => {
      if (decodeURIComponent(url).includes("zone=Ленвитар")) {
        return Promise.resolve(jsonRes([
          { ...room, z: "Ленвитар", x: 3, y: 5, l: 0, h: "nearby decoy" },
          { ...room, z: "Ленвитар", x: 3, y: 4, l: 0, h: "exact landing" },
        ]));
      }
      return Promise.resolve(jsonRes({ seen: false }));
    });

    await internal.jumpGrid(contact, room);

    expect(center).toHaveBeenCalledOnce();
    expect(center).toHaveBeenCalledWith(3, 4, 0);
    expect((pane as unknown as { statusText: HTMLElement }).statusText.textContent)
      .toContain('Jumped via grid edge to "Ленвитар"');
  });

  it("does not claim success when the exact grid target room is absent", async () => {
    const internal = pane as unknown as {
      mapSetID: number;
      zoneNames: string[];
      currentZone: string;
      jumpGrid: (contact: NonNullable<SlimRoom["xz"]>[number], room: SlimRoom) => Promise<void>;
      renderer: { centerOn: (x: number, y: number, l: number) => void };
    };
    internal.mapSetID = 1;
    internal.zoneNames = ["Город", "Ленвитар"];
    internal.currentZone = "Город";
    const center = vi.spyOn(internal.renderer, "centerOn");
    fetchMock.mockImplementation((url: string) => {
      if (decodeURIComponent(url).includes("zone=Ленвитар")) {
        return Promise.resolve(jsonRes([
          { ...room, z: "Ленвитар", x: 3, y: 5, l: 0 },
        ]));
      }
      return Promise.resolve(jsonRes({ seen: false }));
    });

    await internal.jumpGrid(gridContact(), room);

    expect(center).not.toHaveBeenCalled();
    expect((pane as unknown as { statusText: HTMLElement }).statusText.textContent)
      .toBe('Grid target room "Ленвитар (3,4,0)" not found');
  });

  it("does not publish a stale grid jump after a newer zone selection", async () => {
    const delayedTarget = deferred<Response>();
    const internal = pane as unknown as {
      mapSetID: number;
      zoneNames: string[];
      currentZone: string;
      jumpGrid: (contact: NonNullable<SlimRoom["xz"]>[number], room: SlimRoom) => Promise<void>;
      showZone: (zone: string, opts: { resetView: boolean }) => Promise<unknown>;
      renderer: { centerOn: (x: number, y: number, l: number) => void };
    };
    internal.mapSetID = 1;
    internal.zoneNames = ["Город", "Ленвитар"];
    internal.currentZone = "Город";
    fetchMock.mockImplementation((url: string) => {
      if (decodeURIComponent(url).includes("zone=Ленвитар")) return delayedTarget.promise;
      if (decodeURIComponent(url).includes("zone=Город")) return Promise.resolve(jsonRes([{ ...room, z: "Город" }]));
      return Promise.resolve(jsonRes({ seen: false }));
    });
    const center = vi.spyOn(internal.renderer, "centerOn");
    const jump = internal.jumpGrid(gridContact(), room);
    await Promise.resolve();
    await internal.showZone("Город", { resetView: true });
    delayedTarget.resolve(jsonRes([{ ...room, z: "Ленвитар", x: 3, y: 4, l: 0 }]));
    await jump;

    expect(internal.currentZone).toBe("Город");
    expect(center).not.toHaveBeenCalled();
    expect((pane as unknown as { statusText: HTMLElement }).statusText.textContent)
      .not.toContain("Jumped via grid edge");
  });

  it("renders one seam as a direct amber menu button with ordinary room actions", () => {
    const jumpSeam = vi.spyOn(
      pane as unknown as {
        jumpSeam: (seam: unknown, room: SlimRoom) => Promise<void>;
      },
      "jumpSeam",
    );
    clickRoom(seamRoom([["Восточный большак", "на восток", 41]]));

    const menu = pane.root.querySelector(".map-cell-menu");
    const seam = menu?.querySelector<HTMLButtonElement>(".map-cell-menu__seam-item");
    expect(menu?.querySelector(".map-cell-menu__seams-toggle")).toBeNull();
    expect(menu?.textContent).not.toContain("Cross-zone transitions");
    expect(seam?.textContent).toBe("на восток → Восточный большак");
    expect(seam?.title).toBe("Target tag: 41");
    expect(seam?.classList.contains("map-cell-menu__seam-item")).toBe(true);
    expect(jumpSeam).not.toHaveBeenCalled();

    const labels = [...menu!.querySelectorAll<HTMLButtonElement>(
      ".map-cell-menu__item",
    )].map((button) => button.textContent);
    expect(labels).toContain("Update room from live data");
    expect(labels).toContain("Insert route into chat");
    expect(labels).toContain("Start route");
    expect(labels).toContain("I'm here");
    expect(labels).toContain("Undo last map change");
  });

  it("renders every valid seam directly and selects the seam the user clicked", () => {
    const jumpSeam = vi.spyOn(
      pane as unknown as {
        jumpSeam: (seam: unknown, room: SlimRoom) => Promise<void>;
      },
      "jumpSeam",
    );
    const value = seamRoom([
      ["Восточный большак", "на восток", 41],
      ["Северная дорога", "на север", 42],
    ]);
    clickRoom(value);

    const labels = [...pane.root.querySelectorAll<HTMLButtonElement>(
      ".map-cell-menu__seam-item",
    )].map((button) => button.textContent);
    expect(labels).toEqual([
      "на восток → Восточный большак",
      "на север → Северная дорога",
    ]);
    expect(pane.root.querySelectorAll(".map-cell-menu__seam-item")).toHaveLength(2);
    pane.root
      .querySelectorAll<HTMLButtonElement>(".map-cell-menu__seam-item")[1]
      ?.click();
    expect(jumpSeam).toHaveBeenCalledWith(
      { zone: "Северная дорога", command: "на север", tag: 42, source: "parsed", passable: true, order: 1,
        to: { zone: "Северная дорога", x: 2, y: 3, l: 0 } },
      value,
    );
  });

  it("keeps navigation and properties as independent accessible controls", () => {
    const jumpSeam = vi.spyOn(
      pane as unknown as { jumpSeam: (seam: unknown, room: SlimRoom) => Promise<void> },
      "jumpSeam",
    );
    clickRoom(seamRoom([["Восточный большак", "на восток", 41]]));

    const nav = pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-item")!;
    const props = pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!;
    expect(props.getAttribute("aria-label")).toBe(
      "Transition properties for на восток to Восточный большак",
    );
    props.focus();
    expect(document.activeElement).toBe(props);
    props.click();
    expect(jumpSeam).not.toHaveBeenCalled();
    expect(pane.root.querySelector(".map-edge-menu")?.textContent).toContain(
      "Transition: на восток → Восточный большак",
    );

    clickRoom(seamRoom([["Восточный большак", "на восток", 41]]));
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-item")!.click();
    expect(jumpSeam).toHaveBeenCalledTimes(1);
    expect(nav.disabled).toBe(false);
  });

  it("opens the selected seam attrs and posts its exact semantic selector", async () => {
    const value: SlimRoom = {
      ...seamRoom([["Восточный большак", "на восток", 41], ["Северная дорога", "teleport", 42]]),
      se: seamRoom([["Восточный большак", "на восток", 41], ["Северная дорога", "teleport", 42]]).se.map((s) => s.tt === 42 ? { ...s, weight: 2.5, phrase: "enter portal" } : s),
    };
    clickRoom(value);
    pane.root.querySelectorAll<HTMLButtonElement>(".map-cell-menu__seam-props")[1]!.click();

    const menu = pane.root.querySelector<HTMLElement>(".map-edge-menu")!;
    const inputs = menu.querySelectorAll<HTMLInputElement>("input");
    expect(inputs[0]!.value).toBe("2.5");
    expect(inputs[1]!.value).toBe("enter portal");
    inputs[0]!.value = "3";
    inputs[0]!.dispatchEvent(new Event("blur"));
    await vi.waitFor(() => expect(fetchMock.mock.calls.some(([url]) =>
      url === "/api/sessions/7/map-edge-attrs",
    )).toBe(true));

    const [url, init] = fetchMock.mock.calls.find(([calledURL]) =>
      calledURL === "/api/sessions/7/map-edge-attrs",
    ) as [string, RequestInit];
    expect(url).toBe("/api/sessions/7/map-edge-attrs");
    expect(JSON.parse(String(init.body))).toEqual({
      zone: "Город", x: 0, y: 0, l: 0,
      seam: { target_zone: "Северная дорога", target_tag: 42, command: "teleport", order: 1 },
      weight: 3,
    });
  });

  it("writes exact-portal attributes through the occurrence endpoint", async () => {
    const value: SlimRoom = {
      ...room,
      se: [{
        o: 7, k: "seam", r: "manual", p: true, tz: "Другая зона", c: "enter",
        z: "Другая зона", x: 4, y: 5, l: 0, weight: 2,
      }],
    };
    clickRoom(value);
    const props = pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!;
    expect(props.disabled).toBe(false);
    expect(props.title).toBe("Edit the transition: command, target, route options");
    expect(pane.root.querySelector(".map-cell-menu__portal-repair")).toBeNull();
    props.click();

    const weight = pane.root.querySelector<HTMLInputElement>('[data-map-edge-attr="weight"]')!;
    weight.value = "3";
    weight.dispatchEvent(new FocusEvent("blur"));
    await vi.waitFor(() => expect(fetchMock.mock.calls.some(([url]) =>
      url === "/api/sessions/7/map-portals",
    )).toBe(true));

    const [, init] = fetchMock.mock.calls.find(([url]) =>
      url === "/api/sessions/7/map-portals",
    ) as [string, RequestInit];
    expect(init.method).toBe("PATCH");
    expect(JSON.parse(String(init.body))).toEqual({
      zone: "Город", x: 0, y: 0, l: 0, order: 7, weight: 3,
      expect_command: "enter", expect_target: { zone: "Другая зона", x: 4, y: 5, l: 0 },
    });
  });

  // A portal recorded by kxwt (or drawn by hand) is deleted from its own row,
  // after a confirmation, through the same occurrence endpoint as the editor.
  it("deletes a portal from its row after a confirmation", async () => {
    const value: SlimRoom = {
      ...room,
      se: [{
        o: 3, k: "seam", r: "manual", p: true, tz: "Другая зона", c: "climb rack",
        z: "Другая зона", x: 4, y: 5, l: 0,
      }],
    };
    const confirm = vi.spyOn(window, "confirm").mockReturnValueOnce(false).mockReturnValueOnce(true);
    clickRoom(value);
    const remove = pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-delete")!;
    expect(remove.getAttribute("aria-label")).toBe("Delete transition climb rack to Другая зона");
    remove.click();
    expect(confirm).toHaveBeenCalledTimes(1);
    expect(confirm).toHaveBeenCalledWith("Delete transition “climb rack” → Другая зона?");
    expect(fetchMock.mock.calls.some(([url]) => url === "/api/sessions/7/map-portals")).toBe(false);
    expect(pane.root.querySelector(".map-cell-menu")).not.toBeNull();

    remove.click();
    await vi.waitFor(() => expect(fetchMock.mock.calls.some(([url]) => url === "/api/sessions/7/map-portals")).toBe(true));
    const [, init] = fetchMock.mock.calls.find(([url]) => url === "/api/sessions/7/map-portals") as [string, RequestInit];
    expect(init.method).toBe("DELETE");
    expect(JSON.parse(String(init.body))).toEqual({
      zone: "Город", x: 0, y: 0, l: 0, order: 3,
      expect_command: "climb rack", expect_target: { zone: "Другая зона", x: 4, y: 5, l: 0 },
    });
    expect(pane.root.querySelector(".map-cell-menu")).toBeNull();
  });

  // Every field of the portal's command and target part has a caption.
  it("labels each portal field", () => {
    const internal = pane as unknown as { zoneNames: string[] };
    internal.zoneNames = ["Город", "Другая зона"];
    clickRoom({
      ...room,
      se: [{ o: 0, k: "seam", r: "manual", p: true, tz: "Другая зона", c: "climb rack", z: "Другая зона", x: 4, y: 5, l: 0 }],
    });
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();
    const details = pane.root.querySelector<HTMLElement>(".map-edge-menu__portal-details")!;
    const captions = [...details.querySelectorAll("input, select")].map((control) =>
      control.closest("label")?.querySelector("span")?.textContent ?? "(none)");
    expect(captions).toEqual(["Transition command", "Target zone", "Find target room", "Target room", "x", "y", "level"]);
    expect(details.querySelector("fieldset legend")?.textContent).toBe("Target cell");
  });

  it("keeps only the latest target-zone response in the portal picker", async () => {
    const b = deferred<Response>();
    const c = deferred<Response>();
    fetchMock.mockImplementation((url: string) => {
      if (url.includes("zone=B")) return b.promise;
      if (url.includes("zone=C")) return c.promise;
      if (url.includes("zone=A")) return Promise.resolve(jsonRes([{ ...room, z: "A", h: "A room" }]));
      return Promise.resolve(jsonRes({ seen: false }));
    });
    const internal = pane as unknown as {
      mapSetID: number;
      zoneNames: string[];
      loadGeneration: number;
    };
    internal.mapSetID = 1;
    internal.zoneNames = ["A", "B", "C"];
    clickRoom({ ...room, z: "A" });
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__portal-add")!.click();

    const selects = pane.root.querySelectorAll<HTMLSelectElement>(".map-edge-menu__portal-details select");
    const zone = selects[0]!;
    const target = selects[1]!;
    zone.value = "B";
    zone.dispatchEvent(new Event("change"));
    zone.value = "C";
    zone.dispatchEvent(new Event("change"));
    const bCall = fetchMock.mock.calls.find(([url]) => String(url).includes("zone=B")) as [string, RequestInit];
    expect((bCall[1].signal as AbortSignal).aborted).toBe(true);
    c.resolve(jsonRes([
      { ...room, z: "C", h: "C newest", x: 3 },
      { ...room, z: "C", h: "C other", x: 9 },
    ]));
    await vi.waitFor(() => expect(target.textContent).toContain("C newest"));
    b.resolve(jsonRes([{ ...room, z: "B", h: "B stale", x: 2 }]));
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(target.textContent).toContain("C newest");
    expect(target.textContent).not.toContain("B stale");
    const search = pane.root.querySelector<HTMLInputElement>('.map-edge-menu__portal-details input[type="search"]')!;
    search.value = "3,0,0";
    search.dispatchEvent(new Event("input"));
    expect(target.querySelectorAll("option:not([disabled])")).toHaveLength(1);
    expect(target.textContent).toContain("C newest");
  });

  it("does not let an old portal response close a reopened editor", async () => {
    const first = deferred<Response>();
    fetchMock.mockImplementation((url: string) =>
      url.includes("map-portals") ? first.promise : Promise.resolve(jsonRes({ seen: false })),
    );
    const internal = pane as unknown as {
      writePortal(room: SlimRoom, seam: null, value: { command: string; target: { zone: string; x: number; y: number; l: number } }): Promise<void>;
    };
    const pending = internal.writePortal(room, null, {
      command: "first", target: { zone: "Город", x: 0, y: 0, l: 0 },
    });
    clickRoom(room);
    expect(pane.root.querySelector(".map-cell-menu")).not.toBeNull();

    first.resolve(jsonRes({ ok: true }));
    await pending;
    expect(pane.root.querySelector(".map-cell-menu")).not.toBeNull();
  });

  it("keeps seam properties open so a new door can receive an opening command", async () => {
    const doorWrite = deferred<Response>();
    fetchMock.mockImplementation((url: string) =>
      url.includes("map-edge-attrs") ? doorWrite.promise : Promise.resolve(jsonRes({ seen: false })),
    );
    clickRoom(seamRoom([["Восточный большак", "на восток", 41]]));
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();

    const door = [...pane.root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
      .find((input) => input.parentElement?.textContent?.includes("door"))!;
    door.click();
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledWith(
      "/api/sessions/7/map-edge-attrs",
      expect.objectContaining({ method: "POST" }),
    ));

    expect(pane.root.querySelector(".map-edge-menu")).not.toBeNull();
    const pendingDoor = [...pane.root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
      .find((input) => input.parentElement?.textContent?.includes("door"))!;
    expect(pendingDoor.checked).toBe(true);
    expect(pendingDoor.disabled).toBe(true);
    expect([...pane.root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
      .find((input) => input.parentElement?.textContent?.includes("locked")))
      .toBeDefined();
    expect([...pane.root.querySelectorAll<HTMLInputElement>('input[type="text"]')]
      .find((input) => input.parentElement?.textContent?.includes("opening command")))
      .toBeDefined();

    doorWrite.resolve(jsonRes({ ok: true }));
    const openCommand = await vi.waitFor(() => {
      const input = [...pane.root.querySelectorAll<HTMLInputElement>('input[type="text"]')]
        .find((candidate) => candidate.parentElement?.textContent?.includes("opening command"));
      expect(input?.disabled).toBe(false);
      return input!;
    });
    openCommand.value = "open east gate";
    openCommand.dispatchEvent(new FocusEvent("blur"));
    await vi.waitFor(() => expect(fetchMock.mock.calls.filter(([url]) =>
      url.includes("map-edge-attrs"),
    )).toHaveLength(2));

    const writes = fetchMock.mock.calls.filter(([url]) => url.includes("map-edge-attrs"));
    expect(JSON.parse(String(writes[0]![1]!.body))).toEqual({
      zone: "Город", x: 0, y: 0, l: 0,
      seam: { target_zone: "Восточный большак", target_tag: 41, command: "на восток", order: 0 },
      door: true,
    });
    expect(JSON.parse(String(writes[1]![1]!.body))).toEqual({
      zone: "Город", x: 0, y: 0, l: 0,
      seam: { target_zone: "Восточный большак", target_tag: 41, command: "на восток", order: 0 },
      open_cmd: "open east gate",
    });

    const delay = [...pane.root.querySelectorAll<HTMLInputElement>('input[type="number"]')]
      .find((input) => input.parentElement?.textContent?.includes("wait before movement"))!;
    delay.value = "2000";
    delay.dispatchEvent(new FocusEvent("blur"));
    await vi.waitFor(() => expect(fetchMock.mock.calls.filter(([url]) =>
      url.includes("map-edge-attrs"),
    )).toHaveLength(3));
    const delayedWrite = fetchMock.mock.calls.filter(([url]) => url.includes("map-edge-attrs"))[2]!;
    expect(JSON.parse(String(delayedWrite[1]!.body))).toEqual({
      zone: "Город", x: 0, y: 0, l: 0,
      seam: { target_zone: "Восточный большак", target_tag: 41, command: "на восток", order: 0 },
      open_delay_ms: 2000,
    });
  });

  it("keeps keyboard focus and reclamps the popup when optimistic door fields expand", async () => {
    const doorWrite = deferred<Response>();
    fetchMock.mockImplementation((url: string) =>
      url.includes("map-edge-attrs") ? doorWrite.promise : Promise.resolve(jsonRes({ seen: false })),
    );
    const rect = (width: number, height: number) => ({
      left: 0, top: 0, width, height, right: width, bottom: height,
      x: 0, y: 0, toJSON() {},
    }) as DOMRect;
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function () {
      if (this === pane.root) return rect(240, 120);
      if (this.classList.contains("map-cell-menu__seam-props")) {
        return { ...rect(20, 10), top: 90, bottom: 100, y: 90 } as DOMRect;
      }
      if (this.classList.contains("map-edge-menu")) {
        const hasOpen = [...this.querySelectorAll<HTMLInputElement>('input[type="text"]')]
          .some((input) => input.parentElement?.textContent?.includes("opening command"));
        return rect(180, hasOpen ? 140 : 60);
      }
      return rect(0, 0);
    });
    clickRoom(seamRoom([["Восточный большак", "на восток", 41]]));
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();

    const menu = pane.root.querySelector<HTMLElement>(".map-edge-menu")!;
    expect(menu.style.top).toBe("40px");
    const door = [...menu.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
      .find((input) => input.parentElement?.textContent?.includes("door"))!;
    door.focus();
    door.click();
    expect(menu.style.top).toBe("6px");

    doorWrite.resolve(jsonRes({ ok: true }));
    await vi.waitFor(() => {
      const currentDoor = [...menu.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
        .find((input) => input.parentElement?.textContent?.includes("door"));
      expect(currentDoor?.disabled).toBe(false);
      expect(document.activeElement).toBe(currentDoor);
    });
  });

  it("optimistically hides door-only fields when a seam door is removed", async () => {
    const doorWrite = deferred<Response>();
    fetchMock.mockImplementation((url: string) =>
      url.includes("map-edge-attrs") ? doorWrite.promise : Promise.resolve(jsonRes({ seen: false })),
    );
    const value: SlimRoom = {
      ...seamRoom([["Восточный большак", "на восток", 41]], { door: true, locked: true, open_cmd: "open east" }),
    };
    clickRoom(value);
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();

    [...pane.root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
      .find((input) => input.parentElement?.textContent?.includes("door"))!
      .click();
    expect([...pane.root.querySelectorAll<HTMLInputElement>('input[type="text"]')]
      .find((input) => input.parentElement?.textContent?.includes("opening command")))
      .toBeUndefined();
    doorWrite.resolve(jsonRes({ ok: true }));
    await vi.waitFor(() => expect(JSON.parse(String(fetchMock.mock.calls
      .find(([url]) => url.includes("map-edge-attrs"))![1]!.body)).door).toBe(false));
  });

  it("rolls a network exception back without closing the seam editor", async () => {
    fetchMock.mockImplementation((url: string) => url.includes("map-edge-attrs")
      ? Promise.reject(new Error("offline"))
      : Promise.resolve(jsonRes({ seen: false })));
    clickRoom(seamRoom([["Восточный большак", "на восток", 41]]));
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();

    [...pane.root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
      .find((input) => input.parentElement?.textContent?.includes("door"))!
      .click();

    await vi.waitFor(() => {
      expect([...pane.root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
        .find((input) => input.parentElement?.textContent?.includes("door"))?.checked)
        .toBe(false);
      expect(pane.root.querySelector(".map-edge-menu")).not.toBeNull();
    });
  });

  it("serializes writes across a closed and reopened editor and keeps the latest status", async () => {
    const first = deferred<Response>();
    const second = deferred<Response>();
    let writes = 0;
    fetchMock.mockImplementation((url: string) => {
      if (!url.includes("map-edge-attrs")) return Promise.resolve(jsonRes({ seen: false }));
      writes++;
      return writes === 1 ? first.promise : second.promise;
    });
    const value = seamRoom([["Восточный большак", "на восток", 41]]);
    clickRoom(value);
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();
    [...pane.root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
      .find((input) => input.parentElement?.textContent?.includes("door"))!
      .click();

    clickRoom(value);
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();
    [...pane.root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
      .find((input) => input.parentElement?.textContent?.includes("door"))!
      .click();
    await Promise.resolve();
    expect(fetchMock.mock.calls.filter(([url]) => url.includes("map-edge-attrs"))).toHaveLength(1);

    first.resolve(jsonRes({ ok: false, reason: "old failure" }));
    await vi.waitFor(() => expect(fetchMock.mock.calls.filter(([url]) =>
      url.includes("map-edge-attrs"),
    )).toHaveLength(2));
    second.resolve(jsonRes({ ok: true }));

    await vi.waitFor(() => {
      const door = [...pane.root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
        .find((input) => input.parentElement?.textContent?.includes("door"));
      expect(door?.checked).toBe(true);
      expect(door?.disabled).toBe(false);
    });
    expect((pane as unknown as { statusText: HTMLElement }).statusText.textContent).not.toContain("old failure");
  });

  it("rolls a failed seam door edit back in the open properties menu", async () => {
    const doorWrite = deferred<Response>();
    fetchMock.mockImplementation((url: string) =>
      url.includes("map-edge-attrs") ? doorWrite.promise : Promise.resolve(jsonRes({ seen: false })),
    );
    clickRoom(seamRoom([["Восточный большак", "на восток", 41]]));
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();

    [...pane.root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
      .find((input) => input.parentElement?.textContent?.includes("door"))!
      .click();
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledWith(
      "/api/sessions/7/map-edge-attrs",
      expect.anything(),
    ));
    doorWrite.resolve(jsonRes({ ok: false, reason: "denied" }));

    await vi.waitFor(() => {
      const door = [...pane.root.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
        .find((input) => input.parentElement?.textContent?.includes("door"));
      expect(door?.checked).toBe(false);
      expect([...pane.root.querySelectorAll<HTMLInputElement>('input[type="text"]')]
        .find((input) => input.parentElement?.textContent?.includes("opening command")))
        .toBeUndefined();
    });
    expect(pane.root.querySelector(".map-edge-menu")).not.toBeNull();
  });

  it("uses a parseable seam direction for the default door command", () => {
    (pane as unknown as { doorOpen: string }).doorOpen = "open {dir_en}";
    const value: SlimRoom = {
      ...seamRoom([["Восточный большак", "на восток", 41]], { door: true }),
    };
    clickRoom(value);
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();

    const menu = pane.root.querySelector<HTMLElement>(".map-edge-menu")!;
    expect(menu.textContent).toContain("route sends 'open e' before the step");
    const open = [...menu.querySelectorAll<HTMLInputElement>('input[type="text"]')]
      .find((input) => input.parentElement?.textContent?.includes("opening command"));
    expect(open?.placeholder).toBe("open e");
  });

  it("renders dead normalized seams without hiding valid ones", () => {
    clickRoom(
      { ...room, se: [
        { o: 0, k: "seam", r: "parsed", p: true, tz: "broken", c: "" },
        { o: 1, k: "seam", r: "parsed", p: true, tz: "Южный большак", tt: 55, c: "на юг", z: "Южный большак", x: 2, y: 3, l: 0 },
      ] },
    );
    const labels = [...pane.root.querySelectorAll<HTMLButtonElement>(
      ".map-cell-menu__seam-item",
    )].map((button) => button.textContent);
    expect(labels).toEqual(["transition → broken", "на юг → Южный большак"]);
    const nav = [...pane.root.querySelectorAll<HTMLButtonElement>(".map-cell-menu__seam-item")];
    const props = [...pane.root.querySelectorAll<HTMLButtonElement>(".map-cell-menu__seam-props")];
    expect(nav[0]!.disabled).toBe(true);
    expect(nav[1]!.disabled).toBe(false);
    expect(props[0]!.disabled).toBe(true);
    expect(props[1]!.disabled).toBe(false);
    // Only the dead one offers a repair.
    const repairs = pane.root.querySelectorAll(".map-cell-menu__portal-repair");
    expect(repairs).toHaveLength(1);
    expect(repairs[0]!.parentElement!.contains(nav[0]!)).toBe(true);
  });

  it("keeps a blocked resolved seam visible and editable but not navigable", () => {
    clickRoom(seamRoom([["Закрытый портал", "войти", 9]], { p: false }));
    expect(pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-item")!.disabled).toBe(true);
    expect(pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.disabled).toBe(false);
  });

  it("does not render seam controls for an ordinary room", () => {
    clickRoom(room);
    expect(pane.root.querySelector(".map-cell-menu__seams-toggle")).toBeNull();
  });

  it("keeps a long direct seam list inside the scrolling menu contract", () => {
    pane.root.getBoundingClientRect = () =>
      ({
        left: 0, top: 0, width: 240, height: 120, right: 240, bottom: 120,
        x: 0, y: 0, toJSON() {},
      }) as DOMRect;
    clickRoom(
      seamRoom([["A", "a", 1], ["B", "b", 2], ["C", "c", 3], ["D", "d", 4], ["E", "e", 5]]),
    );
    const menu = pane.root.querySelector<HTMLElement>(".map-cell-menu")!;
    expect(menu.style.maxHeight).toBe("108px");
    expect(menu.style.maxHeight).toBe("108px");
    expect(menu.querySelectorAll(".map-cell-menu__seam-item")).toHaveLength(5);
    expect(menu.querySelectorAll(".map-cell-menu__seam-props")).toHaveLength(5);
    expect(menu.classList.contains("map-cell-menu")).toBe(true);
  });

  it("keeps direct seam buttons in the tab order", () => {
    clickRoom(seamRoom([["A", "a", 1], ["B", "b", 2]]));
    const seam = pane.root.querySelector<HTMLButtonElement>(
      ".map-cell-menu__seam-item",
    )!;

    seam.focus();

    expect(document.activeElement).toBe(seam);
    expect(seam.disabled).toBe(false);
  });

  it("wraps an unbroken seam label within a narrow menu row", () => {
    pane.root.style.width = "180px";
    clickRoom(seamRoom([["ОченьДлиннаяЦельБезПробелов", "командабезпробелов", 9]]));
    const seam = pane.root.querySelector<HTMLButtonElement>(
      ".map-cell-menu__seam-item",
    )!;

    expect(seam.textContent).toContain("командабезпробелов → ОченьДлиннаяЦельБезПробелов");
    expect(seam.classList.contains("map-cell-menu__seam-item")).toBe(true);
  });
});
