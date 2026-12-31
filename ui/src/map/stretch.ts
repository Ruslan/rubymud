import { escapeWhenFocusLost, setDisabledKeepingFocus } from "./dialogFocus";
import { fetchWithToken } from "../dom";
import { stepDelta } from "./geometry";
import { LatestRequest } from "./latestRequest";
import type { MapperI18n, MapperMessageKey } from "./i18n";
import type { SlimRoom } from "./types";

// «Удлинить проход…» / «Stretch passage…» (cell menu) and «Сдвинуть…» /
// «Shift…» (room selection): move a set of rooms k cells N/S/E/W and fill
// every passage the move stretches with corridor cells (POST map-rooms-shift,
// storage.TopoShiftRooms). The dialog asks the server for a dry run on every
// change and draws it on the canvas; the write is fenced on the dry run's
// revision. The pane only opens it, draws the preview and reports the outcome.

export const SHIFT_MAX_K = 30;
export const SHIFT_DIRS = ["N", "S", "E", "W"] as const;
export const SHIFT_STALE_REVISION_CODE = "mapper.shift.stale_revision";
// The session's active map set is no longer the one the preview was made on.
export const SHIFT_MAP_SET_CHANGED_CODE = "mapper.knowledge.map_set_changed";
// How long the dialog waits after the last keystroke before asking again.
const PREVIEW_DELAY_MS = 150;
let shiftFieldSeq = 0;

const DIR_NAME_KEY: Readonly<Record<string, MapperMessageKey>> = { N: "dirN", S: "dirS", E: "dirE", W: "dirW" };

export interface Cell { x: number; y: number; l: number }

export interface ShiftPassage { stay: Cell; moved: Cell; dir: string; extended?: boolean }

// The server's plan (dry run or write); refused is set on a refused dry run.
export interface ShiftPlan {
  ok?: boolean;
  revision: number;
  zone: string;
  dir: string;
  k: number;
  moved: Cell[];
  pipes: Cell[];
  passages: ShiftPassage[];
  annotations: number;
  inhabitants: number;
  layouts: number;
  portals: number;
  // Cells that get a copy of a death-trap mark (both sides stay guarded).
  dt_copies?: Cell[];
  // The quick form's passage is part of a loop: the set is every room of the
  // zone (all floors) beyond the line, and a write must ask for it.
  line_fallback?: boolean;
  map_set_id?: number;
  set_id?: number;
  forked_to?: number;
  refused?: { reason: string; reason_code: string; cells: Cell[]; dir?: string };
}

// What the canvas draws: the moved rooms at their new cells (the plan lists
// them where they are now), the corridor cells, and the cells a refusal names.
export interface ShiftPreviewCells {
  zone: string;
  dir: string;
  moved: Cell[];
  pipes: Cell[];
  refused: Cell[];
  blocked: boolean;
  // Cells that get a copy of a death-trap mark, drawn as a ghost trap marker.
  dtCopies?: Cell[];
}

export type ShiftTarget =
  | { kind: "passage"; from: SlimRoom }
  | { kind: "selection"; rooms: Cell[] };

export function shiftCell(c: Cell, dir: string, k: number): Cell {
  const d = stepDelta(dir);
  if (!d) return { ...c };
  return { x: c.x + d.dx * k, y: c.y + d.dy * k, l: c.l };
}

function cellText(c: Cell): string {
  return `${c.x},${c.y},${c.l}`;
}

// The room's passages N/S/E/W into a neighbouring room, as the loaded zone
// shows them: a grid row either way (parsed, fallback or hand-drawn) or an
// exact corridor to that neighbour. The server stays authoritative.
export function passageDirections(room: SlimRoom, roomAt: (cell: Cell) => SlimRoom | undefined): string[] {
  const out: string[] = [];
  const opposite: Record<string, string> = { N: "S", S: "N", E: "W", W: "E" };
  for (const dir of SHIFT_DIRS) {
    const near = shiftCell(room, dir, 1);
    const nb = roomAt(near);
    if (!nb) continue;
    const back = opposite[dir]!;
    const leaves = (r: SlimRoom, d: string, to: Cell) =>
      (r.g.includes(d) || r.gf.includes(d) || r.m.includes(d)) && !r.mb.includes(d) ||
      (r.co ?? []).some((c) => c.dir === d && c.p && c.z === r.z && c.x === to.x && c.y === to.y && c.l === to.l);
    if (leaves(room, dir, near) || leaves(nb, back, room)) out.push(dir);
  }
  return out;
}

