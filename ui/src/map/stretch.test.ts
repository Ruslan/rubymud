import { afterEach, describe, expect, it, vi } from "vitest";

import { createMapperI18n } from "./i18n";
import { passageDirections, shiftDoneText, ShiftDialog, shiftSummary, type ShiftPlan, type ShiftPreviewCells, type ShiftTarget } from "./stretch";
import type { SlimRoom } from "./types";

// Invented test location: a yard with a barn to its east and a well to its south.
function room(over: Partial<SlimRoom>): SlimRoom {
  return {
    z: "Clay Farm", t: null, h: "Dusty Yard", x: 0, y: 0, l: 0, e: [], d: [], me: [], ch: 0, p: false, i: null, s: false,
    dx: 0, dy: 0, dl: 0, img: 0, se: [], m: [], mb: [], g: [], gf: [], ...over,
  };
}
const yard = room({ e: ["E", "S"], g: ["E"], gf: [] });
const barn = room({ h: "Red Barn", y: 1, e: ["W"], g: ["W"] });
const well = room({ h: "Old Well", x: 1, e: ["N"], g: [] });
const shed = room({ h: "Tool Shed", y: -1, e: [], g: [] });
const rooms = [yard, barn, well, shed];
const roomAt = (c: { x: number; y: number; l: number }) => rooms.find((r) => r.x === c.x && r.y === c.y && r.l === c.l);
const en = createMapperI18n("en");
const ru = createMapperI18n("ru");

function plan(over: Partial<ShiftPlan> = {}): ShiftPlan {
  return {
    ok: true, revision: 4, zone: "Clay Farm", dir: "E", k: 2,
    moved: [{ x: 0, y: 1, l: 0 }], pipes: [{ x: 0, y: 1, l: 0 }, { x: 0, y: 2, l: 0 }],
    passages: [{ stay: { x: 0, y: 0, l: 0 }, moved: { x: 0, y: 1, l: 0 }, dir: "E" }],
    annotations: 0, inhabitants: 0, layouts: 0, portals: 0, ...over,
  };
}

describe("stretch passage helpers", () => {
  it("offers the passages into a neighbouring room only", () => {
    // East: the barn's row back west counts even without the yard's own. South:
    // only when a row joins them. West: the shed has no passage at all.
    expect(passageDirections(yard, roomAt)).toEqual(["E"]);
    expect(passageDirections(room({ e: ["S"], g: ["S"] }), roomAt)).toEqual(["S", "E"]);
    expect(passageDirections(room({ m: ["W"] }), roomAt)).toEqual(["E", "W"]);
    expect(passageDirections(room({ g: ["N"] }), roomAt)).toEqual(["E"]); // nobody to the north
    const alone = room({ g: ["W"], mb: ["W"] }); // a wall over the face: no passage
    expect(passageDirections(alone, (c) => (c.y === -1 ? shed : undefined))).toEqual([]);
    expect(passageDirections(room({ g: ["N"] }), () => undefined)).toEqual([]);
    const corridor = room({ co: [{ dir: "S", r: "corridor", p: true, z: "Clay Farm", x: 1, y: 0, l: 0, c: "s" }] });
    expect(passageDirections(corridor, (c) => (c.x === 1 ? well : undefined))).toEqual(["S"]);
  });

  it("summarises the plan with plural forms in both languages", () => {
    expect(shiftSummary(plan(), en)).toBe("Shift: 1 room by 2 cells east; stretched: 1 passage, new corridor: 2 cells");
    expect(shiftSummary(plan({ moved: [{ x: 0, y: 3, l: 0 }, { x: 1, y: 3, l: 0 }], k: 1, pipes: [{ x: 0, y: 1, l: 0 }] }), ru))
      .toBe("Сдвиг: 2 комнаты на 1 клетку на восток; удлиняется: 1 проход, новый коридор: 1 клетка");
    expect(shiftSummary(plan({ passages: [], pipes: [], annotations: 2, portals: 1 }), en))
      .toBe("Shift: 1 room by 2 cells east; no passage is stretched; notes, inhabitants and links move with them (3)");
    expect(shiftSummary(plan({ dt_copies: [{ x: 1, y: 3, l: 0 }] }), ru))
      .toBe("Сдвиг: 1 комната на 2 клетки на восток; удлиняется: 1 проход, новый коридор: 2 клетки; отметка ловушки будет продублирована, чтобы проход с обеих сторон остался под защитой (1)");
    // Rooms on other floors are named per floor after the ones on screen.
    const floors = plan({ moved: [{ x: 0, y: 1, l: 0 }, { x: 0, y: 1, l: 1 }, { x: 0, y: 2, l: 1 }, { x: 0, y: 1, l: -1 }] });
    expect(shiftSummary(floors, en, 0)).toBe("Shift: 1 room by 2 cells east; also 1 room on level -1, not shown on this floor; also 2 rooms on level 1, not shown on this floor; stretched: 1 passage, new corridor: 2 cells");
    expect(shiftSummary(floors, ru, 1)).toBe("Сдвиг: 2 комнаты на 2 клетки на восток; ещё 1 комната на этаже -1 — на этом этаже их не видно; ещё 1 комната на этаже 0 — на этом этаже их не видно; удлиняется: 1 проход, новый коридор: 2 клетки");
    expect(shiftSummary(plan(), en, 0)).toBe("Shift: 1 room by 2 cells east; stretched: 1 passage, new corridor: 2 cells");
    expect(shiftDoneText(plan({ k: 5, pipes: new Array(5).fill({ x: 0, y: 0, l: 0 }) }), ru))
      .toBe("Сдвинуто: 1 комната на 5 клеток на восток; новый коридор: 5 клеток; отменить можно в меню клетки");
  });
});

