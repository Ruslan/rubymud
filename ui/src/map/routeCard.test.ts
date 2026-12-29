import { describe, expect, it, vi } from "vitest";

import { createMapperI18n } from "./i18n";
import { parseWalkAhead, routeCardModel } from "./knowledge";
import { RouteCard, tipKnowledgeRows, walkAheadLines } from "./routeCard";

// Invented test location (see knowledge.test.ts).
const target = { zone: "Лощина проб", x: 0, y: 2, l: 0, name: "Лавка стеклянных пуговиц" };
const reachable = {
  reachable: true, doors: 1, delayed_openings: 1, open_delay_ms: 2000,
  steps: [{ step: 1, zone: "Лощина проб" }, { step: 2, zone: "Лощина проб" }],
  zones: ["Лощина проб"], portals: 0,
  warnings: [{ step: 1, zone: "Лощина проб", x: 0, y: 1, l: 0, hint: "Колодец с синей крышкой", hazard: "слизни-тестировщики", strategy: "перейти колодец бегом" }],
};

function card(locale = "en") {
  const handlers = { onGo: vi.fn(), onRefresh: vi.fn(), onClose: vi.fn(), onShowCell: vi.fn() };
  const c = new RouteCard(createMapperI18n(locale), target, handlers);
  document.body.appendChild(c.element);
  const go = c.element.querySelector<HTMLButtonElement>(".map-route-card__go")!;
  const stop = c.element.querySelector<HTMLInputElement>(".map-route-card__stop-box")!;
  return { c, handlers, go, stop };
}

describe("route card", () => {
  it("starts loading with «Go» disabled", () => {
    const { c, go } = card();
    expect(c.element.textContent).toContain('Route to "Лавка стеклянных пуговиц"');
    expect(c.element.textContent).toContain("Лощина проб (0,2,0)");
    expect(c.element.textContent).toContain("Planning the route…");
    expect(go.disabled).toBe(true);
    c.element.remove();
  });

  it("lists steps, doors, delays and the hazard on the way with its step, and goes with the stop flag", () => {
    const { c, handlers, go, stop } = card();
    c.showModel(routeCardModel(reachable));
    const text = c.element.textContent ?? "";
    expect(text).toContain("2 steps");
    expect(text).toContain("Zones: Лощина проб");
    expect(text).toContain("1 door");
    expect(text).toContain("Opening delays: 1, 2 s in total");
    const warning = c.element.querySelector(".map-route-card__warning--hazard")!;
    expect(warning.textContent).toContain("Step 1");
    expect(warning.textContent).toContain("Колодец с синей крышкой · Лощина проб");
    expect(warning.textContent).toContain("⚠ слизни-тестировщики");
    expect(warning.textContent).toContain("Strategy: перейти колодец бегом");
    // A hazard on the way: stopping before it is the default.
    expect(stop.checked).toBe(true);
    expect(go.disabled).toBe(false);
    go.click();
    expect(handlers.onGo).toHaveBeenCalledWith(true);
    stop.click();
    go.click();
    expect(handlers.onGo).toHaveBeenLastCalledWith(false);
    // The player's own choice survives a refresh of the same card.
    c.showModel(routeCardModel(reachable));
    expect(stop.checked).toBe(false);
    warning.querySelector("button")!.click();
    expect(handlers.onShowCell).toHaveBeenCalledWith({ zone: "Лощина проб", x: 0, y: 1, l: 0 });
    c.element.remove();
  });

  // A walk start in flight: «Go» is off until it settles, and a refresh of the
  // card meanwhile does not turn it back on.
  it("keeps «Go» disabled while the start is in flight", () => {
    const { c, handlers, go } = card();
    c.showModel(routeCardModel(reachable));
    c.setStarting(true);
    expect(go.disabled).toBe(true);
    expect(go.getAttribute("aria-busy")).toBe("true");
    go.click();
    c.showModel(routeCardModel(reachable));
    expect(go.disabled).toBe(true);
    go.click();
    expect(handlers.onGo).not.toHaveBeenCalled();
    c.setStarting(false);
    expect(go.disabled).toBe(false);
    go.click();
    expect(handlers.onGo).toHaveBeenCalledTimes(1);
    c.element.remove();
  });

  it("says when nothing is recorded on the way and leaves the stop unchecked", () => {
    const { c, stop } = card();
    c.showModel(routeCardModel({ ...reachable, warnings: [] }));
    expect(c.element.textContent).toContain("No hazard or strategy is recorded on the route.");
    expect(stop.checked).toBe(false);
    c.element.remove();
  });

  it.each([
    [{ reachable: false, dt: true }, "target is a death trap"],
    [{ reachable: false, no_room: true }, "Nothing is recorded at this cell: a route ends in a room."],
    [{ reachable: true, here: true, steps: [] }, "you are already here"],
    [{ reachable: false, reason: "position lost — use I'm here" }, "position lost — use I'm here"],
    [{ reachable: false }, "no route"],
  ])("disables «Go» with the reason for %j", (res, reason) => {
    const { c, handlers, go, stop } = card();
    c.showModel(routeCardModel(res));
    expect(go.disabled).toBe(true);
    expect(go.title).toBe(`Cannot go: ${reason}`);
    expect(c.element.querySelector(".map-route-card__reason")?.textContent).toBe(reason);
    expect(stop.closest("label")!.hidden).toBe(true);
    go.click();
    expect(handlers.onGo).not.toHaveBeenCalled();
    c.element.remove();
  });

  it("is in Russian with Russian plurals, and closes on Esc and ×", () => {
    const { c, handlers } = card("ru");
    c.showModel(routeCardModel({ ...reachable, steps: Array.from({ length: 5 }, (_, i) => ({ step: i + 1, zone: "Лощина проб" })) }));
    const text = c.element.textContent ?? "";
    expect(text).toContain("Маршрут к «Лавка стеклянных пуговиц»");
    expect(text).toContain("5 шагов");
    expect(text).toContain("Шаг 1");
    expect(text).toContain("Стратегия: перейти колодец бегом");
    expect(c.element.querySelector(".map-route-card__go")?.textContent).toBe("Идти");
    expect(c.element.querySelector(".map-route-card__stop")?.textContent).toBe("Остановиться перед опасной клеткой");
    c.element.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    c.element.querySelector<HTMLButtonElement>(".map-route-card__close")!.click();
    expect(handlers.onClose).toHaveBeenCalledTimes(2);
    c.element.remove();
  });
});

