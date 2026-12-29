import { describe, expect, it } from "vitest";

import {
  clipText,
  filterBookmarks,
  parseBookmarks,
  parseWalkAhead,
  parseZoneKnowledge,
  routeCardModel,
  type BookmarkEntry,
} from "./knowledge";
import { parseMapWalk } from "./wsWalk";

// Invented test location: «Лощина проб» with a well, a button shop and a
// glade, and «Посёлок-образец» across a seam.

function bookmark(over: Partial<BookmarkEntry>): BookmarkEntry {
  return {
    zone: "Лощина проб", x: 0, y: 0, l: 0, name: "", label: "", order: 0, room_name: "",
    room_exists: true, hazard: "", strategy: "", dt: false, ...over,
  };
}

describe("room knowledge parsing", () => {
  it("keeps only well-formed zone entries and flags note and battle log", () => {
    expect(parseZoneKnowledge([
      { x: 0, y: 1, l: 0, hazard: "слизни-тестировщики", strategy: "бегом", note: true, battle_log: false, favorite: true, label: "Колодец" },
      { x: "1", y: 0, l: 0 },
      null,
      { x: 2, y: 0, l: -1 },
    ])).toEqual([
      { x: 0, y: 1, l: 0, hazard: "слизни-тестировщики", strategy: "бегом", note: true, battle_log: false, favorite: true, label: "Колодец" },
      { x: 2, y: 0, l: -1, hazard: "", strategy: "", note: false, battle_log: false, favorite: false, label: "" },
    ]);
    expect(parseZoneKnowledge({ not: "a list" })).toEqual([]);
  });

  it("parses the bookmark list envelope", () => {
    const list = parseBookmarks({ ok: true, bookmarks: [
      { zone: "Лощина проб", x: 0, y: 2, l: 0, name: "Пуговицы", label: "Пуговицы", order: 1, room_name: "Лавка стеклянных пуговиц", room_exists: true, hazard: "", strategy: "", dt: false },
      { zone: 5, x: 0, y: 0, l: 0 },
    ] });
    expect(list).toHaveLength(1);
    expect(list[0]).toMatchObject({ name: "Пуговицы", order: 1, room_exists: true });
  });

  it("reads the cell a paused walk stopped before from REST and from the WebSocket", () => {
    const ahead = { zone: "Лощина проб", x: 0, y: 1, l: 0, hint: "Колодец с синей крышкой", hazard: "слизни-тестировщики", strategy: "перейти колодец бегом", step: 2 };
    expect(parseWalkAhead(ahead)).toEqual(ahead);
    expect(parseWalkAhead({ zone: "Лощина проб", x: 0, y: 1, l: 0, hazard: "слизни", step: 2 })).toEqual({ zone: "Лощина проб", x: 0, y: 1, l: 0, hazard: "слизни", step: 2 });
    expect(parseWalkAhead(null)).toBeUndefined();
    expect(parseWalkAhead({ zone: "Лощина проб", x: 0 })).toBeUndefined();
    const ws = parseMapWalk({ walk_active: true, walk_job_id: 4, walk_current: 1, walk_total: 3, walk_state: "paused", walk_can_resume: true, walk_ahead: ahead });
    expect(ws.ahead).toEqual(ahead);
    expect(parseMapWalk({ walk_active: true, walk_state: "running" }).ahead).toBeUndefined();
  });

  it("clips long text on a code point with an ellipsis and flattens whitespace", () => {
    expect(clipText("коротко", 20)).toBe("коротко");
    expect(clipText("один\nдва   три", 50)).toBe("один два три");
    expect(clipText("абвгдеёжзий", 5)).toBe("абвг…");
    expect([...clipText("🐌🐌🐌🐌🐌🐌", 4)]).toHaveLength(4);
  });
});

