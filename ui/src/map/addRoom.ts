import { escapeWhenFocusLost, setDisabledKeepingFocus } from "./dialogFocus";
import { fetchWithToken } from "../dom";
import { stepDelta } from "./geometry";
import type { MapperI18n, MapperMessageKey } from "./i18n";
import type { SlimRoom } from "./types";

// «Add room…» / «Добавить комнату…»: a placeholder room in a direction from a
// real room, optionally at the end of a long passage the server writes as
// legacy pipe cells (POST map-room-add, storage.TopoAddRoom). This module holds
// the pure line/blocking logic and the dialog; the pane only opens it, draws
// its preview cells and reports the outcome.

export const ADD_ROOM_MAX_LENGTH = 30;
const CARDINAL = new Set(["N", "S", "E", "W"]);
export const STALE_REVISION_CODE = "mapper.add_room.stale_revision";
// The session's active map set is no longer the one the dialog was opened on.
export const MAP_SET_CHANGED_CODE = "mapper.knowledge.map_set_changed";
let addRoomFieldSeq = 0;

const DIR_NAME_KEY: Readonly<Record<string, MapperMessageKey>> = {
  N: "dirN", S: "dirS", E: "dirE", W: "dirW", U: "dirU", D: "dirD",
  NE: "dirNE", NW: "dirNW", SE: "dirSE", SW: "dirSW",
};

export interface Cell { x: number; y: number; l: number }

export interface AddRoomLine {
  pipes: Cell[];
  target: Cell;
}

export interface AddRoomInput {
  source: SlimRoom;
  dir: string;
  length: number;
  command: string;
  // The directions of the session's room format, or null while unknown.
  directions: readonly string[] | null;
  roomAt: (cell: Cell) => SlimRoom | undefined;
}

export interface AddRoomCheck {
  line: AddRoomLine | null;
  // Localized reason the write would be refused, or null when it can go.
  blocked: string | null;
}

// The cells the server would write: the corridor cells between the rooms in
// walking order, and the new room. null for an unknown direction.
export function addRoomLine(source: Cell, dir: string, length: number): AddRoomLine | null {
  const d = stepDelta(dir);
  if (!d || !Number.isInteger(length) || length < 1) return null;
  const pipes: Cell[] = [];
  for (let i = 1; i < length; i++) pipes.push({ x: source.x + i * d.dx, y: source.y + i * d.dy, l: source.l + i * d.dl });
  return { pipes, target: { x: source.x + length * d.dx, y: source.y + length * d.dy, l: source.l + length * d.dl } };
}

export function coordsText(c: Cell): string {
  return `${c.x},${c.y},${c.l}`;
}

// The same refusals the server gives, checked against the loaded zone so the
// dialog can say why before the click. The server stays authoritative.
export function checkAddRoom(input: AddRoomInput, i18n: MapperI18n): AddRoomCheck {
  const { source, dir, length, command } = input;
  if (source.p) return { line: null, blocked: i18n.t("addRoomBlockedPipe") };
  if (input.directions && !input.directions.includes(dir)) {
    return { line: null, blocked: i18n.t("addRoomBlockedDirection", { dir }) };
  }
  if (!Number.isInteger(length) || length < 1 || length > ADD_ROOM_MAX_LENGTH) {
    return { line: null, blocked: i18n.t("addRoomBlockedLength", { max: ADD_ROOM_MAX_LENGTH }) };
  }
  if (length > 1 && !CARDINAL.has(dir)) return { line: null, blocked: i18n.t("addRoomBlockedLong") };
  if (length > 1 && command.trim() !== "") return { line: null, blocked: i18n.t("addRoomBlockedLongCommand") };
  const line = addRoomLine(source, dir, length);
  if (!line) return { line: null, blocked: i18n.t("addRoomBlockedDirection", { dir }) };
  for (const cell of [...line.pipes, line.target]) {
    if (input.roomAt(cell)) return { line, blocked: i18n.t("addRoomBlockedOccupied", { coords: coordsText(cell) }) };
  }
  return { line, blocked: null };
}

