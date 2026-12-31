import { afterEach, describe, expect, it, vi } from "vitest";

import { AddRoomDialog, addRoomDoneText, addRoomLine, addRoomPreviewNotes, addRoomPreviewText, checkAddRoom, sourceExitCase, type AddRoomLine } from "./addRoom";
import { createMapperI18n } from "./i18n";
import type { SlimRoom } from "./types";

// Invented test location: a porch with a shed to its north.
function room(over: Partial<SlimRoom>): SlimRoom {
  return {
    z: "Tin Hamlet", t: null, h: "Sandy Porch", x: 0, y: 0, l: 0, e: ["N"], d: [], me: [], ch: 1, p: false, i: null, s: false,
    dx: 0, dy: 0, dl: 0, img: 0, se: [], m: [], mb: [], g: [], gf: [], ...over,
  };
}
const porch = room({});
const shed = room({ h: "Rope Shed", x: -1 });
const roomAt = (cell: { x: number; y: number; l: number }) =>
  [porch, shed].find((r) => r.x === cell.x && r.y === cell.y && r.l === cell.l);
const en = createMapperI18n("en");
const ru = createMapperI18n("ru");
const all = ["N", "S", "E", "W", "U", "D"];

describe("add room line and refusals", () => {
  it("walks the passage cell by cell to the new room", () => {
    expect(addRoomLine(porch, "S", 3)).toEqual({ pipes: [{ x: 1, y: 0, l: 0 }, { x: 2, y: 0, l: 0 }], target: { x: 3, y: 0, l: 0 } });
    expect(addRoomLine(porch, "E", 1)).toEqual({ pipes: [], target: { x: 0, y: 1, l: 0 } });
    expect(addRoomLine(porch, "D", 1)).toEqual({ pipes: [], target: { x: 0, y: 0, l: -1 } });
    expect(addRoomLine(porch, "X", 1)).toBeNull();
  });

  it("gives the server's refusals before the click", () => {
    const base = { source: porch, dir: "S", length: 1, command: "", directions: all, roomAt };
    expect(checkAddRoom(base, en).blocked).toBeNull();
    expect(checkAddRoom({ ...base, source: room({ p: true, h: "" }) }, en).blocked).toBe("Blocked: this cell is a corridor — add rooms from a real room");
    expect(checkAddRoom({ ...base, dir: "NE" }, en).blocked).toBe("Blocked: NE is not a movement of this room format");
    expect(checkAddRoom({ ...base, length: 0 }, en).blocked).toBe("Blocked: the length must be a whole number from 1 to 30");
    expect(checkAddRoom({ ...base, length: 31 }, en).blocked).toContain("from 1 to 30");
    expect(checkAddRoom({ ...base, length: 2.5 }, en).blocked).toContain("whole number");
    expect(checkAddRoom({ ...base, dir: "U", length: 2 }, en).blocked).toBe("Blocked: only a north, south, east or west passage can be longer than one cell");
    expect(checkAddRoom({ ...base, length: 2, command: "swim" }, en).blocked).toBe("Blocked: a traversal command needs a passage of one cell");
    expect(checkAddRoom({ ...base, dir: "N", length: 3 }, en).blocked).toBe("Blocked: (-1,0,0) already holds a room");
    expect(checkAddRoom({ ...base, dir: "N", length: 3 }, ru).blocked).toBe("Нельзя: в (-1,0,0) уже есть комната");
    // Unknown directions (dry run not answered yet) do not block by themselves.
    expect(checkAddRoom({ ...base, directions: null }, en).blocked).toBeNull();
  });

  it("says how the passage leaves the source room and when the room is on another floor", () => {
    // Porch prints N only: a passage south is a hidden exit, north follows the printed one.
    expect(sourceExitCase(porch, "S", "")).toBe("hidden");
    expect(sourceExitCase(porch, "N", "")).toBe("printed");
    expect(sourceExitCase(porch, "S", "pull lever")).toBeNull();
    // No connectivity data at all: the write leaves it alone, nothing to say.
    expect(sourceExitCase(room({ e: [], ch: 0 }), "S", "")).toBeNull();
    // edirs without ch bits decide by membership.
    expect(sourceExitCase(room({ e: ["S"], ch: 0 }), "S", "")).toBe("printed");
    expect(sourceExitCase(room({ e: ["S"], ch: 0 }), "E", "")).toBe("hidden");
    const up = addRoomLine(porch, "U", 1)!;
    expect(addRoomPreviewNotes(porch, up, "U", "", ru)).toEqual([
      "на этаже выше (уровень 1)",
      "у комнаты «Sandy Porch» в игре нет выхода U: проход станет скрытым, а выходы комнаты останутся как в игре",
    ]);
    expect(addRoomPreviewNotes(porch, addRoomLine(porch, "N", 1)!, "N", "", en)).toEqual(["the passage follows the N exit 'Sandy Porch' prints"]);
    expect(addRoomPreviewNotes(porch, addRoomLine(porch, "S", 1)!, "S", "pull lever", en)).toEqual([]);
  });

  it("previews and reports the corridor with plural forms", () => {
    const near = addRoomLine(porch, "S", 1)!;
    const long = addRoomLine(porch, "S", 3)!;
    const five = addRoomLine(porch, "S", 6)!;
    expect(addRoomPreviewText(near, en)).toBe("The room will be placed at (1,0,0), in the neighbouring cell");
    expect(addRoomPreviewText(long, en)).toBe("The room will be placed at (3,0,0); a corridor of 2 cells between");
    expect(addRoomPreviewText(long, ru)).toBe("Комната встанет в (3,0,0); коридор из 2 клеток");
    expect(addRoomPreviewText(addRoomLine(porch, "S", 2)!, ru)).toBe("Комната встанет в (2,0,0); коридор из 1 клетки");
    expect(addRoomPreviewText(five, ru)).toBe("Комната встанет в (6,0,0); коридор из 5 клеток");
    expect(addRoomDoneText(long, en)).toBe("Room added at (3,0,0) with a corridor of 2 cells; Undo is in the cell menu");
    expect(addRoomDoneText(near, ru)).toBe("Комната добавлена в (1,0,0); отменить можно в меню клетки");
  });
});

