import { fetchWithToken } from "../dom";
import type { MessageValues } from "../i18n";
import type { InhabitantsI18n, InhabitantsMessageKey } from "./inhabitantsI18n";

export type NotesField = "hazard" | "strategy" | "note" | "battle_log";
export const NOTES_FIELDS: readonly NotesField[] = ["hazard", "strategy", "note", "battle_log"];

// The server refuses longer text (2048 runes) instead of clipping it.
export const NOTES_TEXT_LIMIT = 2048;

export interface NotesCell {
  mapSetID: number;
  zone: string;
  x: number;
  y: number;
  l: number;
}

/** GET/PATCH /api/sessions/{id}/map-cell-knowledge. */
export interface CellKnowledge {
  map_set_id?: number;
  zone: string;
  x: number;
  y: number;
  l: number;
  exists?: boolean;
  room_exists?: boolean;
  room_name?: string;
  hazard?: string;
  strategy?: string;
  note?: string;
  battle_log?: string;
  author?: string;
  updated_at?: string | null;
  favorite?: boolean;
  favorite_label?: string;
}

export interface NotesHooks {
  // A save landed: the pane updates its markers at once (annotations_changed
  // refreshes every other pane and tab).
  onSaved?(data: CellKnowledge): void;
  // «Save and close» / «Discard changes» from the close guard: close now.
  onClose(): void;
  // The tab's own Close button: the dialog asks first when anything is unsaved.
  onRequestClose(): void;
}

const LABELS: Record<NotesField, InhabitantsMessageKey> = {
  hazard: 'hazard', strategy: 'strategyField', note: 'noteField', battle_log: 'battleLog',
};

async function responseError(res: Response): Promise<string> {
  const text = (await res.text()).trim();
  try {
    const data = JSON.parse(text) as { reason?: unknown; error?: unknown };
    if (typeof data.reason === "string" && data.reason) return data.reason;
    if (typeof data.error === "string" && data.error) return data.error;
  } catch { /* plain text */ }
  return text || `HTTP ${res.status}`;
}

export function formatUpdatedAt(value: string, locale: string): string {
  const at = new Date(value);
  if (Number.isNaN(at.getTime())) return value;
  return at.toLocaleString(locale === "ru" ? "ru-RU" : "en-GB", { dateStyle: "medium", timeStyle: "short" });
}

// The Knowledge dialog's «Заметки» tab: hazard, strategy, note and battle log
// of ONE coordinate of the active map set, with or without a room. Save is
// explicit (button or Ctrl+Enter) and sends only the changed fields (an emptied
// field is sent as "" and clears it); the tab stays open after a save. Closing
// with unsaved changes asks first, and a live change from another tab or the
// agent refreshes only the fields the player has not touched.
export class CellNotesPanel {
  readonly element: HTMLElement;
  private readonly controls = {} as Record<NotesField, HTMLInputElement | HTMLTextAreaElement>;
  private readonly labels = {} as Record<NotesField, HTMLLabelElement>;
  private base: Record<NotesField, string> = { hazard: "", strategy: "", note: "", battle_log: "" };
  private author = "";
  private loaded = false;
  private readonly meta: HTMLElement;
  private readonly cellOnly: HTMLElement;
  private readonly message: HTMLElement;
  private readonly saveButton: HTMLButtonElement;
  private readonly guard: HTMLElement;
  private loadRequest: AbortController | null = null;
  private saveRequest: AbortController | null = null;
  private loadGeneration = 0;
  private disposed = false;