export function addRoomPreviewText(line: AddRoomLine, i18n: MapperI18n): string {
  const coords = coordsText(line.target);
  return line.pipes.length === 0
    ? i18n.t("addRoomPreviewNear", { coords })
    : i18n.plural("addRoomPreviewCorridor", line.pipes.length, { coords });
}

const CH_BIT: Readonly<Record<string, number>> = { N: 0, S: 1, E: 2, W: 3, U: 4, D: 5, NE: 6, NW: 7, SE: 8, SW: 9 };

// How the passage leaves the source room without a traversal command
// (storage add_room.go; mirrors RoomHasExplicitExits and RoomExitsInDir):
// "printed" — the room prints dir, the passage follows that exit; "hidden" —
// the room's exits are known and lack dir, so the passage is a hidden exit
// and its exits line stays as the game prints it; null — a command (hidden
// with its phrase, explained by the field's help) or a room with no exit data.
export function sourceExitCase(source: SlimRoom, dir: string, command: string): "printed" | "hidden" | null {
  if (command.trim() !== "") return null;
  if (source.ch === 0 && source.e.length === 0) return null;
  let prints: boolean;
  if (source.ch !== 0) {
    const bit = CH_BIT[dir];
    prints = bit !== undefined && (source.ch & (1 << bit)) !== 0;
  } else {
    prints = source.e.includes(dir);
  }
  return prints ? "printed" : "hidden";
}

// What the preview line adds after where the room goes: the floor it lands on
// when that is not the one shown (U/D draw nothing on this floor), and how the
// passage leaves the source room (sourceExitCase).
export function addRoomPreviewNotes(source: SlimRoom, line: AddRoomLine, dir: string, command: string, i18n: MapperI18n): string[] {
  const notes: string[] = [];
  if (line.target.l < source.l) notes.push(i18n.t("addRoomPreviewBelow", { level: line.target.l }));
  if (line.target.l > source.l) notes.push(i18n.t("addRoomPreviewAbove", { level: line.target.l }));
  const exitCase = sourceExitCase(source, dir, command);
  const room = source.h || i18n.t("unnamed");
  if (exitCase === "printed") notes.push(i18n.t("addRoomPreviewPrinted", { room, dir }));
  if (exitCase === "hidden") notes.push(i18n.t("addRoomPreviewHidden", { room, dir }));
  return notes;
}

export function addRoomDoneText(line: AddRoomLine, i18n: MapperI18n): string {
  const coords = coordsText(line.target);
  return line.pipes.length === 0
    ? i18n.t("addRoomDoneNear", { coords })
    : i18n.plural("addRoomDone", line.pipes.length, { coords });
}

export interface AddRoomResult {
  created: boolean;
  set_id: number;
  target: { zone: string; x: number; y: number; l: number };
  pipes: Array<{ zone: string; x: number; y: number; l: number }>;
  source_exit_added: boolean;
  hidden_exit: boolean;
  forked_to?: number;
}

export interface AddRoomDialogOptions {
  host: HTMLElement;
  i18n: MapperI18n;
  sessionID: number;
  source: SlimRoom;
  roomAt: (cell: Cell) => SlimRoom | undefined;
  // The cells to draw on the canvas (null clears them).
  onPreview: (line: AddRoomLine | null, dir: string, blocked: boolean) => void;
  onAdded: (result: AddRoomResult, line: AddRoomLine) => void;
  onClose: () => void;
  fetchImpl?: typeof fetchWithToken;
}

// The modal dialog. One instance per opening; close() tears it down.
export class AddRoomDialog {
  readonly backdrop: HTMLDivElement;
  readonly dialog: HTMLDialogElement;
  private readonly dirSelect: HTMLSelectElement;
  private readonly lengthInput: HTMLInputElement;
  private readonly nameInput: HTMLInputElement;
  private readonly commandInput: HTMLInputElement;
  private readonly result: HTMLParagraphElement;
  private readonly submitButton: HTMLButtonElement;
  private directions: string[] | null = null;
  private revision: number | null = null;
  private mapSetID: number | null = null;
  private busy = false;
  // Escape on <body> (escapeWhenFocusLost) while open.
  private removeEscape: (() => void) | null = null;
  private closed = false;
  private serverError = "";
  private readonly opener: HTMLElement | null;
  private readonly fetchImpl: typeof fetchWithToken;