type Call = { url: string; body: Record<string, unknown> };

function fakeFetch(replies: Array<{ status?: number; json?: unknown; text?: string; code?: string }>) {
  const calls: Call[] = [];
  const impl = vi.fn(async (url: string, init?: RequestInit) => {
    calls.push({ url, body: JSON.parse(String(init?.body ?? "{}")) });
    const reply = replies.shift() ?? { json: {} };
    const status = reply.status ?? 200;
    return new Response(reply.text ?? JSON.stringify(reply.json ?? {}), {
      status,
      headers: reply.code ? { "X-RubyMUD-Reason-Code": reply.code } : {},
    });
  });
  return { calls, impl: impl as unknown as typeof fetch };
}

function openDialog(replies: Parameters<typeof fakeFetch>[0], locale = "en") {
  const host = document.createElement("div");
  document.body.appendChild(host);
  const previews: Array<{ line: AddRoomLine | null; dir: string; blocked: boolean }> = [];
  const added = vi.fn();
  const closed = vi.fn();
  const { calls, impl } = fakeFetch(replies);
  const dialog = new AddRoomDialog({
    host, i18n: createMapperI18n(locale), sessionID: 4, source: porch, roomAt,
    onPreview: (line, dir, blocked) => previews.push({ line, dir, blocked }),
    onAdded: added, onClose: closed, fetchImpl: impl,
  });
  const q = <T extends HTMLElement>(sel: string) => dialog.dialog.querySelector<T>(sel)!;
  return {
    dialog, host, previews, added, closed, calls,
    dir: q<HTMLSelectElement>(".map-add-room__dir"),
    length: q<HTMLInputElement>(".map-add-room__length"),
    name: q<HTMLInputElement>(".map-add-room__name"),
    command: q<HTMLInputElement>(".map-add-room__command"),
    preview: q<HTMLParagraphElement>(".map-add-room__preview"),
    submit: q<HTMLButtonElement>(".map-add-room__submit"),
  };
}