  constructor(
    private readonly i18n: () => InhabitantsI18n,
    private readonly sessionID: number | undefined,
    readonly cell: NotesCell,
    private readonly hooks: NotesHooks,
  ) {
    const form = document.createElement("form");
    form.className = "map-knowledge-notes";
    form.noValidate = true;
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      void this.save();
    });
    this.meta = document.createElement("div");
    this.meta.className = "map-knowledge-notes__meta";
    this.cellOnly = document.createElement("div");
    this.cellOnly.className = "map-knowledge-notes__cell-only";
    this.cellOnly.hidden = true;
    this.copy(this.cellOnly, 'notesCellOnly');
    form.append(this.meta, this.cellOnly);
    for (const field of NOTES_FIELDS) {
      const control = field === "hazard" ? document.createElement("input") : document.createElement("textarea");
      if (control instanceof HTMLInputElement) {
        control.type = "text";
        control.dataset.i18nPlaceholder = 'hazardPlaceholder';
        control.placeholder = this.i18n().t('hazardPlaceholder');
      } else {
        control.rows = field === "strategy" ? 2 : 3;
      }
      control.name = field;
      control.className = `map-knowledge-notes__field map-knowledge-notes__${field}`;
      control.maxLength = NOTES_TEXT_LIMIT;
      control.disabled = true;
      control.addEventListener("input", () => this.refreshDirty());
      control.addEventListener("keydown", (event: Event) => {
        const key = event as KeyboardEvent;
        if (key.key === "Enter" && (key.ctrlKey || key.metaKey)) {
          event.preventDefault();
          void this.save();
        }
      });
      const label = document.createElement("label");
      label.className = "map-knowledge-notes__label";
      const caption = document.createElement("span");
      this.copy(caption, LABELS[field]);
      label.append(caption, control);
      this.controls[field] = control;
      this.labels[field] = label;
      form.appendChild(label);
    }
    this.message = document.createElement("div");
    this.message.className = "map-knowledge-notes__message";
    // A live region without role=status: the dialog's status is the
    // inhabitants list's.
    this.message.setAttribute("aria-live", "polite");

    this.guard = document.createElement("div");
    this.guard.className = "map-knowledge-notes__guard";
    this.guard.setAttribute("role", "alert");
    this.guard.hidden = true;
    const guardText = document.createElement("span");
    this.copy(guardText, 'notesUnsaved');
    const saveClose = this.button('notesSaveClose', "map-knowledge-notes__save-close", async () => {
      if (await this.save()) this.hooks.onClose();
    });
    const discard = this.button('notesDiscard', "map-knowledge-notes__discard", () => {
      this.revert();
      this.hooks.onClose();
    });
    const keep = this.button('notesKeepEditing', "map-knowledge-notes__keep", () => {
      this.guard.hidden = true;
      this.firstDirty()?.focus();
    });
    this.guard.append(guardText, saveClose, discard, keep);

    const actions = document.createElement("div");
    actions.className = "map-knowledge-dialog__actions";
    this.saveButton = document.createElement("button");
    this.saveButton.type = "submit";
    this.saveButton.className = "map-knowledge-notes__save";
    this.copy(this.saveButton, 'save');
    this.saveButton.dataset.i18nTitle = 'notesSaveTitle';
    this.saveButton.title = this.i18n().t('notesSaveTitle');
    this.saveButton.disabled = true;
    const close = this.button('close', "map-knowledge-notes__close", () => this.hooks.onRequestClose());
    actions.append(this.saveButton, close);
    form.append(this.message, this.guard, actions);
    this.element = form;
  }

  private copy(element: HTMLElement, key: InhabitantsMessageKey, values: MessageValues = {}): void {
    element.dataset.i18nKey = key;
    element.dataset.i18nValues = JSON.stringify(values);
    element.textContent = this.i18n().t(key, values);
  }

  private button(key: InhabitantsMessageKey, cls: string, onClick: () => void): HTMLButtonElement {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = cls;
    this.copy(btn, key);
    btn.addEventListener("click", () => void onClick());
    return btn;
  }

  /** Called after a language switch: the dialog relabels marked nodes; titles are ours. */
  relabel(): void {
    this.saveButton.title = this.i18n().t('notesSaveTitle');
    this.controls.hazard.placeholder = this.i18n().t('hazardPlaceholder');
  }

  dirtyFields(): NotesField[] {
    return NOTES_FIELDS.filter((f) => this.loaded && this.controls[f].value !== this.base[f]);
  }

  isDirty(): boolean { return this.dirtyFields().length > 0; }

  focusFirst(): void {
    if (!this.controls.hazard.disabled) this.controls.hazard.focus();
  }

  private firstDirty(): HTMLElement | null {
    const f = this.dirtyFields()[0];
    return f ? this.controls[f] : null;
  }

  // Closing with unsaved changes: say so, offer save / discard / keep editing.
  showCloseGuard(): void {
    this.guard.hidden = false;
    this.guard.querySelector<HTMLButtonElement>(".map-knowledge-notes__save-close")?.focus();
  }

  guardShown(): boolean { return !this.guard.hidden; }

  dispose(): void {
    this.disposed = true;
    this.loadGeneration++;
    this.loadRequest?.abort();
    this.saveRequest?.abort();
  }

  private url(): string {
    return `/api/sessions/${this.sessionID}/map-cell-knowledge`;
  }

  async load(): Promise<void> {
    if (this.disposed) return;
    if (this.sessionID == null) {
      this.setMessageKey('notesLoadFailed', { error: "?" }, true);
      return;
    }
    this.loadRequest?.abort();
    const controller = new AbortController();
    this.loadRequest = controller;
    const generation = ++this.loadGeneration;
    if (!this.loaded) this.setMessageKey('notesLoading');
    try {
      const params = new URLSearchParams({ zone: this.cell.zone, x: String(this.cell.x), y: String(this.cell.y), l: String(this.cell.l) });
      const res = await fetchWithToken(`${this.url()}?${params}`, { signal: controller.signal });
      if (!res.ok) throw new Error(await responseError(res));
      const data = await res.json() as CellKnowledge;
      if (this.disposed || generation !== this.loadGeneration) return;
      const elsewhere = this.applyServer(data, []);
      if (elsewhere.length > 0) {
        this.setMessageKey('notesChangedElsewhere', { fields: elsewhere.map((f) => this.i18n().t(LABELS[f])).join(", ") });
      } else if (this.message.dataset.i18nKey === 'notesLoading' || this.message.dataset.error === "true") {
        this.setMessageKey(null);
      }
    } catch (err) {
      if (this.disposed || generation !== this.loadGeneration || controller.signal.aborted) return;
      this.setMessageKey('notesLoadFailed', { error: err instanceof Error ? err.message : String(err) }, true);
    } finally {
      if (this.loadRequest === controller) this.loadRequest = null;
    }
  }

  // Another tab or the agent changed this cell: refetch; untouched fields take
  // the new text, edited ones keep the player's.
  changed(): void { void this.load(); }

  // Merge a server answer into the form. A field the player has not changed
  // takes the server's text; an edited one keeps the player's, and is reported
  // when the server's text moved meanwhile. `sent` are the fields a save just
  // wrote: their new base is what the server stored, whatever is typed now.
  private applyServer(data: CellKnowledge, sent: readonly NotesField[]): NotesField[] {
    const elsewhere: NotesField[] = [];
    for (const f of NOTES_FIELDS) {
      const server = typeof data[f] === "string" ? data[f] as string : "";
      const control = this.controls[f];
      if (!sent.includes(f)) {
        const dirty = this.loaded && control.value !== this.base[f];
        if (!dirty) control.value = server;
        else if (server !== this.base[f] && server !== control.value) elsewhere.push(f);
      }
      this.base[f] = server;
      control.disabled = false;
    }
    this.loaded = true;
    this.author = data.author ?? "";
    this.renderMeta(data);
    this.refreshDirty();
    return elsewhere;
  }

  private renderMeta(data: CellKnowledge): void {
    const at = typeof data.updated_at === "string" && data.updated_at ? formatUpdatedAt(data.updated_at, this.i18n().locale) : "";
    if (!data.exists || !at) this.copy(this.meta, 'notesNothing');
    else if (data.author) this.copy(this.meta, 'notesUpdatedBy', { when: at, author: data.author });
    else this.copy(this.meta, 'notesUpdated', { when: at });
    this.cellOnly.hidden = data.room_exists !== false;
  }

  private refreshDirty(): void {
    const dirty = new Set(this.dirtyFields());
    for (const f of NOTES_FIELDS) this.labels[f].classList.toggle("is-dirty", dirty.has(f));
    this.saveButton.disabled = dirty.size === 0 || this.saveRequest !== null;
    if (dirty.size === 0) this.guard.hidden = true;
  }

  private revert(): void {
    for (const f of NOTES_FIELDS) this.controls[f].value = this.base[f];
    this.refreshDirty();
  }

  /** Saves the changed fields; true when nothing is left unsaved. */
  async save(): Promise<boolean> {
    if (this.disposed || this.sessionID == null) return false;
    if (this.saveRequest) return false;
    const fields = this.dirtyFields();
    if (fields.length === 0) return true;
    const body: Record<string, unknown> = { zone: this.cell.zone, x: this.cell.x, y: this.cell.y, l: this.cell.l };
    for (const f of fields) body[f] = this.controls[f].value;
    // A note the agent wrote and the player now edits is no longer the agent's.
    if (this.author) body.author = "";
    const controller = new AbortController();
    this.saveRequest = controller;
    this.refreshDirty();
    this.setMessageKey('saving');
    try {
      const res = await fetchWithToken(this.url(), {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
        signal: controller.signal,
      });
      if (!res.ok) throw new Error(await responseError(res));
      const data = await res.json() as CellKnowledge;
      if (this.disposed) return false;
      // A load that started before this write would bring the old text back.
      this.loadGeneration++;
      this.loadRequest?.abort();
      this.saveRequest = null;
      this.applyServer(data, fields);
      this.setMessageKey('notesSaved');
      this.hooks.onSaved?.(data);
      return !this.isDirty();
    } catch (err) {
      if (this.disposed || controller.signal.aborted) return false;
      this.saveRequest = null;
      this.refreshDirty();
      this.setMessageKey('saveFailed', { error: err instanceof Error ? err.message : String(err) }, true);
      return false;
    } finally {
      if (this.saveRequest === controller) this.saveRequest = null;
    }
  }

  private setMessageKey(key: InhabitantsMessageKey | null, values: MessageValues = {}, error = false): void {
    if (key === null) {
      delete this.message.dataset.i18nKey;
      delete this.message.dataset.i18nValues;
      this.message.textContent = "";
    } else {
      this.copy(this.message, key, values);
    }
    if (error) this.message.dataset.error = "true";
    else delete this.message.dataset.error;
  }
}
