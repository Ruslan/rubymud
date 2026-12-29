import type { MapperI18n } from "./i18n";
import { aheadCells, clipText, type MapWalkAhead, type RouteCardModel, type RouteWarning } from "./knowledge";

export interface RouteTarget {
  zone: string;
  x: number;
  y: number;
  l: number;
  name: string;
}

export interface RouteCardHandlers {
  onGo(stopBeforeHazard: boolean): void;
  onRefresh(): void;
  onClose(): void;
  onShowCell?(cell: { zone: string; x: number; y: number; l: number }): void;
}

// The route card: what a walk from the player's position to `target` would
// be — steps, zones crossed, portals and doors, opening delays and, like a car
// navigator, every hazard and strategy cell on the way with its step number —
// and «Идти» with «Остановиться перед опасной клеткой». A route the server
// refuses (death-trap target, no room, no route, no position) keeps «Идти»
// disabled with the reason. Opening the card never moves the character.
export class RouteCard {
  readonly element: HTMLElement;
  private readonly body: HTMLElement;
  private readonly goButton: HTMLButtonElement;
  private readonly stopBox: HTMLInputElement;
  private readonly stopLabel: HTMLLabelElement;
  private readonly reason: HTMLElement;
  // The player's own choice wins over the default (checked when the route has
  // a hazard) across refreshes of the same card.
  private stopTouched = false;
  private ready = false;
  // A walk start is in flight: «Go» stays disabled until it settles.
  private starting = false;