describe("bookmark search", () => {
  const list = [
    bookmark({ name: "Колодец", room_name: "Колодец с синей крышкой", x: 0, y: 1 }),
    bookmark({ name: "Пуговицы", room_name: "Лавка стеклянных пуговиц", y: 2, l: 0 }),
    bookmark({ name: "Чердак мельницы", zone: "Посёлок-образец", l: 2 }),
    bookmark({ name: "Ёлочная лавка", zone: "Посёлок-образец", l: -1 }),
  ];
  const names = (q: string) => filterBookmarks(list, q).map((b) => b.name);

  it("matches the name, the room name and the zone, case-insensitively, keeping the order", () => {
    expect(names("")).toEqual(["Колодец", "Пуговицы", "Чердак мельницы", "Ёлочная лавка"]);
    expect(names("КОЛОДЕЦ")).toEqual(["Колодец"]);
    expect(names("стеклянных")).toEqual(["Пуговицы"]);
    expect(names("посёлок")).toEqual(["Чердак мельницы", "Ёлочная лавка"]);
  });

  it("reads ё as е, as the server search does", () => {
    expect(names("елочная")).toEqual(["Ёлочная лавка"]);
    expect(names("поселок")).toEqual(["Чердак мельницы", "Ёлочная лавка"]);
  });

  it("matches a number against the floor and needs every word", () => {
    expect(names("2")).toEqual(["Чердак мельницы"]);
    expect(names("-1")).toEqual(["Ёлочная лавка"]);
    expect(names("посёлок 2")).toEqual(["Чердак мельницы"]);
    expect(names("лавка лощина")).toEqual(["Пуговицы"]);
    expect(names("нигде")).toEqual([]);
  });
});

describe("route card model", () => {
  it("shapes a reachable route: steps, zones, passages, delays, warnings and conditions", () => {
    const model = routeCardModel({
      reachable: true, doors: 1, locked: 1, delayed_openings: 1, open_delay_ms: 1500,
      steps: [{ step: 1, zone: "Лощина проб" }, { step: 2, zone: "Лощина проб" }, { step: 3, zone: "Посёлок-образец", portal: true }],
      zones: ["Лощина проб", "Посёлок-образец"], portals: 1,
      warnings: [
        { step: 2, zone: "Лощина проб", x: 0, y: 1, l: 0, hint: "Колодец с синей крышкой", hazard: "слизни-тестировщики", strategy: "перейти колодец бегом" },
        { step: 3, zone: "Посёлок-образец", x: 0, y: 0, l: 0, hint: "Чердак", hazard: "", strategy: "поздороваться с мельником" },
      ],
      conditional_traps: [{ zone: "Лощина проб", x: 1, y: 1, l: 0, var: "fly", value: "1" }, { zone: "Лощина проб", x: 1, y: 2, l: 0, var: "fly", value: "1" }],
    });
    expect(model).toEqual({
      kind: "ready", steps: 3, zones: ["Лощина проб", "Посёлок-образец"], portals: 1, doors: 1, locked: 1,
      delayed: 1, delayMS: 1500, hazards: 1, conditions: ["fly = 1"],
      warnings: [
        { step: 2, zone: "Лощина проб", x: 0, y: 1, l: 0, hint: "Колодец с синей крышкой", hazard: "слизни-тестировщики", strategy: "перейти колодец бегом" },
        { step: 3, zone: "Посёлок-образец", x: 0, y: 0, l: 0, hint: "Чердак", hazard: "", strategy: "поздороваться с мельником" },
      ],
    });
  });

  it("blocks the walk with the reason: already here, death-trap target, no room, the server's reason", () => {
    expect(routeCardModel({ reachable: true, here: true, steps: [] })).toEqual({ kind: "blocked", reason: "here", text: "" });
    expect(routeCardModel({ reachable: false, dt: true, reason: "target is a death trap" })).toEqual({ kind: "blocked", reason: "dt", text: "" });
    expect(routeCardModel({ reachable: false, no_room: true, reason: "no route" })).toEqual({ kind: "blocked", reason: "no_room", text: "" });
    expect(routeCardModel({ reachable: false, vetoed_only: true, reason: "only through your no-route marks" }))
      .toEqual({ kind: "blocked", reason: "server", text: "only through your no-route marks" });
  });
});