function dirName(dir: string, i18n: MapperI18n): string {
  return i18n.t(DIR_NAME_KEY[dir] ?? "dirN");
}

// One line for a plan: how many rooms move where, and the corridor it adds.
// With level (the floor on screen), rooms moving on other floors — which the
// canvas does not show — are counted per floor after the ones shown here.
export function shiftSummary(plan: ShiftPlan, i18n: MapperI18n, level?: number): string {
  const byFloor = new Map<number, number>();
  for (const c of plan.moved) byFloor.set(c.l, (byFloor.get(c.l) ?? 0) + 1);
  const others = level === undefined ? [] : [...byFloor.entries()].filter(([l]) => l !== level).sort((a, b) => a[0] - b[0]);
  const here = others.length > 0 ? byFloor.get(level!) ?? 0 : plan.moved.length;
  const head = i18n.t("shiftPreview", {
    rooms: i18n.plural("shiftRooms", here),
    cells: i18n.plural("shiftCells", plan.k),
    dir: dirName(plan.dir, i18n),
  });
  const corridor = plan.passages.length === 0
    ? i18n.t("shiftNoPassage")
    : i18n.t("shiftCorridor", { passages: i18n.plural("shiftPassages", plan.passages.length), pipes: i18n.plural("shiftPipes", plan.pipes.length) });
  const carried = plan.annotations + plan.inhabitants + plan.layouts + plan.portals;
  const parts = [head, ...others.map(([l, n]) => i18n.t("shiftOtherFloor", { rooms: i18n.plural("shiftRooms", n), level: l })), corridor];
  if (carried > 0) parts.push(i18n.t("shiftCarried", { count: carried }));
  const copies = plan.dt_copies?.length ?? 0;
  if (copies > 0) parts.push(i18n.t("shiftDTCopied", { count: copies }));
  return parts.join("; ");
}

// The loop warning: the whole zone beyond the line moves, per floor, and how
// many passages stretch. Empty when the plan is not a loop fallback.
export function shiftLoopText(plan: ShiftPlan, i18n: MapperI18n): string {
  if (!plan.line_fallback) return "";
  const byFloor = new Map<number, number>();
  for (const c of plan.moved ?? []) byFloor.set(c.l, (byFloor.get(c.l) ?? 0) + 1);
  const floors = [...byFloor.entries()].sort((a, b) => a[0] - b[0])
    .map(([l, n]) => i18n.t("shiftLoopFloor", { level: l, rooms: i18n.plural("shiftRooms", n) })).join(", ");
  return i18n.t("shiftLoop", {
    rooms: i18n.plural("shiftRooms", plan.moved?.length ?? 0),
    floors,
    passages: i18n.plural("shiftPassages", plan.passages?.length ?? 0),
  });
}

export function shiftDoneText(plan: ShiftPlan, i18n: MapperI18n): string {
  return i18n.t("shiftDone", {
    rooms: i18n.plural("shiftRooms", plan.moved.length),
    cells: i18n.plural("shiftCells", plan.k),
    dir: dirName(plan.dir, i18n),
    pipes: i18n.plural("shiftPipes", plan.pipes.length),
  });
}

export interface ShiftDialogOptions {
  host: HTMLElement;
  i18n: MapperI18n;
  sessionID: number;
  zone: string;
  target: ShiftTarget;
  // N/S/E/W choices; the quick form offers only the room's passages.
  directions: readonly string[];
  // The floor on screen: rooms moving on other floors are named in the summary.
  level?: number;
  // The cells to draw on the canvas (null clears them).
  onPreview: (cells: ShiftPreviewCells | null) => void;
  onShifted: (plan: ShiftPlan) => void;
  onClose: () => void;
  fetchImpl?: typeof fetchWithToken;
}