  constructor(private readonly opts: AddRoomDialogOptions) {
    const { i18n, source } = opts;
    this.fetchImpl = opts.fetchImpl ?? fetchWithToken;
    this.opener = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    this.backdrop = document.createElement("div");
    this.backdrop.className = "map-zone-dialog-backdrop map-add-room-backdrop";
    this.dialog = document.createElement("dialog");
    this.dialog.className = "map-zone-dialog map-add-room";
    const titleID = `map-add-room-${++addRoomFieldSeq}`;
    this.dialog.setAttribute("aria-labelledby", titleID);
    this.backdrop.appendChild(this.dialog);

    const form = document.createElement("form");
    form.method = "dialog";
    form.className = "map-add-room__form";
    this.dialog.appendChild(form);
    const title = document.createElement("h2");
    title.id = titleID;
    title.textContent = i18n.t("addRoomDialog");
    form.appendChild(title);
    const from = document.createElement("div");
    from.className = "map-zone-dialog__source";
    from.textContent = i18n.t("addRoomFrom", { room: source.h || i18n.t("unnamed"), coords: coordsText(source) });
    form.appendChild(from);

    this.dirSelect = document.createElement("select");
    this.dirSelect.className = "map-add-room__dir";
    this.dirSelect.disabled = true;
    form.appendChild(this.labelled(i18n.t("addRoomDirection"), this.dirSelect));

    this.lengthInput = document.createElement("input");
    this.lengthInput.type = "number";
    this.lengthInput.className = "map-add-room__length";
    this.lengthInput.min = "1";
    this.lengthInput.max = String(ADD_ROOM_MAX_LENGTH);
    this.lengthInput.step = "1";
    this.lengthInput.value = "1";
    this.lengthInput.inputMode = "numeric";
    form.appendChild(this.labelled(i18n.t("addRoomLength"), this.lengthInput, i18n.t("addRoomLengthHelp")));

    this.nameInput = document.createElement("input");
    this.nameInput.type = "text";
    this.nameInput.className = "map-add-room__name";
    this.nameInput.maxLength = 2048;
    this.nameInput.autocomplete = "off";
    form.appendChild(this.labelled(i18n.t("addRoomName"), this.nameInput));

    this.commandInput = document.createElement("input");
    this.commandInput.type = "text";
    this.commandInput.className = "map-add-room__command";
    this.commandInput.maxLength = 512;
    this.commandInput.autocomplete = "off";
    form.appendChild(this.labelled(i18n.t("addRoomCommand"), this.commandInput, i18n.t("addRoomCommandHelp")));

    this.result = document.createElement("p");
    this.result.className = "map-zone-dialog__result map-add-room__preview";
    this.result.setAttribute("aria-live", "polite");
    this.result.textContent = i18n.t("addRoomLoading");
    form.appendChild(this.result);

    const actions = document.createElement("div");
    actions.className = "map-zone-dialog__actions";
    const cancel = document.createElement("button");
    cancel.type = "button";
    cancel.className = "map-add-room__cancel";
    cancel.textContent = i18n.t("cancel");
    cancel.addEventListener("click", () => this.close());
    this.submitButton = document.createElement("button");
    this.submitButton.type = "submit";
    this.submitButton.className = "map-add-room__submit";
    this.submitButton.textContent = i18n.t("addRoomSubmit");
    setDisabledKeepingFocus(this.submitButton, true, this.dialog);
    actions.append(cancel, this.submitButton);
    form.appendChild(actions);

    form.addEventListener("submit", (event) => {
      event.preventDefault();
      void this.submit();
    });
    for (const input of [this.dirSelect, this.lengthInput, this.nameInput, this.commandInput]) {
      input.addEventListener("input", () => this.refresh(true));
      input.addEventListener("change", () => this.refresh(true));
    }
    this.dialog.addEventListener("cancel", (event) => {
      event.preventDefault();
      this.close();
    });
    this.dialog.addEventListener("keydown", (event) => this.onKeydown(event));
    this.backdrop.addEventListener("mousedown", (event) => {
      if (event.target === this.backdrop) this.close();
    });
  }