function set(el: HTMLInputElement | HTMLSelectElement, value: string) {
  el.value = value;
  el.dispatchEvent(new Event("input", { bubbles: true }));
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

afterEach(() => { document.body.replaceChildren(); });

describe("add room dialog", () => {
  it("offers the room format's directions, previews the line and submits it fenced on the revision", async () => {
    const d = openDialog([
      { json: { directions: all, revision: 7, max_length: 30, map_set_id: 12 } },
      { json: { created: true, set_id: 9, target: { zone: "Tin Hamlet", x: 3, y: 0, l: 0 }, pipes: [{}, {}], source_exit_added: true, hidden_exit: false } },
    ]);
    expect(d.preview.textContent).toBe("Loading the directions of this room format…");
    await d.dialog.open();
    expect(document.getElementById(d.dialog.dialog.getAttribute("aria-labelledby")!)?.textContent).toBe("Add room");
    expect(document.getElementById(d.dir.getAttribute("aria-labelledby")!)?.textContent).toBe("Direction");
    expect(d.calls[0]).toEqual({ url: "/api/sessions/4/map-room-add", body: { zone: "Tin Hamlet", x: 0, y: 0, l: 0, dry_run: true } });
    const options = [...d.dir.options];
    expect(options.map((o) => o.value)).toEqual(all);
    // North is taken by the shed: disabled, with the reason.
    expect(options[0]!.disabled).toBe(true);
    expect(options[0]!.textContent).toBe("north (N) — Blocked: (-1,0,0) already holds a room");
    expect(d.dir.value).toBe("S");
    expect(document.activeElement).toBe(d.dir);
    // The porch lists only N: the write gives it the S exit, and the preview says so.
    expect(d.preview.textContent).toBe("The room will be placed at (1,0,0), in the neighbouring cell; 'Sandy Porch' does not print a S exit: the passage will be a hidden exit and the room's exits stay as the game prints them");

    set(d.length, "3");
    expect(d.preview.textContent).toBe("The room will be placed at (3,0,0); a corridor of 2 cells between; 'Sandy Porch' does not print a S exit: the passage will be a hidden exit and the room's exits stay as the game prints them");
    expect(d.preview.dataset.error).toBe("false");
    expect(d.previews.at(-1)).toEqual({ line: { pipes: [{ x: 1, y: 0, l: 0 }, { x: 2, y: 0, l: 0 }], target: { x: 3, y: 0, l: 0 } }, dir: "S", blocked: false });
    expect(d.command.disabled).toBe(true);
    set(d.name, "  Echo Room ");
    d.submit.click();
    await flush();
    await flush();
    expect(d.calls[1]!.body).toEqual({ zone: "Tin Hamlet", x: 0, y: 0, l: 0, dir: "S", length: 3, hint: "Echo Room", command: "", expected_revision: 7, map_set_id: 12 });
    expect(d.added).toHaveBeenCalledTimes(1);
    expect(d.added.mock.calls[0]![1]).toEqual({ pipes: [{ x: 1, y: 0, l: 0 }, { x: 2, y: 0, l: 0 }], target: { x: 3, y: 0, l: 0 } });
    expect(d.closed).toHaveBeenCalled();
    expect(d.host.querySelector(".map-add-room")).toBeNull();
    expect(d.previews.at(-1)).toEqual({ line: null, dir: "", blocked: false });
  });

  it("keeps length 1 for up, down and diagonals, and blocks a long passage with a command", async () => {
    const d = openDialog([{ json: { directions: all, revision: 1 } }]);
    await d.dialog.open();
    set(d.length, "4");
    set(d.dir, "D");
    expect(d.length.disabled).toBe(true);
    expect(d.length.value).toBe("1");
    expect(d.command.disabled).toBe(false);
    expect(d.preview.textContent).toBe("The room will be placed at (0,0,-1), in the neighbouring cell; on the floor below (level -1); 'Sandy Porch' does not print a D exit: the passage will be a hidden exit and the room's exits stay as the game prints them");
    // With a traversal command the passage is a hidden exit: the porch's text stays.
    set(d.command, "pull lever");
    expect(d.preview.textContent).toBe("The room will be placed at (0,0,-1), in the neighbouring cell; on the floor below (level -1)");
    set(d.command, "");
    set(d.dir, "S");
    set(d.length, "31");
    expect(d.preview.textContent).toBe("Blocked: the length must be a whole number from 1 to 30");
    expect(d.preview.dataset.error).toBe("true");
    expect(d.submit.disabled).toBe(true);
    expect(d.previews.at(-1)!.line).toBeNull();
  });

  it("shows the server's refusal inline and refreshes the revision when the map changed", async () => {
    const d = openDialog([
      { json: { directions: all, revision: 3 } },
      { status: 409, text: "the map changed while the dialog was open — check the cells and add the room again", code: "mapper.add_room.stale_revision" },
      { json: { directions: all, revision: 5 } },
      { json: { created: true, set_id: 1, target: { zone: "Tin Hamlet", x: 1, y: 0, l: 0 }, pipes: [], source_exit_added: true, hidden_exit: false } },
    ]);
    await d.dialog.open();
    d.submit.click();
    await flush();
    await flush();
    await flush();
    expect(d.preview.textContent).toBe("Room was not added: the map changed while the dialog was open — check the cells and add the room again");
    expect(d.preview.dataset.error).toBe("true");
    expect(d.added).not.toHaveBeenCalled();
    expect(d.dialog.isOpen()).toBe(true);
    expect(d.calls[2]!.body.dry_run).toBe(true);
    // Ctrl+Enter submits again, now fenced on the fresh revision.
    d.dialog.dialog.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true }));
    await flush();
    await flush();
    expect(d.calls[3]!.body.expected_revision).toBe(5);
    expect(d.added).toHaveBeenCalledTimes(1);
  });

  // While the write is in flight Add is disabled, which drops the browser's
  // focus to <body>; Escape must still close the dialog after a refusal.
  it("keeps the focus inside and closes on Escape after a refused write", async () => {
    const d = openDialog([
      { json: { directions: all, revision: 3 } },
      { status: 409, text: "the cell is taken", code: "mapper.add_room.occupied" },
      { json: { directions: all, revision: 3 } },
    ]);
    await d.dialog.open();
    d.submit.focus();
    d.submit.click();
    // The focus never leaves the dialog while Add is disabled.
    expect(d.submit.disabled).toBe(true);
    expect(document.activeElement).not.toBe(d.submit);
    expect(d.dialog.dialog.contains(document.activeElement)).toBe(true);
    await flush();
    await flush();
    await flush();
    expect(d.preview.textContent).toBe("Room was not added: the cell is taken");
    // Whatever else drops it there, Escape on <body> closes the dialog.
    (document.activeElement as HTMLElement | null)?.blur();
    document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    expect(d.dialog.isOpen()).toBe(false);
    expect(d.closed).toHaveBeenCalled();
  });

  it("treats a changed map set like a stale revision: shows the reason and refences on the new set", async () => {
    const d = openDialog([
      { json: { directions: all, revision: 3, map_set_id: 5 } },
      { status: 409, text: "the session's active map set changed (now 6, this edit was for 5); nothing was saved", code: "mapper.knowledge.map_set_changed" },
      { json: { directions: all, revision: 1, map_set_id: 6 } },
      { json: { created: true, set_id: 6, target: { zone: "Tin Hamlet", x: 1, y: 0, l: 0 }, pipes: [], source_exit_added: true, hidden_exit: false } },
    ]);
    await d.dialog.open();
    d.submit.click();
    await flush();
    await flush();
    await flush();
    expect(d.calls[1]!.body.map_set_id).toBe(5);
    expect(d.preview.textContent).toBe("Room was not added: the session's active map set changed (now 6, this edit was for 5); nothing was saved");
    expect(d.preview.dataset.error).toBe("true");
    expect(d.calls[2]!.body.dry_run).toBe(true);
    expect(d.dialog.isOpen()).toBe(true);
    d.submit.click();
    await flush();
    await flush();
    expect(d.calls[3]!.body).toMatchObject({ map_set_id: 6, expected_revision: 1 });
    expect(d.added).toHaveBeenCalledTimes(1);
  });

  it("closes on Escape, keeps Tab inside and reports a dry run failure", async () => {
    const d = openDialog([{ status: 409, text: "session not connected — no live tracker" }], "ru");
    await d.dialog.open();
    expect(d.preview.textContent).toBe("Здесь нельзя добавить комнату: session not connected — no live tracker");
    expect(d.submit.disabled).toBe(true);
    const cancel = d.dialog.dialog.querySelector<HTMLButtonElement>(".map-add-room__cancel")!;
    cancel.focus();
    d.dialog.dialog.dispatchEvent(new KeyboardEvent("keydown", { key: "Tab", bubbles: true }));
    expect(document.activeElement).toBe(d.length);
    d.dialog.dialog.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    expect(d.dialog.isOpen()).toBe(false);
    expect(d.closed).toHaveBeenCalled();
  });
});