// The dialog. One instance per opening; close() tears it down.
export class ShiftDialog {
  readonly backdrop: HTMLDivElement;
  readonly dialog: HTMLDialogElement;
  private readonly dirSelect: HTMLSelectElement;
  private readonly kInput: HTMLInputElement;
  private readonly result: HTMLParagraphElement;
  // The loop fallback warning (shiftLoopText), hidden otherwise.
  private readonly loopNote: HTMLParagraphElement;
  private readonly submitButton: HTMLButtonElement;
  private plan: ShiftPlan | null = null;
  private busy = false;
  // Escape on <body> (escapeWhenFocusLost) while open.
  private removeEscape: (() => void) | null = null;
  private closed = false;
  private serverError = "";
  // The request the shown preview answers: a change event that does not alter
  // it (the input's change on blur, when the player clicks Apply) keeps it.
  private previewKey = "";
  private timer: ReturnType<typeof setTimeout> | null = null;
  private request: AbortController | null = null;
  private readonly latest = new LatestRequest();
  private readonly opener: HTMLElement | null;
  private readonly fetchImpl: typeof fetchWithToken;

  constructor(private readonly opts: ShiftDialogOptions) {
    const { i18n, target } = opts;
    this.fetchImpl = opts.fetchImpl ?? fetchWithToken;
    this.opener = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    this.backdrop = document.createElement("div");
    this.backdrop.className = "map-zone-dialog-backdrop map-add-room-backdrop map-shift-backdrop";
    this.dialog = document.createElement("dialog");
    this.dialog.className = "map-zone-dialog map-add-room map-shift";
    const titleID = `map-shift-${++shiftFieldSeq}`;
    this.dialog.setAttribute("aria-labelledby", titleID);
    this.backdrop.appendChild(this.dialog);

    const form = document.createElement("form");
    form.method = "dialog";
    form.className = "map-add-room__form";
    this.dialog.appendChild(form);
    const title = document.createElement("h2");
    title.id = titleID;
    title.textContent = target.kind === "passage" ? i18n.t("stretchDialog") : i18n.t("shiftDialog");
    form.appendChild(title);
    const source = document.createElement("div");
    source.className = "map-zone-dialog__source";
    source.textContent = target.kind === "passage"
      ? i18n.t("stretchFrom", { room: target.from.h || i18n.t("unnamed"), coords: cellText(target.from) })
      : i18n.t("shiftSelection", { rooms: i18n.plural("shiftRooms", target.rooms.length), zone: opts.zone });
    form.appendChild(source);

    this.dirSelect = document.createElement("select");
    this.dirSelect.className = "map-shift__dir";
    for (const dir of opts.directions) {
      const option = document.createElement("option");
      option.value = dir;
      option.textContent = i18n.t("addRoomDirectionOption", { name: dirName(dir, i18n), dir });
      this.dirSelect.appendChild(option);
    }
    this.dirSelect.disabled = opts.directions.length <= 1;
    form.appendChild(this.labelled(target.kind === "passage" ? i18n.t("stretchDirection") : i18n.t("addRoomDirection"), this.dirSelect,
      target.kind === "passage" ? i18n.t("stretchDirectionHelp") : undefined));

    this.kInput = document.createElement("input");
    this.kInput.type = "number";
    this.kInput.className = "map-shift__k";
    this.kInput.min = "1";
    this.kInput.max = String(SHIFT_MAX_K);
    this.kInput.step = "1";
    this.kInput.value = "1";
    this.kInput.inputMode = "numeric";
    form.appendChild(this.labelled(i18n.t("shiftDistance"), this.kInput, i18n.t("shiftDistanceHelp")));

    this.result = document.createElement("p");
    this.result.className = "map-zone-dialog__result map-add-room__preview map-shift__summary";
    this.result.setAttribute("aria-live", "polite");
    this.result.setAttribute("role", "status");
    this.result.textContent = i18n.t("shiftChecking");
    this.loopNote = document.createElement("p");
    this.loopNote.className = "map-zone-dialog__result map-shift__loop";
    this.loopNote.dataset.error = "true";
    this.loopNote.setAttribute("role", "alert");
    this.loopNote.hidden = true;
    form.append(this.loopNote, this.result);

    const actions = document.createElement("div");
    actions.className = "map-zone-dialog__actions";
    const cancel = document.createElement("button");
    cancel.type = "button";
    cancel.className = "map-shift__cancel";
    cancel.textContent = i18n.t("cancel");
    cancel.addEventListener("click", () => this.close());
    this.submitButton = document.createElement("button");
    this.submitButton.type = "submit";
    this.submitButton.className = "map-shift__submit";
    this.submitButton.textContent = i18n.t("apply");
    setDisabledKeepingFocus(this.submitButton, true, this.dialog);
    actions.append(cancel, this.submitButton);
    form.appendChild(actions);

    form.addEventListener("submit", (event) => {
      event.preventDefault();
      void this.submit();
    });
    for (const input of [this.dirSelect, this.kInput]) {
      input.addEventListener("input", () => this.changed());
      input.addEventListener("change", () => this.changed());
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

  private labelled(text: string, control: HTMLElement, help?: string): HTMLLabelElement {
    const label = document.createElement("label");
    const caption = document.createElement("span");
    caption.id = `map-shift-${++shiftFieldSeq}`;
    caption.textContent = text;
    control.setAttribute("aria-labelledby", caption.id);
    label.append(caption, control);
    if (help) {
      const note = document.createElement("small");
      note.className = "map-add-room__help";
      note.id = `map-shift-${++shiftFieldSeq}`;
      note.textContent = help;
      control.setAttribute("aria-describedby", note.id);
      label.appendChild(note);
    }
    return label;
  }

  // Mount, show and ask for the first preview.
  async open(): Promise<void> {
    this.opts.host.appendChild(this.backdrop);
    this.removeEscape = escapeWhenFocusLost(() => !this.closed, () => this.close());
    // Not showModal: the top layer would cover the map and its preview cells.
    if (typeof this.dialog.show === "function") {
      try { this.dialog.show(); } catch { this.dialog.setAttribute("open", ""); }
    } else {
      this.dialog.setAttribute("open", "");
    }
    (this.dirSelect.disabled ? this.kInput : this.dirSelect).focus();
    await this.preview();
  }

  private k(): number {
    return Number(this.kInput.value);
  }

  private body(): Record<string, unknown> {
    const { target, zone } = this.opts;
    const body: Record<string, unknown> = { zone, dir: this.dirSelect.value, k: this.k() };
    if (target.kind === "passage") body.from = { x: target.from.x, y: target.from.y, l: target.from.l };
    else body.rooms = target.rooms.map((c) => ({ x: c.x, y: c.y, l: c.l }));
    return body;
  }

  private changed(): void {
    if (this.closed || JSON.stringify(this.body()) === this.previewKey) return;
    this.serverError = "";
    this.setPlan(null);
    if (this.timer !== null) clearTimeout(this.timer);
    this.timer = setTimeout(() => { this.timer = null; void this.preview(); }, PREVIEW_DELAY_MS);
  }

  // Ask the server what the current choice would do, and draw it.
  async preview(): Promise<void> {
    if (this.closed) return;
    const { i18n } = this.opts;
    const k = this.k();
    this.previewKey = JSON.stringify(this.body());
    this.request?.abort();
    this.setPlan(null);
    if (!Number.isInteger(k) || k < 1 || k > SHIFT_MAX_K) {
      this.opts.onPreview(null);
      this.showResult(i18n.t("shiftBlockedK", { max: SHIFT_MAX_K }), true);
      return;
    }
    const generation = this.latest.begin();
    const controller = new AbortController();
    this.request = controller;
    if (!this.serverError) this.showResult(i18n.t("shiftChecking"), false);
    try {
      const res = await this.fetchImpl(`/api/sessions/${this.opts.sessionID}/map-rooms-shift`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ...this.body(), dry_run: true }),
        signal: controller.signal,
      });
      if (!res.ok) throw new Error((await res.text()).trim() || `HTTP ${res.status}`);
      const plan = await res.json() as ShiftPlan;
      if (this.closed || !this.latest.isCurrent(generation)) return;
      const refused = plan.refused;
      // The plan names the rooms by their cells now; the canvas shows where
      // they land.
      const dir = plan.dir || this.dirSelect.value;
      const by = plan.k || k;
      this.opts.onPreview({
        zone: this.opts.zone, dir, moved: (plan.moved ?? []).map((c) => shiftCell(c, dir, by)), pipes: plan.pipes ?? [],
        refused: refused?.cells ?? [], blocked: !!refused,
        ...(plan.dt_copies?.length ? { dtCopies: plan.dt_copies } : {}),
      });
      this.showLoop(plan);
      if (refused) {
        this.showResult(i18n.t("shiftBlocked", { reason: refused.reason }), true);
        return;
      }
      this.setPlan(plan);
      if (this.serverError) this.showResult(this.serverError, true);
      else this.showResult(shiftSummary(plan, i18n, this.opts.level), false);
      setDisabledKeepingFocus(this.submitButton, this.busy, this.dialog);
    } catch (err) {
      if (this.closed || controller.signal.aborted || !this.latest.isCurrent(generation)) return;
      this.opts.onPreview(null);
      this.showLoop(null);
      this.showResult(i18n.t("shiftUnavailable", { reason: err instanceof Error ? err.message : String(err) }), true);
    }
  }

  // The plan Apply would write (null: none). A loop fallback renames Apply, so
  // pushing a whole part of the zone is never a plain «Apply».
  private setPlan(plan: ShiftPlan | null): void {
    this.plan = plan;
    setDisabledKeepingFocus(this.submitButton, true, this.dialog);
    this.submitButton.textContent = plan?.line_fallback ? this.opts.i18n.t("shiftApplyLoop") : this.opts.i18n.t("apply");
  }

  private showLoop(plan: ShiftPlan | null): void {
    const text = plan ? shiftLoopText(plan, this.opts.i18n) : "";
    this.loopNote.textContent = text;
    this.loopNote.hidden = text === "";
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
    const plan = this.plan;
    if (this.busy || this.closed || !plan || this.submitButton.disabled) return;
    const { i18n } = this.opts;
    this.busy = true;
    setDisabledKeepingFocus(this.submitButton, true, this.dialog);
    this.showResult(i18n.t("applying"), false);
    try {
      const res = await this.fetchImpl(`/api/sessions/${this.opts.sessionID}/map-rooms-shift`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        // The set the dry run was made on: a revision alone does not tell sets apart.
        body: JSON.stringify({
          ...this.body(), expected_revision: plan.revision,
          ...(typeof plan.map_set_id === "number" ? { map_set_id: plan.map_set_id } : {}),
          // Only the fallback the player was shown: the server refuses a loop otherwise.
          ...(plan.line_fallback ? { line_fallback: true } : {}),
        }),
      });
      if (!res.ok) {
        const reason = (await res.text()).trim() || `HTTP ${res.status}`;
        const code = res.headers.get("X-RubyMUD-Reason-Code");
        const stale = code === SHIFT_STALE_REVISION_CODE || code === SHIFT_MAP_SET_CHANGED_CODE;
        // The map (or the whole set) moved on: preview again, so a second
        // Apply is fenced on what the player sees now. The reason stays.
        this.serverError = code === SHIFT_STALE_REVISION_CODE ? i18n.t("shiftStale") : i18n.t("shiftFailed", { reason });
        this.busy = false;
        await this.preview();
        if (!stale) setDisabledKeepingFocus(this.submitButton, true, this.dialog);
        return;
      }
      const done = await res.json() as ShiftPlan;
      this.opts.onShifted(done);
      this.close();
    } catch (err) {
      this.serverError = i18n.t("shiftFailed", { reason: err instanceof Error ? err.message : String(err) });
      this.showResult(this.serverError, true);
    } finally {
      this.busy = false;
    }
  }

  // returnFocus=false when the pane closes it because its zone, floor, map set
  // or language changed: the opener (a menu item) is gone.
  close(returnFocus = true): void {
    if (this.closed) return;
    this.closed = true;
    this.removeEscape?.();
    this.removeEscape = null;
    if (this.timer !== null) clearTimeout(this.timer);
    this.request?.abort();
    this.opts.onPreview(null);
    try { this.dialog.close(); } catch { /* already closed */ }
    this.backdrop.remove();
    this.opts.onClose();
    if (returnFocus && this.opener && this.opener.isConnected) this.opener.focus();
  }

  isOpen(): boolean {
    return !this.closed;
  }
}
