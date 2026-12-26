import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fetchMock = vi.fn();
vi.mock("../dom", () => ({
  fetchWithToken: (url: string, init?: RequestInit) => fetchMock(url, init),
}));

import { MapPaneController } from "./pane";
import type { SlimRoom } from "./types";

// The portal editor of the map cell menu: target picker, attribute controls in
// create and repair mode, stale selectors, and the client-side checks before a
// portal write. Room and zone names are invented.

function jsonRes(body: unknown): Response {
  return { ok: true, json: async () => body, text: async () => JSON.stringify(body) } as unknown as Response;
}

function stubCanvas(): void {
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
    () => new Proxy({}, { get: (t, p) => (p in t ? (t as never)[p] : () => {}) }) as unknown as CanvasRenderingContext2D,
  );
}

const source: SlimRoom = {
  z: "Alpha", t: 1, h: "Mossy Landing", x: 0, y: 0, l: 0, e: [], d: [], ch: 0, se: [],
  p: false, i: null, s: false, dx: 0, dy: 0, dl: 0, img: 0, m: [], mb: [], g: [], gf: [],
};
const alphaRooms: SlimRoom[] = [
  source,
  { ...source, h: "Quiet Hall", x: 4, y: 4 },
  { ...source, h: "Copper Gate", x: 7, y: 1 },
];
const betaRooms: SlimRoom[] = [
  { ...source, z: "Beta", h: "Reed Bank", x: 5, y: 5 },
  { ...source, z: "Beta", h: "Salt Steps", x: 6, y: 6 },
  // Same coordinates as a room in Alpha.
  { ...source, z: "Beta", h: "Hollow Oak", x: 4, y: 4 },
];