type Call = { url: string; body: Record<string, unknown> };

function fakeFetch(replies: Array<{ status?: number; json?: unknown; text?: string; code?: string }>) {
  const calls: Call[] = [];
  const impl = vi.fn(async (url: string, init?: RequestInit) => {
    calls.push({ url, body: JSON.parse(String(init?.body ?? "{}")) });
    const reply = replies.shift() ?? { json: plan() };
    return new Response(reply.text ?? JSON.stringify(reply.json ?? {}), {
      status: reply.status ?? 200,
      headers: reply.code ? { "X-RubyMUD-Reason-Code": reply.code } : {},
    });
  });
  return { calls, impl: impl as unknown as typeof fetch };
}

function openDialog(replies: Parameters<typeof fakeFetch>[0], target: ShiftTarget = { kind: "passage", from: yard }, directions = ["E", "S"], locale = "en") {
  const host = document.createElement("div");
  document.body.appendChild(host);
  const previews: Array<ShiftPreviewCells | null> = [];
  const shifted = vi.fn();
  const closed = vi.fn();
  const { calls, impl } = fakeFetch(replies);
  const dialog = new ShiftDialog({
    host, i18n: createMapperI18n(locale), sessionID: 6, zone: "Clay Farm", target, directions,
    onPreview: (cells) => previews.push(cells), onShifted: shifted, onClose: closed, fetchImpl: impl,
  });
  const q = <T extends HTMLElement>(sel: string) => dialog.dialog.querySelector<T>(sel)!;
  return {
    dialog, host, previews, shifted, closed, calls,
    dir: q<HTMLSelectElement>(".map-shift__dir"),
    k: q<HTMLInputElement>(".map-shift__k"),
    summary: q<HTMLParagraphElement>(".map-shift__summary"),
    submit: q<HTMLButtonElement>(".map-shift__submit"),
  };
}

function set(el: HTMLInputElement | HTMLSelectElement, value: string) {
  el.value = value;
  el.dispatchEvent(new Event("input", { bubbles: true }));
}

const flush = async () => { for (let i = 0; i < 4; i++) await new Promise((resolve) => setTimeout(resolve, 0)); };

afterEach(() => {
  vi.useRealTimers();
  document.body.replaceChildren();
});

