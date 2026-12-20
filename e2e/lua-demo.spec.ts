// Lua scripting PROTOTYPE demo (branch proto/lua; scripts/e2e_lua_demo).
// mudhost loads e2e/fixtures/lua/*.lua (MUDHOST_LUA_DIR); the scripting test
// MUD (bin/e2e-script-mud) plays an invented group fight that the test pushes
// line by line. The script keeps a "Группа" panel (HP bars, heal buttons) and
// a "Бой" panel (round, foe, heals, kills, events), and its macro heals the
// tank by itself when the tank drops under 35 %. Every claim is asserted:
// the commands the MUD received, what the panels show, the restore after F5.
// Playwright records the page; the script turns it into an MP4.
import { copyFileSync, mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";

import { LiveStack, repoRoot } from "./live-stack";

const GREETING = "Welcome to the scripting test hall.";
const LUA_DIR = join(repoRoot, "e2e", "fixtures", "lua");
const ROUND_MS = Number(process.env.DEMO_ROUND_MS ?? "1400");

type Party = Record<string, [number, number]>;
const party: Party = {
  "Ворлак": [400, 400], "Эйса": [220, 220], "Сорен": [260, 260], "Мирела": [180, 180], "Кетт": [240, 240],
};
const partyLine = () => "Отряд: " + Object.entries(party).map(([n, [hp, max]]) => `${n} ${hp}/${max}`).join(", ");

test("a Lua script fires a macro and renders live panels", async ({ page }, testInfo) => {
  test.setTimeout(5 * 60_000);
  const stack = await LiveStack.start({ scriptMud: true, mudhostEnv: { MUDHOST_LUA_DIR: LUA_DIR } });
  let cursor = 0;
  const expectSent = async (...lines: string[]) => {
    await expect.poll(async () => (await stack.receivedCommands(cursor)).map((r) => r.line), {
      message: `MUD should receive ${JSON.stringify(lines)}`,
    }).toEqual(lines);
    cursor += lines.length;
  };
  const row = (name: string) => page.locator(".script-panel[data-panel='Группа'] tr", { hasText: name });
  const stat = (label: string) => page.locator(".script-stat", { hasText: label }).locator(".script-stat__value");
  const round = async (lines: string[], foe: string) => {
    await stack.pushLines(...lines, partyLine(), `<412ж 96м> [голем: ${foe}]`);
    await page.waitForTimeout(ROUND_MS);
  };
  try {
    await page.context().addInitScript(() => {
      localStorage.setItem("pane-layout", JSON.stringify({
        columns: [
          { id: "col-main", panes: [{ id: "pane-main", buffer: "main" }], rowSizes: [100] },
          { id: "col-panels", panes: [{ id: "pane-panels", buffer: "~panels" }], rowSizes: [100] },
        ],
        colSizes: [54, 46],
      }));
    });
    await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
    await installCaption(page);

    // The script itself, shown before it runs.
    await showSource(page, readFileSync(join(LUA_DIR, "group-guard.lua"), "utf8"));
    await caption(page, "RubyMUD · прототип Lua-скриптов", "Скрипт «Страж группы»: панели, автолечение танка, счётчик убитых. Этот файл лежит в папке скриптов.");
    await page.waitForTimeout(9000);
    await hideSource(page);

    await caption(page, "Подключаемся к тестовому маду", "При подключении хост загружает скрипт; пустые панели уже нарисованы");
    await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
    await page.locator("#connection-status").click();
    await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
    await expect(page.locator(".script-panel[data-panel='Группа']")).toBeVisible();
    await expect(stat("раунд")).toHaveText("0");
    await page.waitForTimeout(2200);

    await caption(page, "Мад присылает состав отряда", "Одна строка «Отряд: …» → триггер разбирает её в цикле gmatch → таблица группы");
    await stack.pushLines("Валунный голем загораживает проход, в его трещинах тлеет мох.", partyLine());
    await expect(row("Кетт")).toBeVisible();
    await expect(row("Ворлак").locator(".script-bar__label")).toHaveText("400/400");
    await page.waitForTimeout(2500);

    await caption(page, "Бой: полоски обновляются после каждого раунда", "Панель перерисовывается целиком из состояния скрипта, не дописывается в ленту");
    party["Ворлак"][0] = 330; party["Сорен"][0] = 230;
    await round(["Ворлак бьёт валунного голема щитом.", "Валунный голем обрушивает кулак на Ворлака.", "Эйса пронзает голема копьём."], "слегка ранен");
    party["Ворлак"][0] = 250; party["Мирела"][0] = 150;
    await round(["Валунный голем топчет землю, камни летят в отряд.", "Сорен поджигает мох на големе."], "ранен");
    party["Ворлак"][0] = 190; party["Кетт"][0] = 200;
    await round(["Валунный голем бьёт Ворлака с размаху.", "Кетт рубит голема топором."], "ранен");
    await expect(row("Ворлак").locator(".script-bar")).toHaveAttribute("data-level", "warn");
    expect(await stack.receivedCommands(cursor)).toEqual([]);

    await caption(page, "Танк ниже 35 % — макрос лечит сам", "watch() видит, что условие стало истинным, и отправляет команду в мад");
    party["Ворлак"][0] = 120;
    await round(["Валунный голем впечатывает Ворлака в стену!"], "изранен");
    await expectSent("колдовать исцеление Ворлак");
    await expect(row("Ворлак").locator(".script-badge", { hasText: "лечу" })).toBeVisible();
    await expect(page.locator("#pane-main, .pane").getByText("[lua] Ворлак: 30% — колдую исцеление").first()).toBeVisible();
    await expect(stat("исцелений")).toHaveText("1");
    await page.waitForTimeout(2600);

    party["Ворлак"][0] = 270;
    await stack.pushLines("Твоё исцеление касается: Ворлак (+150).", partyLine());
    await expect(row("Ворлак").locator(".script-bar__label")).toHaveText("270/400");
    await expect(row("Ворлак").locator(".script-badge", { hasText: "лечу" })).toHaveCount(0);
    await page.waitForTimeout(2000);

    await caption(page, "Кнопка в панели — команда по клику игрока", "Сорен проседает: красная кнопка «лечить» в его строке");
    party["Сорен"][0] = 70; party["Эйса"][0] = 170;
    await round(["Валунный голем швыряет обломок в Сорена.", "Эйса колет голема в сочленение."], "изранен");
    await expect(row("Сорен").locator(".script-bar")).toHaveAttribute("data-level", "bad");
    const healSoren = row("Сорен").getByRole("button", { name: "лечить" });
    await expect(healSoren).toHaveAttribute("data-level", "bad");
    await healSoren.hover();
    await page.waitForTimeout(900);
    await healSoren.click();
    await expectSent("колдовать исцеление Сорен");
    party["Сорен"][0] = 230;
    await stack.pushLines("Твоё исцеление касается: Сорен (+160).", partyLine());
    await expect(row("Сорен").locator(".script-bar__label")).toHaveText("230/260");
    await page.waitForTimeout(2200);

    await caption(page, "Добиваем голема", "Счётчик убитых — хранимая таблица store(«убитые»)");
    party["Ворлак"][0] = 240;
    await round(["Кетт и Ворлак бьют одновременно, по голему бегут трещины."], "при смерти");
    await stack.pushLines("Валунный голем повержен!", "Голем рассыпается грудой мшистых камней.");
    await expect(stat("убито")).toHaveText("1");
    await expect(page.locator(".script-panel[data-panel='Бой'] .script-line").first()).toHaveText("Валунный голем повержен");
    await expect(stat("раунд")).toHaveText("6");
    await page.waitForTimeout(2600);

    await caption(page, "F5: панели возвращаются сразу", "Сервер держит последний кадр в памяти и отдаёт его при переподключении; в базу кадры не пишутся");
    await page.waitForTimeout(1200);
    await page.reload();
    await installCaption(page);
    await caption(page, "F5: панели возвращаются сразу", "Сервер держит последний кадр в памяти и отдаёт его при переподключении; в базу кадры не пишутся");
    await expect(stat("убито")).toHaveText("1");
    await expect(row("Сорен").locator(".script-bar__label")).toHaveText("230/260");
    await page.waitForTimeout(3000);

    expect(await stack.receivedCommands(cursor)).toEqual([]);
    await caption(page, "Итого: 1 макрос и 1 клик → 2 команды в мад, 2 панели живут сами", "Прототип: gopher-lua, триггеры, watch, state/store, панели grid/flex/lines, кнопки");
    await page.waitForTimeout(4500);
  } finally {
    await page.close();
    const video = page.video();
    if (video) {
      const out = join(repoRoot, "tmp", "e2e-lua-demo");
      mkdirSync(out, { recursive: true });
      copyFileSync(await video.path(), join(out, "lua-demo.webm"));
      testInfo.annotations.push({ type: "video", description: join(out, "lua-demo.webm") });
    }
    await stack.cleanup(process.env.KEEP_E2E_ARTIFACTS === "1");
  }
});

async function installCaption(page: Page): Promise<void> {
  await page.evaluate(() => {
    const box = document.createElement("div");
    box.id = "e2e-demo-caption";
    box.style.cssText = "position:fixed;left:50%;bottom:18px;transform:translateX(-50%);z-index:99999;" +
      "background:rgba(12,16,24,.88);color:#f2f4f8;border-radius:10px;padding:10px 18px;max-width:80vw;" +
      "font:600 18px/1.35 system-ui,sans-serif;text-align:center;box-shadow:0 6px 24px rgba(0,0,0,.35);pointer-events:none";
    box.innerHTML = '<div data-title></div><div data-sub style="font-weight:400;font-size:14px;opacity:.85"></div>';
    document.body.appendChild(box);
  });
}

async function caption(page: Page, title: string, sub: string): Promise<void> {
  await page.evaluate(([t, s]) => {
    const box = document.getElementById("e2e-demo-caption");
    if (!box) return;
    (box.querySelector("[data-title]") as HTMLElement).textContent = t;
    (box.querySelector("[data-sub]") as HTMLElement).textContent = s;
  }, [title, sub]);
}

async function showSource(page: Page, source: string): Promise<void> {
  await page.evaluate((src) => {
    const box = document.createElement("pre");
    box.id = "e2e-demo-source";
    box.style.cssText = "position:fixed;inset:24px 24px 96px 24px;z-index:99998;margin:0;padding:16px 20px;overflow:hidden;" +
      "background:rgba(14,17,21,.97);color:#d7e0ea;border:1px solid #2f3a44;border-radius:10px;" +
      "font:12.5px/1.45 'Fira Code',monospace;column-count:2;column-gap:36px;white-space:pre";
    box.textContent = src;
    document.body.appendChild(box);
  }, source);
}

async function hideSource(page: Page): Promise<void> {
  await page.evaluate(() => document.getElementById("e2e-demo-source")?.remove());
}