  // The caption names the control and the help describes it, both by id: the
  // wrapping label alone would fold the select's option text and the help into
  // the accessible name.
  private labelled(text: string, control: HTMLElement, help?: string): HTMLLabelElement {
    const label = document.createElement("label");
    const caption = document.createElement("span");
    caption.id = `map-add-room-${++addRoomFieldSeq}`;
    caption.textContent = text;
    control.setAttribute("aria-labelledby", caption.id);
    label.append(caption, control);
    if (help) {
      const note = document.createElement("small");
      note.className = "map-add-room__help";
      note.id = `map-add-room-${++addRoomFieldSeq}`;
      note.textContent = help;
      control.setAttribute("aria-describedby", note.id);
      label.appendChild(note);
    }
    return label;
  }

  // Mount, show and ask the server for the room format's directions and the
  // revision the write will be fenced on.
  async open(): Promise<void> {
    this.opts.host.appendChild(this.backdrop);
    this.removeEscape = escapeWhenFocusLost(() => !this.closed, () => this.close());
    // Not showModal: the top layer would cover the map and its preview cells.
    // The backdrop still takes the pane's clicks, and Tab stays inside.
    if (typeof this.dialog.show === "function") {
      try { this.dialog.show(); } catch { this.dialog.setAttribute("open", ""); }
    } else {
      this.dialog.setAttribute("open", "");
    }
    await this.loadOptions();
    if (!this.closed) this.dirSelect.focus();
  }