  constructor(private i18n: MapperI18n, readonly target: RouteTarget, private handlers: RouteCardHandlers) {
    const card = document.createElement("section");
    card.className = "map-route-card";
    card.setAttribute("role", "dialog");
    card.setAttribute("aria-label", i18n.t('routeCardTitle', { room: target.name }));
    const head = document.createElement("div");
    head.className = "map-route-card__head";
    const title = document.createElement("h3");
    title.className = "map-route-card__title";
    title.textContent = i18n.t('routeCardTitle', { room: target.name });
    const close = document.createElement("button");
    close.type = "button";
    close.className = "map-route-card__close";
    close.textContent = "×";
    close.title = i18n.t('routeCardClose');
    close.setAttribute("aria-label", i18n.t('routeCardClose'));
    close.addEventListener("click", () => this.handlers.onClose());
    head.append(title, close);
    const place = document.createElement("div");
    place.className = "map-route-card__place";
    place.textContent = i18n.t('routeCardPlace', { zone: target.zone, x: target.x, y: target.y, l: target.l });

    this.body = document.createElement("div");
    this.body.className = "map-route-card__body";
    this.body.setAttribute("aria-live", "polite");

    this.reason = document.createElement("p");
    this.reason.className = "map-route-card__reason";
    this.reason.hidden = true;

    this.stopLabel = document.createElement("label");
    this.stopLabel.className = "map-route-card__stop";
    this.stopLabel.title = i18n.t('routeStopBeforeHazardTitle');
    this.stopBox = document.createElement("input");
    this.stopBox.type = "checkbox";
    this.stopBox.className = "map-route-card__stop-box";
    this.stopBox.addEventListener("change", () => { this.stopTouched = true; });
    const stopText = document.createElement("span");
    stopText.textContent = i18n.t('routeStopBeforeHazard');
    this.stopLabel.append(this.stopBox, stopText);

    const actions = document.createElement("div");
    actions.className = "map-route-card__actions";
    this.goButton = document.createElement("button");
    this.goButton.type = "button";
    this.goButton.className = "map-route-card__go";
    this.goButton.textContent = i18n.t('routeGo');
    this.goButton.disabled = true;
    this.goButton.addEventListener("click", () => {
      if (!this.ready || this.starting || this.goButton.disabled) return;
      this.handlers.onGo(this.stopBox.checked);
    });
    const refresh = document.createElement("button");
    refresh.type = "button";
    refresh.className = "map-route-card__refresh";
    refresh.textContent = i18n.t('routeRefresh');
    refresh.addEventListener("click", () => this.handlers.onRefresh());
    actions.append(this.goButton, refresh);

    card.append(head, place, this.body, this.reason, this.stopLabel, actions);
    card.addEventListener("keydown", (event) => {
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
        this.handlers.onClose();
      }
    });
    this.element = card;
    this.showLoading();
  }

  isReady(): boolean { return this.ready; }

  showLoading(): void {
    this.setBlocked(null);
    const p = document.createElement("p");
    p.className = "map-route-card__loading";
    p.textContent = this.i18n.t('routeCardLoading');
    this.body.replaceChildren(p);
    this.ready = false;
    this.goButton.disabled = true;
  }

  showError(text: string): void {
    this.body.replaceChildren();
    this.setBlocked(text);
  }

  showModel(model: RouteCardModel): void {
    if (model.kind === "blocked") {
      this.body.replaceChildren();
      const text = model.reason === "here"
        ? this.i18n.t('alreadyHere')
        : model.reason === "dt"
          ? this.i18n.t('targetDeathTrap')
          : model.reason === "no_room"
            ? this.i18n.t('routeNoRoom')
            : model.text || this.i18n.t('routeMissing');
      this.setBlocked(text);
      return;
    }
    const facts = document.createElement("ul");
    facts.className = "map-route-card__facts";
    const fact = (text: string, cls = ""): void => {
      const li = document.createElement("li");
      if (cls) li.className = cls;
      li.textContent = text;
      facts.appendChild(li);
    };
    fact(this.i18n.plural('routeSteps', model.steps), "map-route-card__steps");
    if (model.zones.length > 0) fact(this.i18n.t('routeCardZones', { zones: model.zones.join(" → ") }), "map-route-card__zones");
    const passages: string[] = [];
    if (model.portals > 0) passages.push(this.i18n.plural('portal', model.portals));
    if (model.doors > 0) passages.push(this.i18n.plural('routeDoors', model.doors));
    if (passages.length > 0) fact(passages.join(" · "), "map-route-card__passages");
    if (model.locked > 0) fact(this.i18n.plural('lockedWarning', model.locked), "map-route-card__locked");
    if (model.delayed > 0) {
      fact(this.i18n.t('routeCardDelays', { count: model.delayed, seconds: Math.round(model.delayMS / 100) / 10 }), "map-route-card__delays");
    }
    if (model.conditions.length > 0) {
      fact(this.i18n.t('routeThroughConditional', { conditions: model.conditions.join(", ") }), "map-route-card__conditional");
    }

    const heading = document.createElement("h4");
    heading.className = "map-route-card__warnings-title";
    heading.textContent = this.i18n.t('routeCardWarnings');
    const warnings = document.createElement("ol");
    warnings.className = "map-route-card__warnings";
    if (model.warnings.length === 0) {
      const none = document.createElement("li");
      none.className = "map-route-card__no-warnings";
      none.textContent = this.i18n.t('routeCardNoWarnings');
      warnings.appendChild(none);
    }
    for (const w of model.warnings) warnings.appendChild(this.warningItem(w));
    this.body.replaceChildren(facts, heading, warnings);
    this.setBlocked(null);
    if (!this.stopTouched) this.stopBox.checked = model.hazards > 0;
    this.ready = true;
    this.goButton.disabled = this.starting;
  }

  /** The walk start this card asked for is in flight (true) or settled. */
  setStarting(starting: boolean): void {
    this.starting = starting;
    this.goButton.disabled = starting || !this.ready;
    this.goButton.setAttribute("aria-busy", starting ? "true" : "false");
  }

  isStarting(): boolean { return this.starting; }

  private warningItem(w: RouteWarning): HTMLLIElement {
    const li = document.createElement("li");
    li.className = w.hazard ? "map-route-card__warning map-route-card__warning--hazard" : "map-route-card__warning";
    const head = document.createElement("button");
    head.type = "button";
    head.className = "map-route-card__warning-place";
    const step = document.createElement("strong");
    step.textContent = this.i18n.t('routeWarningStep', { step: w.step });
    const place = document.createElement("span");
    place.textContent = this.i18n.t('routeWarningPlace', { room: w.hint || this.i18n.t('cell'), zone: w.zone });
    head.append(step, place);
    head.addEventListener("click", () => this.handlers.onShowCell?.({ zone: w.zone, x: w.x, y: w.y, l: w.l }));
    li.appendChild(head);
    if (w.hazard) {
      const hazard = document.createElement("div");
      hazard.className = "map-route-card__hazard";
      hazard.textContent = this.i18n.t('routeWarningHazard', { hazard: w.hazard });
      li.appendChild(hazard);
    }
    if (w.strategy) {
      const strategy = document.createElement("div");
      strategy.className = "map-route-card__strategy";
      strategy.textContent = this.i18n.t('routeWarningStrategy', { strategy: w.strategy });
      li.appendChild(strategy);
    }
    return li;
  }

  private setBlocked(text: string | null): void {
    this.reason.hidden = text === null;
    this.reason.textContent = text ?? "";
    this.stopLabel.hidden = text !== null;
    if (text !== null) {
      this.ready = false;
      this.goButton.disabled = true;
      this.goButton.title = this.i18n.t('routeGoDisabled', { reason: text });
    } else {
      this.goButton.removeAttribute("title");
    }
  }
}

