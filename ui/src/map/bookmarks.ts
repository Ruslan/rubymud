import type { MapperI18n } from "./i18n";
import { filterBookmarks, type BookmarkEntry } from "./knowledge";

// At most this many rows are in the DOM; a longer match says to refine.
export const BOOKMARK_LIST_LIMIT = 100;

export interface BookmarkListHandlers {
  load(): Promise<BookmarkEntry[]>;
  onPick(entry: BookmarkEntry): void;
}

// The bookmark popover's content: a search field (name, zone, floor) over the
// active set's bookmarks and one row per match. The list is fetched once per
// opening and again on annotations_changed; the search filters it locally, so
// typing costs no request. A click only reports the pick: the pane shows the
// room and its route card, nothing is sent to the game.
export class BookmarkList {
  readonly element: HTMLElement;
  readonly input: HTMLInputElement;
  private readonly results: HTMLElement;
  private readonly message: HTMLElement;
  private entries: BookmarkEntry[] = [];
  private loaded = false;
  private generation = 0;
  private disposed = false;

  constructor(private i18n: MapperI18n, private handlers: BookmarkListHandlers) {
    this.element = document.createElement("div");
    this.element.className = "map-bookmarks";
    this.input = document.createElement("input");
    this.input.type = "search";
    this.input.className = "map-bookmarks__search";
    this.input.placeholder = i18n.t('bookmarksSearch');
    this.input.setAttribute("aria-label", i18n.t('bookmarksSearch'));
    this.input.addEventListener("input", () => this.render());
    this.input.addEventListener("keydown", (event) => {
      if (event.key === "Enter") {
        event.preventDefault();
        this.results.querySelector<HTMLButtonElement>("button")?.click();
      } else if (event.key === "ArrowDown") {
        event.preventDefault();
        this.results.querySelector<HTMLButtonElement>("button")?.focus();
      }
    });
    this.message = document.createElement("div");
    this.message.className = "map-bookmarks__message";
    this.message.setAttribute("role", "status");
    this.results = document.createElement("div");
    this.results.className = "map-bookmarks__results";
    this.results.addEventListener("keydown", (event) => {
      const buttons = [...this.results.querySelectorAll<HTMLButtonElement>("button")];
      const at = buttons.indexOf(document.activeElement as HTMLButtonElement);
      if (at < 0) return;
      if (event.key === "ArrowDown") { event.preventDefault(); buttons[Math.min(at + 1, buttons.length - 1)]?.focus(); }
      if (event.key === "ArrowUp") {
        event.preventDefault();
        if (at === 0) this.input.focus(); else buttons[at - 1]?.focus();
      }
    });
    this.element.append(this.input, this.message, this.results);
  }

  dispose(): void {
    this.disposed = true;
    this.generation++;
  }

  async refresh(): Promise<void> {
    const generation = ++this.generation;
    if (!this.loaded) this.message.textContent = this.i18n.t('bookmarksLoading');
    try {
      const entries = await this.handlers.load();
      if (this.disposed || generation !== this.generation) return;
      this.entries = entries;
      this.loaded = true;
      this.render();
    } catch (err) {
      if (this.disposed || generation !== this.generation) return;
      this.message.textContent = this.i18n.t('bookmarksFailed', { error: err instanceof Error ? err.message : String(err) });
    }
  }

  private render(): void {
    if (!this.loaded) return;
    const query = this.input.value.trim();
    const matches = filterBookmarks(this.entries, query);
    const shown = matches.slice(0, BOOKMARK_LIST_LIMIT);
    this.results.replaceChildren(...shown.map((b) => this.row(b)));
    if (this.entries.length === 0) this.message.textContent = this.i18n.t('bookmarksEmpty');
    else if (matches.length === 0) this.message.textContent = this.i18n.t('bookmarksNoMatch', { query });
    else if (matches.length > shown.length) this.message.textContent = this.i18n.t('bookmarksTruncated', { count: shown.length });
    else this.message.textContent = "";
  }

  private row(b: BookmarkEntry): HTMLButtonElement {
    const button = document.createElement("button");
    button.type = "button";
    button.className = "map-bookmarks__item";
    if (!b.room_exists) button.classList.add("map-bookmarks__item--gone");
    const name = document.createElement("span");
    name.className = "map-bookmarks__name";
    name.textContent = b.name || this.i18n.t('unnamed');
    const place = document.createElement("small");
    place.className = "map-bookmarks__place";
    const bits = [this.i18n.t('bookmarkPlace', { zone: b.zone, level: b.l })];
    if (!b.room_exists) bits.push(this.i18n.t('bookmarkNoRoom'));
    if (b.dt) bits.push(this.i18n.t('bookmarkDeathTrap'));
    else if (b.hazard) bits.push(this.i18n.t('bookmarkHazard'));
    place.textContent = bits.join(" · ");
    if (b.hazard) place.title = b.hazard;
    button.append(name, place);
    button.addEventListener("click", () => this.handlers.onPick(b));
    return button;
  }
}