  private async loadOptions(): Promise<void> {
    const { source } = this.opts;
    try {
      const res = await this.fetchImpl(`/api/sessions/${this.opts.sessionID}/map-room-add`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ zone: source.z, x: source.x, y: source.y, l: source.l, dry_run: true }),
      });
      if (!res.ok) throw new Error((await res.text()).trim() || `HTTP ${res.status}`);
      const data = await res.json() as { directions?: string[]; revision?: number; map_set_id?: number };
      if (this.closed) return;
      this.directions = Array.isArray(data.directions) ? data.directions : [];
      this.revision = typeof data.revision === "number" ? data.revision : null;
      this.mapSetID = typeof data.map_set_id === "number" ? data.map_set_id : null;
      this.fillDirections();
      this.refresh(false);
    } catch (err) {
      if (this.closed) return;
      this.showResult(this.opts.i18n.t("addRoomUnavailable", { reason: err instanceof Error ? err.message : String(err) }), true);
    }
  }

  // One option per direction of the room format; a direction whose very next
  // cell is taken is disabled with the reason (no passage can go through it).
  private fillDirections(): void {
    const { i18n, source } = this.opts;
    const previous = this.dirSelect.value;
    this.dirSelect.replaceChildren();
    let firstFree = "";
    for (const dir of this.directions ?? []) {
      const option = document.createElement("option");
      option.value = dir;
      const name = i18n.t(DIR_NAME_KEY[dir] ?? "dirN");
      const check = checkAddRoom({ source, dir, length: 1, command: "", directions: this.directions, roomAt: this.opts.roomAt }, i18n);
      if (check.blocked) {
        option.disabled = true;
        option.textContent = i18n.t("addRoomDirectionBlocked", { name, dir, reason: check.blocked });
        option.title = check.blocked;
      } else {
        option.textContent = i18n.t("addRoomDirectionOption", { name, dir });
        if (!firstFree) firstFree = dir;
      }
      this.dirSelect.appendChild(option);
    }
    this.dirSelect.value = previous && (this.directions ?? []).includes(previous) ? previous : firstFree || (this.directions?.[0] ?? "");
    this.dirSelect.disabled = (this.directions ?? []).length === 0;
  }

  private current(): AddRoomInput {
    return {
      source: this.opts.source,
      dir: this.dirSelect.value,
      length: Number(this.lengthInput.value),
      command: this.commandInput.value,
      directions: this.directions,
      roomAt: this.opts.roomAt,
    };
  }

  // Re-derive the preview, the inline reason and which controls apply.
  private refresh(edited: boolean): void {
    if (this.closed) return;
    if (edited) this.serverError = "";
    if (!this.directions) return;
    const { i18n } = this.opts;
    const dir = this.dirSelect.value;
    const flat = CARDINAL.has(dir);
    this.lengthInput.disabled = !flat;
    if (!flat && this.lengthInput.value !== "1") this.lengthInput.value = "1";
    const longPassage = Number(this.lengthInput.value) > 1;
    this.commandInput.disabled = longPassage;
    this.commandInput.title = longPassage ? i18n.t("addRoomBlockedLongCommand") : "";
    const check = checkAddRoom(this.current(), i18n);
    this.opts.onPreview(check.line, dir, check.blocked !== null);
    if (this.serverError) {
      this.showResult(this.serverError, true);
    } else if (check.blocked) {
      this.showResult(check.blocked, true);
    } else if (check.line) {
      const notes = addRoomPreviewNotes(this.opts.source, check.line, dir, this.commandInput.value, i18n);
      this.showResult([addRoomPreviewText(check.line, i18n), ...notes].join("; "), false);
    }
    setDisabledKeepingFocus(this.submitButton, this.busy || check.blocked !== null || !check.line, this.dialog);
  }

  private showResult(text: string, error: boolean): void {
    this.result.textContent = text;
    this.result.dataset.error = error ? "true" : "false";
  }

  private onKeydown(event: KeyboardEvent): void {
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      this.close();
      return;
    }
    if (event.key === "Enter" && (event.ctrlKey || event.metaKey)) {
      event.preventDefault();
      event.stopPropagation();
      void this.submit();
      return;
    }
    if (event.key !== "Tab") return;
    const focusable = [...this.dialog.querySelectorAll<HTMLElement>("button:not([disabled]), input:not([disabled]), select:not([disabled])")];
    if (focusable.length === 0) return;
    const first = focusable[0]!;
    const last = focusable[focusable.length - 1]!;
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    }
  }

  async submit(): Promise<void> {
    if (this.busy || this.closed || this.submitButton.disabled) return;
    const input = this.current();
    const check = checkAddRoom(input, this.opts.i18n);
    if (check.blocked || !check.line) return;
    const line = check.line;
    const { source } = this.opts;
    this.busy = true;
    setDisabledKeepingFocus(this.submitButton, true, this.dialog);
    try {
      const body: Record<string, unknown> = {
        zone: source.z, x: source.x, y: source.y, l: source.l,
        dir: input.dir, length: input.length, hint: this.nameInput.value.trim(), command: input.command.trim(),
      };
      if (this.revision !== null) body.expected_revision = this.revision;
      // The set the dialog was opened on: a revision alone does not tell sets apart.
      if (this.mapSetID !== null) body.map_set_id = this.mapSetID;
      const res = await this.fetchImpl(`/api/sessions/${this.opts.sessionID}/map-room-add`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      if (!res.ok) {
        const reason = (await res.text()).trim() || `HTTP ${res.status}`;
        const code = res.headers.get("X-RubyMUD-Reason-Code");
        if (code === STALE_REVISION_CODE || code === MAP_SET_CHANGED_CODE) {
          // The map (or the whole set) moved on: take the new revision and set
          // so a second click, after the player has looked at the redrawn
          // cells, is fenced on what they saw. The reason stays on screen.
          await this.loadOptions();
        }
        this.serverError = this.opts.i18n.t("addRoomFailed", { reason });
        return;
      }
      const result = await res.json() as AddRoomResult;
      this.opts.onAdded(result, line);
      this.close();
    } catch (err) {
      this.serverError = this.opts.i18n.t("addRoomFailed", { reason: err instanceof Error ? err.message : String(err) });
    } finally {
      this.busy = false;
      if (!this.closed) this.refresh(false);
    }
  }

  close(returnFocus = true): void {
    if (this.closed) return;
    this.closed = true;
    this.removeEscape?.();
    this.removeEscape = null;
    this.opts.onPreview(null, "", false);
    try { this.dialog.close(); } catch { /* already closed */ }
    this.backdrop.remove();
    this.opts.onClose();
    if (returnFocus && this.opener && this.opener.isConnected) this.opener.focus();
  }

  isOpen(): boolean {
    return !this.closed;
  }
}