// The box a walk paused before a hazard shows: where, what, the player's
// strategy there, and how to go on (the walk's own Continue / Stop).
export interface WalkAheadCellLines { place: string; hazard: string; strategy: string }

// The pause box's text: a title, then every hazard cell of the hop (one pipe
// hop may cross several), each with its place, hazard and strategy — the
// strategy with its author when an agent wrote it — and how to go on.
export function walkAheadLines(ahead: MapWalkAhead, total: number, i18n: MapperI18n): { title: string; cells: WalkAheadCellLines[]; hint: string } {
  const cells = aheadCells(ahead);
  return {
    title: i18n.t(cells.length > 1 ? 'walkAheadTitleMany' : 'walkAheadTitle', { step: ahead.step, total, count: cells.length }),
    cells: cells.map((c) => ({
      place: i18n.t('walkAheadPlace', { room: c.hint || i18n.t('cell'), zone: c.zone, x: c.x, y: c.y, l: c.l }),
      hazard: i18n.t('walkAheadHazard', { hazard: c.hazard }),
      strategy: !c.strategy
        ? i18n.t('walkAheadNoStrategy')
        : c.author
          ? i18n.t('walkAheadStrategyBy', { strategy: c.strategy, author: c.author })
          : i18n.t('walkAheadStrategy', { strategy: c.strategy }),
    })),
    hint: i18n.t(cells.length > 1 ? 'walkAheadHintMany' : 'walkAheadHint'),
  };
}

// The hover tip's knowledge rows, short: the hazard and strategy clipped to
// one line each, flags for a note and a battle log, and the bookmark name.
export function tipKnowledgeRows(
  entry: { hazard: string; strategy: string; note: boolean; battle_log: boolean; favorite: boolean; label: string },
  roomName: string,
  i18n: MapperI18n,
): Array<{ cls: string; text: string }> {
  const rows: Array<{ cls: string; text: string }> = [];
  if (entry.hazard) rows.push({ cls: "map-tip__hazard", text: i18n.t('tipHazard', { hazard: clipText(entry.hazard, 90) }) });
  if (entry.strategy) rows.push({ cls: "map-tip__strategy", text: i18n.t('tipStrategy', { strategy: clipText(entry.strategy, 120) }) });
  const more: string[] = [];
  if (entry.note) more.push(i18n.t('tipNote'));
  if (entry.battle_log) more.push(i18n.t('tipBattleLog'));
  if (more.length > 0) rows.push({ cls: "map-tip__notes", text: more.join(" · ") });
  if (entry.favorite) rows.push({ cls: "map-tip__bookmark", text: i18n.t('tipBookmark', { name: clipText(entry.label || roomName, 60) }) });
  return rows;
}