describe("walk paused before a hazard and the hover tip", () => {
  it("says what is ahead, the strategy and how to go on", () => {
    const ru = createMapperI18n("ru");
    const lines = walkAheadLines({ zone: "Лощина проб", x: 0, y: 1, l: 0, hint: "Колодец с синей крышкой", hazard: "слизни-тестировщики", strategy: "перейти колодец бегом", step: 2 }, 3, ru);
    expect(lines).toEqual({
      title: "Остановка перед опасной клеткой — шаг 2 из 3",
      cells: [{
        place: "Колодец с синей крышкой · Лощина проб (0,1,0)",
        hazard: "⚠ слизни-тестировщики",
        strategy: "Стратегия: перейти колодец бегом",
      }],
      hint: "«Продолжить» проведёт через эту клетку; «Стоп» закончит маршрут здесь.",
    });
    const en = createMapperI18n("en");
    expect(walkAheadLines({ zone: "Лощина проб", x: 0, y: 1, l: 0, hazard: "слизни", step: 2 }, 3, en).cells[0]!.strategy)
      .toBe("No strategy is recorded for this cell.");
  });

  // One pipe hop crosses several hazard cells: the box lists them all, and a
  // strategy an agent wrote names its author (the player's own has none).
  it("lists every hazard cell of one hop, with the strategy's author", () => {
    const en = createMapperI18n("en");
    const ahead = parseWalkAhead({
      zone: "Лощина проб", x: 0, y: 1, l: 0, hint: "Колодец с синей крышкой", hazard: "слизни", strategy: "бегом", author: "агент-проб", step: 2,
      also: [
        { zone: "Лощина проб", x: 0, y: 2, l: 0, hazard: "сквозняк", strategy: "держаться стены" },
        { zone: 7 },
        null,
      ],
    })!;
    expect(ahead.also).toHaveLength(1);
    const lines = walkAheadLines(ahead, 4, en);
    expect(lines.title).toBe("Paused before 2 hazard cells of one move — step 2 of 4");
    expect(lines.cells.map((c) => c.strategy)).toEqual([
      "Strategy (агент-проб): бегом",
      "Strategy: держаться стены",
    ]);
    expect(lines.cells[1]!.place).toBe("cell · Лощина проб (0,2,0)");
    expect(lines.hint).toContain("all of these cells in one move");
    const ru = createMapperI18n("ru");
    expect(walkAheadLines(ahead, 4, ru).cells[0]!.strategy).toBe("Стратегия (автор: агент-проб): бегом");
  });

  it("gives the tip short rows: hazard, strategy, note flags, bookmark", () => {
    const en = createMapperI18n("en");
    const rows = tipKnowledgeRows({ hazard: "слизни-тестировщики", strategy: "б".repeat(300), note: true, battle_log: true, favorite: true, label: "" }, "Колодец с синей крышкой", en);
    expect(rows.map((r) => r.cls)).toEqual(["map-tip__hazard", "map-tip__strategy", "map-tip__notes", "map-tip__bookmark"]);
    expect(rows[0]!.text).toBe("⚠ Hazard: слизни-тестировщики");
    expect([...rows[1]!.text].length).toBeLessThan(140);
    expect(rows[2]!.text).toBe("📝 note · ⚔ battle log");
    expect(rows[3]!.text).toBe("★ Колодец с синей крышкой");
    expect(tipKnowledgeRows({ hazard: "", strategy: "", note: false, battle_log: false, favorite: true, label: "Пуговицы" }, "x", en))
      .toEqual([{ cls: "map-tip__bookmark", text: "★ Пуговицы" }]);
  });
});