function deferred<T>(): { promise: Promise<T>; resolve: (value: T) => void } {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

type Internal = {
  mapSetID: number;
  loadGeneration: number;
  zoneNames: string[];
  zoneCache: Map<string, SlimRoom[]>;
  reconcileCellMenu(): void;
  renderer: { onRoomClick?: (r: SlimRoom, x: number, y: number) => void };
};

describe("map pane portal editor", () => {
  let pane: MapPaneController;
  let anchorReply: unknown;
  // Queued replies for the next Alpha room-list requests; empty means the list.
  let alphaReplies: Array<() => Promise<Response>>;

  beforeEach(() => {
    stubCanvas();
    fetchMock.mockReset();
    anchorReply = { ok: true, exact: true };
    alphaReplies = [];
    fetchMock.mockImplementation((url: string) => {
      if (url.includes("zone=Alpha")) return alphaReplies.shift()?.() ?? Promise.resolve(jsonRes(alphaRooms));
      if (url.includes("zone=Beta")) return Promise.resolve(jsonRes(betaRooms));
      if (url.includes("map-anchor")) return Promise.resolve(jsonRes(anchorReply));
      if (url.includes("map-portals") || url.includes("map-edge-attrs")) return Promise.resolve(jsonRes({ ok: true }));
      return Promise.resolve(jsonRes({ seen: false }));
    });
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => null });
    document.body.appendChild(pane.root);
    const internal = pane as unknown as Internal;
    internal.mapSetID = 1;
    internal.zoneNames = ["Alpha", "Beta"];
  });

  afterEach(() => {
    pane.dispose();
    pane.root.remove();
    vi.restoreAllMocks();
  });

  const internal = (): Internal => pane as unknown as Internal;
  const clickRoom = (r: SlimRoom): void => internal().renderer.onRoomClick?.(r, 100, 120);
  const status = (): string => pane.root.querySelector(".map-pane__status-text")?.textContent ?? "";
  const writes = (): Array<[string, RequestInit]> => fetchMock.mock.calls.filter(([url]) =>
    String(url).includes("map-portals") || String(url).includes("map-edge-attrs")) as Array<[string, RequestInit]>;
  const lastWriteBody = (): Record<string, unknown> => JSON.parse(String(writes().at(-1)![1].body));
  const settle = async (): Promise<void> => {
    for (let i = 0; i < 4; i++) await new Promise((resolve) => setTimeout(resolve, 0));
  };

  interface Editor {
    zone: HTMLSelectElement;
    target: HTMLSelectElement;
    search: HTMLInputElement;
    x: HTMLInputElement;
    y: HTMLInputElement;
    l: HTMLInputElement;
    command: HTMLInputElement;
    save: HTMLButtonElement;
  }

  function editor(): Editor {
    const details = pane.root.querySelector<HTMLElement>(".map-edge-menu__portal-details")!;
    const selects = details.querySelectorAll<HTMLSelectElement>("select");
    const [x, y, l] = [...details.querySelectorAll<HTMLInputElement>('input[type="number"]')];
    return {
      zone: selects[0]!, target: selects[1]!, x: x!, y: y!, l: l!,
      search: details.querySelector<HTMLInputElement>('input[type="search"]')!,
      command: details.querySelector<HTMLInputElement>('input[type="text"]')!,
      save: [...details.querySelectorAll<HTMLButtonElement>("button")]
        .find((b) => !b.classList.contains("map-edge-menu__delete") && !b.classList.contains("map-edge-menu__targets-retry"))!,
    };
  }

  async function openNewPortal(): Promise<Editor> {
    clickRoom(source);
    pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__portal-add")!.click();
    const e = editor();
    await vi.waitFor(() => expect(e.target.querySelectorAll("option:not([disabled])").length).toBe(3));
    return e;
  }

  function choose(select: HTMLSelectElement, value: string): void {
    select.value = value;
    select.dispatchEvent(new Event("change"));
  }

  function search(e: Editor, text: string): void {
    e.search.value = text;
    e.search.dispatchEvent(new Event("input"));
  }

  function setCoord(input: HTMLInputElement, value: string): void {
    input.value = value;
    input.dispatchEvent(new Event("input"));
  }

  function roomOptions(select: HTMLSelectElement): string[] {
    return [...select.options].filter((o) => !o.disabled).map((o) => o.value);
  }

  describe("target picker", () => {
    it("starts on the room the coordinates name", async () => {
      const e = await openNewPortal();
      expect(e.target.value).toBe("0,0,0");
    });

    it("does not show a search-filtered room as chosen and refuses to save it", async () => {
      const e = await openNewPortal();
      search(e, "quiet");
      expect(roomOptions(e.target)).toEqual(["4,4,0"]);
      // The coordinates still name the source room, which the filter hides.
      expect(e.target.value).toBe("");
      e.command.value = "enter";
      e.save.click();
      await settle();
      expect(writes()).toHaveLength(0);
      expect(status()).toBe("Choose the target room in the list");

      choose(e.target, "4,4,0");
      expect([e.x.value, e.y.value, e.l.value]).toEqual(["4", "4", "0"]);
      e.save.click();
      await vi.waitFor(() => expect(writes()).toHaveLength(1));
      expect(lastWriteBody().target).toEqual({ zone: "Alpha", x: 4, y: 4, l: 0 });
    });

    it("keeps the chosen room selected when the search still shows it", async () => {
      const e = await openNewPortal();
      choose(e.target, "7,1,0");
      search(e, "copper");
      expect(e.target.value).toBe("7,1,0");
      search(e, "quiet");
      expect(e.target.value).toBe("");
      search(e, "");
      expect(e.target.value).toBe("7,1,0");
    });

    it("shows no target after a zone switch until one is chosen, then saves that room", async () => {
      const e = await openNewPortal();
      choose(e.zone, "Beta");
      await vi.waitFor(() => expect(e.target.textContent).toContain("Reed Bank"));
      expect(e.target.value).toBe("");
      e.command.value = "enter";
      e.save.click();
      await settle();
      expect(writes()).toHaveLength(0);
      expect(status()).toBe("Choose the target room in the list");

      choose(e.target, "6,6,0");
      e.save.click();
      await vi.waitFor(() => expect(writes()).toHaveLength(1));
      expect(lastWriteBody().target).toEqual({ zone: "Beta", x: 6, y: 6, l: 0 });
    });

    it("does not retarget to a room at the same coordinates in another zone", async () => {
      const e = await openNewPortal();
      choose(e.target, "4,4,0");
      choose(e.zone, "Beta");
      await vi.waitFor(() => expect(e.target.textContent).toContain("Hollow Oak"));
      expect(e.target.value).toBe("");
      e.command.value = "enter";
      e.save.click();
      await settle();
      expect(writes()).toHaveLength(0);
      expect(status()).toBe("Choose the target room in the list");

      choose(e.zone, "Alpha");
      await vi.waitFor(() => expect(e.target.value).toBe("4,4,0"));
      choose(e.zone, "Beta");
      await vi.waitFor(() => expect(e.target.textContent).toContain("Hollow Oak"));
      // Typing the coordinates in the new zone is an explicit choice.
      setCoord(e.x, "4");
      expect(e.target.value).toBe("4,4,0");
      e.save.click();
      await vi.waitFor(() => expect(writes()).toHaveLength(1));
      expect(lastWriteBody().target).toEqual({ zone: "Beta", x: 4, y: 4, l: 0 });
    });

    it("follows coordinates typed by hand", async () => {
      const e = await openNewPortal();
      setCoord(e.x, "7");
      setCoord(e.y, "1");
      expect(e.target.value).toBe("7,1,0");
      setCoord(e.x, "99");
      expect(e.target.value).toBe("");
      e.command.value = "enter";
      e.save.click();
      await settle();
      expect(writes()).toHaveLength(0);
      setCoord(e.x, "4");
      setCoord(e.y, "4");
      expect(e.target.value).toBe("4,4,0");
      e.save.click();
      await vi.waitFor(() => expect(writes()).toHaveLength(1));
      expect(lastWriteBody().target).toEqual({ zone: "Alpha", x: 4, y: 4, l: 0 });
    });

    it("refuses a hidden target in the properties editor of an exact portal too", async () => {
      clickRoom({ ...source, se: [{ o: 3, k: "seam", r: "manual", p: true, tz: "Alpha", c: "enter", z: "Alpha", x: 4, y: 4, l: 0 }] });
      pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();
      const e = editor();
      await vi.waitFor(() => expect(e.target.value).toBe("4,4,0"));
      search(e, "copper");
      expect(e.target.value).toBe("");
      e.save.click();
      await settle();
      expect(writes()).toHaveLength(0);
      expect(status()).toBe("Choose the target room in the list");
    });
  });

  describe("target list loading", () => {
    const exact = { o: 3, k: "seam", r: "manual", p: true, tz: "Alpha", c: "enter", z: "Alpha", x: 4, y: 4, l: 0 } as const;

    it("reloads the list when a map refresh dropped its response", async () => {
      const first = deferred<Response>();
      alphaReplies.push(() => first.promise);
      const value: SlimRoom = { ...source, se: [exact] };
      clickRoom(value);
      pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();
      const e = editor();
      // A rooms_changed refresh starts while the list request is in flight.
      internal().loadGeneration++;
      first.resolve(jsonRes(alphaRooms));
      await settle();
      expect(roomOptions(e.target)).toEqual([]);
      // The refresh lands and reconciles the open editor.
      internal().zoneCache.set("Alpha", [value, ...alphaRooms.slice(1)]);
      internal().reconcileCellMenu();
      await vi.waitFor(() => expect(e.target.value).toBe("4,4,0"));
      e.save.click();
      await vi.waitFor(() => expect(writes()).toHaveLength(1));
      expect(lastWriteBody().target).toEqual({ zone: "Alpha", x: 4, y: 4, l: 0 });
    });

    it("offers a retry when the list fails to load", async () => {
      alphaReplies.push(() => Promise.resolve({ ok: false, status: 503, text: async () => "busy" } as unknown as Response));
      clickRoom(source);
      pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__portal-add")!.click();
      const e = editor();
      await vi.waitFor(() => expect(status()).toBe("Failed to load target zone: busy"));
      const retry = pane.root.querySelector<HTMLButtonElement>(".map-edge-menu__targets-retry")!;
      expect(retry.hidden).toBe(false);
      expect(retry.textContent).toBe("Load the rooms again");
      retry.click();
      await vi.waitFor(() => expect(e.target.value).toBe("0,0,0"));
      expect(retry.hidden).toBe(true);
      expect(roomOptions(e.target)).toEqual(["0,0,0", "4,4,0", "7,1,0"]);
    });
  });

  describe("a transition without a known target cell", () => {
    it.each([
      ["repair of a dead seam into another zone", { o: 1, k: "seam", r: "parsed", p: true, tz: "Beta", c: "wade" }, ".map-cell-menu__portal-repair", "Beta"],
      ["repair of a dead seam into an unknown zone", { o: 1, k: "seam", r: "parsed", p: true, tz: "Nowhere", c: "wade" }, ".map-cell-menu__portal-repair", "Alpha"],
      ["properties of an unresolved tagged seam", { o: 1, k: "seam", r: "parsed", p: true, tz: "Beta", tt: 5, c: "wade" }, ".map-cell-menu__seam-props", "Beta"],
    ] as const)("starts the %s on no room, never the source cell", async (_name, seam, opener, startZone) => {
      clickRoom({ ...source, se: [seam] });
      pane.root.querySelector<HTMLButtonElement>(opener)!.click();
      const e = editor();
      await vi.waitFor(() => expect(roomOptions(e.target).length).toBeGreaterThan(0));
      expect(e.zone.value).toBe(startZone);
      expect(e.target.value).toBe("");
      e.save.click();
      await settle();
      expect(writes()).toHaveLength(0);
      expect(status()).toBe("Choose the target room in the list");
    });

    it("still writes attributes of an unresolved tagged seam through its tag", async () => {
      clickRoom({ ...source, se: [{ o: 1, k: "seam", r: "parsed", p: true, tz: "Beta", tt: 5, c: "wade" }] });
      pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();
      const weight = pane.root.querySelector<HTMLInputElement>('[data-map-edge-attr="weight"]')!;
      weight.value = "2";
      weight.dispatchEvent(new FocusEvent("blur"));
      await vi.waitFor(() => expect(writes()).toHaveLength(1));
      expect(writes()[0]![0]).toBe("/api/sessions/7/map-edge-attrs");
      expect(lastWriteBody()).toEqual({
        zone: "Alpha", x: 0, y: 0, l: 0,
        seam: { target_zone: "Beta", target_tag: 5, command: "wade", order: 1 }, weight: 2,
      });
    });
  });

  describe("client-side checks", () => {
    it("asks for a transition command before sending anything", async () => {
      const e = await openNewPortal();
      e.command.value = "   ";
      e.save.click();
      await settle();
      expect(writes()).toHaveLength(0);
      expect(status()).toBe("Enter the transition command");
    });

    it("refuses fractional target coordinates before sending anything", async () => {
      const e = await openNewPortal();
      e.command.value = "enter";
      setCoord(e.x, "1.5");
      e.save.click();
      await settle();
      expect(writes()).toHaveLength(0);
      expect(status()).toBe("Target coordinates must be whole numbers");
    });

    it("says it in Russian in the Russian interface", async () => {
      pane.setLocale("ru");
      const e = await openNewPortal();
      e.save.click();
      await settle();
      expect(status()).toBe("Введите команду перехода");
    });
  });

  describe("attributes without a writable portal yet", () => {
    it("keeps the attributes of a new portal and sends them with the create request", async () => {
      const e = await openNewPortal();
      const weight = pane.root.querySelector<HTMLInputElement>('[data-map-edge-attr="weight"]')!;
      weight.value = "5";
      weight.dispatchEvent(new FocusEvent("blur"));
      await settle();
      expect(pane.root.querySelector<HTMLInputElement>('[data-map-edge-attr="weight"]')!.value).toBe("5");
      const noRoute = pane.root.querySelector<HTMLInputElement>('[data-map-edge-attr="no_route"]')!;
      noRoute.checked = true;
      noRoute.dispatchEvent(new Event("change"));
      await settle();
      expect(pane.root.querySelector<HTMLInputElement>('[data-map-edge-attr="no_route"]')!.checked).toBe(true);
      expect(writes()).toHaveLength(0);

      e.command.value = "enter";
      choose(e.target, "4,4,0");
      e.save.click();
      await vi.waitFor(() => expect(writes()).toHaveLength(1));
      expect(writes()[0]![1].method).toBe("POST");
      expect(lastWriteBody()).toEqual({
        zone: "Alpha", x: 0, y: 0, l: 0, command: "enter",
        target: { zone: "Alpha", x: 4, y: 4, l: 0 }, weight: 5, no_route: true,
      });
    });

    it.each([
      ["an untagged dead seam", { o: 2, k: "seam", r: "parsed", p: true, tz: "Beta", c: "climb" }, "Beta", "6,6,0"],
      ["a tagged seam without a zone", { o: 2, k: "seam", r: "parsed", p: true, tz: "", tt: 9, c: "climb" }, "Alpha", "7,1,0"],
    ] as const)("sends repair attributes of %s with the new target", async (_name, seam, targetZone, choice) => {
      clickRoom({ ...source, se: [seam] });
      pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__portal-repair")!.click();
      const e = editor();
      await vi.waitFor(() => expect(roomOptions(e.target).length).toBeGreaterThan(0));
      expect(e.zone.value).toBe(targetZone);
      expect(e.target.value).toBe("");
      expect(pane.root.querySelector(".map-edge-menu__attrs-hint")?.textContent)
        .toBe("Saved together with the portal target");
      const weight = pane.root.querySelector<HTMLInputElement>('[data-map-edge-attr="weight"]')!;
      weight.value = "3";
      weight.dispatchEvent(new FocusEvent("blur"));
      await settle();
      expect(writes()).toHaveLength(0);
      expect(pane.root.querySelector<HTMLInputElement>('[data-map-edge-attr="weight"]')!.value).toBe("3");

      choose(e.target, choice);
      e.save.click();
      await vi.waitFor(() => expect(writes()).toHaveLength(1));
      expect(writes()[0]![1].method).toBe("PATCH");
      const [x, y, l] = choice.split(",").map(Number);
      expect(lastWriteBody()).toEqual({
        zone: "Alpha", x: 0, y: 0, l: 0, order: 2, command: "climb", expect_command: "climb",
        target: { zone: targetZone, x, y, l }, weight: 3,
      });
    });
  });

  describe("stale selector", () => {
    const exact = { o: 3, k: "seam", r: "manual", p: true, tz: "Beta", c: "enter", z: "Beta", x: 5, y: 5, l: 0 } as const;

    function refresh(room: SlimRoom): void {
      internal().zoneCache.set("Alpha", [room]);
      internal().reconcileCellMenu();
    }

    it("guards attribute writes with the portal it showed", async () => {
      clickRoom({ ...source, se: [exact] });
      pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();
      const weight = pane.root.querySelector<HTMLInputElement>('[data-map-edge-attr="weight"]')!;
      weight.value = "4";
      weight.dispatchEvent(new FocusEvent("blur"));
      await vi.waitFor(() => expect(writes()).toHaveLength(1));
      expect(writes()[0]![0]).toBe("/api/sessions/7/map-portals");
      expect(lastWriteBody()).toEqual({
        zone: "Alpha", x: 0, y: 0, l: 0, order: 3, weight: 4,
        expect_command: "enter", expect_target: { zone: "Beta", x: 5, y: 5, l: 0 },
      });
    });

    it("closes a legacy seam editor once the seam became an exact portal", () => {
      const legacy: SlimRoom = { ...source, se: [{ ...exact, r: "parsed", tt: 5 }] };
      internal().zoneCache.set("Alpha", [legacy]);
      clickRoom(legacy);
      pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();
      refresh({ ...source, se: [{ ...exact, r: "parsed", tt: 5, weight: 2 }] });
      expect(pane.root.querySelector(".map-edge-menu")).not.toBeNull();
      // Its (zone, tag) selector no longer names anything: further writes would fail.
      refresh({ ...source, se: [exact] });
      expect(pane.root.querySelector(".map-edge-menu")).toBeNull();
    });

    it.each([
      ["its command changed", { ...exact, c: "climb" }],
      ["its target cell changed", { ...exact, x: 6, y: 6 }],
      ["its target zone changed", { ...exact, tz: "Alpha", z: "Alpha", x: 4, y: 4 }],
      ["another portal took its order", { ...exact, c: "climb", z: "Alpha", tz: "Alpha", x: 7, y: 1 }],
    ] as const)("closes the editor when %s", (_name, next) => {
      const before: SlimRoom = { ...source, se: [exact] };
      internal().zoneCache.set("Alpha", [before]);
      clickRoom(before);
      pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();
      refresh({ ...source, se: [{ ...exact, weight: 2 }] });
      expect(pane.root.querySelector(".map-edge-menu")).not.toBeNull();
      refresh({ ...source, se: [next] });
      expect(pane.root.querySelector(".map-edge-menu")).toBeNull();
    });

    it("guards deletes with the portal it showed", async () => {
      const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
      clickRoom({ ...source, se: [exact] });
      pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-props")!.click();
      pane.root.querySelector<HTMLButtonElement>(".map-edge-menu__delete")!.click();
      expect(confirm).toHaveBeenCalledWith("Delete transition “enter” → Beta?");
      await vi.waitFor(() => expect(writes()).toHaveLength(1));
      expect(writes()[0]![1].method).toBe("DELETE");
      expect(lastWriteBody()).toEqual({
        zone: "Alpha", x: 0, y: 0, l: 0, order: 3,
        expect_command: "enter", expect_target: { zone: "Beta", x: 5, y: 5, l: 0 },
      });
    });
  });

  describe("navigation and anchoring", () => {
    it("names an exact portal's target cell in the navigation tooltip", () => {
      clickRoom({ ...source, se: [{ o: 3, k: "seam", r: "manual", p: true, tz: "Beta", c: "enter", z: "Beta", x: 4, y: 5, l: 0 }] });
      expect(pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-item")!.title)
        .toBe("Target: Beta (4,5,0)");
    });

    it("keeps the tag in the navigation tooltip of a tagged seam", () => {
      clickRoom({ ...source, se: [{ o: 0, k: "seam", r: "parsed", p: true, tz: "Beta", tt: 12, c: "enter", z: "Beta", x: 4, y: 5, l: 0 }] });
      expect(pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__seam-item")!.title)
        .toBe("Target tag: 12");
    });

    it("shows the server's reason when I'm here is refused", async () => {
      anchorReply = { ok: false, reason: "session is not connected" };
      clickRoom(source);
      pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__anchor")!.click();
      await vi.waitFor(() => expect(status()).toBe("Anchor failed: session is not connected"));
    });

    it("still reports a successful anchor", async () => {
      clickRoom(source);
      pane.root.querySelector<HTMLButtonElement>(".map-cell-menu__anchor")!.click();
      await vi.waitFor(() => expect(status()).toBe('Anchored at "Mossy Landing" — awaiting confirmation'));
    });
  });
});