describe("shift dialog", () => {
  it("previews the passage form on the canvas and applies it fenced on the revision", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const d = openDialog([
      { json: plan({ k: 1, pipes: [{ x: 0, y: 1, l: 0 }], moved: [{ x: 0, y: 1, l: 0 }] }) },
      { json: { ...plan(), map_set_id: 2 } },
      { json: { ...plan({ revision: 5 }), shifted: true, set_id: 3, forked_to: 3 } },
    ]);
    const opened = d.dialog.open();
    expect(document.getElementById(d.dialog.dialog.getAttribute("aria-labelledby")!)?.textContent).toBe("Stretch passage");
    expect(document.getElementById(d.dir.getAttribute("aria-labelledby")!)?.textContent).toBe("Passage");
    expect(document.activeElement).toBe(d.dir);
    await opened;
    expect(d.calls[0]).toEqual({ url: "/api/sessions/6/map-rooms-shift", body: { zone: "Clay Farm", dir: "E", k: 1, from: { x: 0, y: 0, l: 0 }, dry_run: true } });
    expect(d.summary.textContent).toBe("Shift: 1 room by 1 cell east; stretched: 1 passage, new corridor: 1 cell");
    // The barn is listed where it stands now and drawn where it lands.
    expect(d.previews.at(-1)).toEqual({ zone: "Clay Farm", dir: "E", moved: [{ x: 0, y: 2, l: 0 }], pipes: [{ x: 0, y: 1, l: 0 }], refused: [], blocked: false });
    expect(d.submit.disabled).toBe(false);

    set(d.k, "2");
    expect(d.submit.disabled).toBe(true); // nothing to apply until the new preview lands
    await vi.advanceTimersByTimeAsync(200);
    expect(d.calls[1]!.body).toEqual({ zone: "Clay Farm", dir: "E", k: 2, from: { x: 0, y: 0, l: 0 }, dry_run: true });
    expect(d.summary.textContent).toBe("Shift: 1 room by 2 cells east; stretched: 1 passage, new corridor: 2 cells");
    // Leaving the field fires change without a new value: the preview stays.
    d.k.dispatchEvent(new Event("change", { bubbles: true }));
    expect(d.submit.disabled).toBe(false);
    d.submit.click();
    await vi.advanceTimersByTimeAsync(0);
    expect(d.calls).toHaveLength(3);
    expect(d.calls[2]!.body).toEqual({ zone: "Clay Farm", dir: "E", k: 2, from: { x: 0, y: 0, l: 0 }, expected_revision: 4, map_set_id: 2 });
    expect(d.shifted).toHaveBeenCalledTimes(1);
    expect(d.shifted.mock.calls[0]![0].revision).toBe(5);
    expect(d.closed).toHaveBeenCalled();
    expect(d.previews.at(-1)).toBeNull();
    expect(d.host.querySelector(".map-shift")).toBeNull();
  });

  it("warns that a loop pushes the whole zone beyond the line and applies only that, explicitly", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const loop = plan({
      line_fallback: true, k: 1,
      moved: [{ x: 0, y: 1, l: 0 }, { x: 1, y: 1, l: 0 }, { x: 0, y: 1, l: 1 }],
      pipes: [{ x: 0, y: 1, l: 0 }, { x: 1, y: 1, l: 0 }],
      passages: [
        { stay: { x: 0, y: 0, l: 0 }, moved: { x: 0, y: 1, l: 0 }, dir: "E" },
        { stay: { x: 1, y: 0, l: 0 }, moved: { x: 1, y: 1, l: 0 }, dir: "E" },
      ],
    });
    const d = openDialog([
      { json: loop },
      { json: plan({ k: 1, pipes: [{ x: 0, y: 1, l: 0 }] }) },
      { json: { ...loop, k: 2 } },
      { json: { ...loop, k: 2, revision: 5, shifted: true, set_id: 3 } },
    ]);
    const note = d.dialog.dialog.querySelector<HTMLParagraphElement>(".map-shift__loop")!;
    expect(note.hidden).toBe(true);
    await d.dialog.open();
    expect(note.hidden).toBe(false);
    expect(note.getAttribute("role")).toBe("alert");
    expect(note.textContent).toBe("This passage is part of a loop, so there is no far side of its own: the WHOLE zone beyond the line will be pushed — 3 rooms (level 0: 2 rooms, level 1: 1 room), 2 passages stretched.");
    expect(d.submit.textContent).toBe("Push the zone beyond the line");
    expect(d.submit.disabled).toBe(false);
    expect(d.previews.at(-1)?.dtCopies).toBeUndefined();
    // A plain plan (another distance) takes the warning and the explicit label away.
    set(d.k, "3");
    await vi.advanceTimersByTimeAsync(200);
    expect(note.hidden).toBe(true);
    expect(d.submit.textContent).toBe("Apply");
    set(d.k, "2");
    await vi.advanceTimersByTimeAsync(200);
    expect(d.submit.textContent).toBe("Push the zone beyond the line");
    d.submit.click();
    await vi.advanceTimersByTimeAsync(0);
    expect(d.calls[3]!.body).toEqual({ zone: "Clay Farm", dir: "E", k: 2, from: { x: 0, y: 0, l: 0 }, expected_revision: 4, line_fallback: true });
    expect(d.shifted).toHaveBeenCalledTimes(1);
  });

  it("says a loop's fallback is blocked when the zone beyond the line cannot move", async () => {
    const d = openDialog([{ json: plan({
      ok: false, line_fallback: true, moved: [{ x: 0, y: 1, l: 0 }], passages: [],
      refused: { reason: "a passage would break", reason_code: "mapper.shift.breaks", cells: [{ x: 0, y: 1, l: 0 }] },
    }) }], { kind: "passage", from: yard }, ["E"], "ru");
    await d.dialog.open();
    const note = d.dialog.dialog.querySelector<HTMLParagraphElement>(".map-shift__loop")!;
    expect(note.hidden).toBe(false);
    expect(note.textContent).toContain("ВСЯ зона за линией — 1 комната (этаж 0: 1 комната)");
    expect(d.summary.textContent).toBe("Нельзя: a passage would break");
    expect(d.submit.disabled).toBe(true);
  });

  it("hands the death-trap mark copies to the canvas", async () => {
    const d = openDialog([{ json: plan({ dt_copies: [{ x: 1, y: 3, l: 0 }] }) }]);
    await d.dialog.open();
    expect(d.previews.at(-1)).toEqual({
      zone: "Clay Farm", dir: "E", moved: [{ x: 0, y: 3, l: 0 }], pipes: [{ x: 0, y: 1, l: 0 }, { x: 0, y: 2, l: 0 }],
      refused: [], blocked: false, dtCopies: [{ x: 1, y: 3, l: 0 }],
    });
  });

  // Apply is disabled while the write is in flight, which drops the
  // browser's focus to <body>; Escape must still close the dialog.
  it("keeps the focus inside and closes on Escape after a refused write", async () => {
    const d = openDialog([
      { json: plan() },
      { status: 409, text: "the shift would take the death-trap guard off a step", code: "mapper.shift.dt_guard" },
      { json: plan() },
    ]);
    await d.dialog.open();
    d.submit.focus();
    d.submit.click();
    expect(document.activeElement).not.toBe(d.submit);
    expect(d.dialog.dialog.contains(document.activeElement)).toBe(true);
    await flush();
    (document.activeElement as HTMLElement | null)?.blur();
    document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    expect(d.dialog.isOpen()).toBe(false);
    expect(d.closed).toHaveBeenCalled();
  });

  it("draws a refusal with its cells and keeps Apply off", async () => {
    const refused = plan({
      ok: false, dir: "N", k: 1, moved: [{ x: 0, y: 0, l: 0 }], pipes: [], passages: [],
      refused: { reason: "the passage at (0, 0, 0) leads north, across the shift east — it would break", reason_code: "mapper.shift.breaks", cells: [{ x: 0, y: 0, l: 0 }], dir: "N" },
    });
    const d = openDialog([{ json: refused }], { kind: "selection", rooms: [{ x: 0, y: 0, l: 0 }] }, ["N", "S", "E", "W"]);
    await d.dialog.open();
    expect(d.calls[0]!.body).toEqual({ zone: "Clay Farm", dir: "N", k: 1, rooms: [{ x: 0, y: 0, l: 0 }], dry_run: true });
    expect(d.summary.textContent).toBe("Blocked: the passage at (0, 0, 0) leads north, across the shift east — it would break");
    expect(d.summary.dataset.error).toBe("true");
    expect(d.previews.at(-1)).toEqual({ zone: "Clay Farm", dir: "N", moved: [{ x: -1, y: 0, l: 0 }], pipes: [], refused: [{ x: 0, y: 0, l: 0 }], blocked: true });
    expect(d.submit.disabled).toBe(true);
    await d.dialog.submit();
    expect(d.calls).toHaveLength(1);
    // A distance out of range never asks the server.
    set(d.k, "31");
    await d.dialog.preview();
    expect(d.summary.textContent).toBe("Blocked: the distance must be a whole number from 1 to 30");
    expect(d.calls).toHaveLength(1);
    expect(d.previews.at(-1)).toBeNull();
  });

  it("re-previews when the map changed and applies on the fresh revision", async () => {
    const d = openDialog([
      { json: plan({ revision: 2 }) },
      { status: 409, text: "the map changed while the dialog was open — preview the shift again", code: "mapper.shift.stale_revision" },
      { json: plan({ revision: 8 }) },
      { json: { ...plan({ revision: 9 }), shifted: true, set_id: 1 } },
    ], { kind: "passage", from: yard }, ["E"], "ru");
    await d.dialog.open();
    expect(d.dir.disabled).toBe(true); // a single passage: nothing to choose
    expect(document.activeElement).toBe(d.k);
    d.submit.click();
    await flush();
    expect(d.calls[2]!.body.dry_run).toBe(true);
    expect(d.summary.textContent).toBe("Карта изменилась, пока был открыт диалог — предпросмотр обновлён; проверьте и примените снова");
    expect(d.shifted).not.toHaveBeenCalled();
    expect(d.submit.disabled).toBe(false);
    d.dialog.dialog.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true }));
    await flush();
    expect(d.calls[3]!.body.expected_revision).toBe(8);
    expect(d.shifted).toHaveBeenCalledTimes(1);
  });

  it("previews again on the set the session is on now when the map set changed", async () => {
    const d = openDialog([
      { json: { ...plan({ revision: 2 }), map_set_id: 5 } },
      { status: 409, text: "the active map set is now 6, not 5", code: "mapper.knowledge.map_set_changed" },
      { json: { ...plan({ revision: 1 }), map_set_id: 6 } },
      { json: { ...plan({ revision: 2 }), shifted: true, set_id: 6 } },
    ]);
    await d.dialog.open();
    d.submit.click();
    await flush();
    expect(d.calls[2]!.body.dry_run).toBe(true);
    expect(d.summary.textContent).toBe("Not shifted: the active map set is now 6, not 5");
    expect(d.submit.disabled).toBe(false);
    d.submit.click();
    await flush();
    expect(d.calls[3]!.body).toMatchObject({ expected_revision: 1, map_set_id: 6 });
    expect(d.shifted).toHaveBeenCalledTimes(1);
  });

  it("closes on Escape, keeps Tab inside and reports a failed dry run", async () => {
    const d = openDialog([{ status: 409, text: "session not connected — no live tracker" }]);
    await d.dialog.open();
    expect(d.summary.textContent).toBe("Cannot shift here: session not connected — no live tracker");
    expect(d.submit.disabled).toBe(true);
    const cancel = d.dialog.dialog.querySelector<HTMLButtonElement>(".map-shift__cancel")!;
    cancel.focus();
    d.dialog.dialog.dispatchEvent(new KeyboardEvent("keydown", { key: "Tab", bubbles: true }));
    expect(document.activeElement).toBe(d.dir);
    d.dialog.dialog.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    expect(d.dialog.isOpen()).toBe(false);
    expect(d.closed).toHaveBeenCalled();
  });
});
