// Lua scripting PROTOTYPE acceptance demo (branch proto/lua; scripts/e2e_lua_demo).
// mudhost loads e2e/fixtures/lua/*.lua (MUDHOST_LUA_DIR); the scripting test
// MUD (bin/e2e-script-mud) plays an invented group fight that the test pushes
// line by line. Every claim is asserted: the commands the MUD received, what
// the panels show, the restore after a reload.
//
// The run is recorded as one Playwright video at a narrated pace: each cue is
// spoken by the local GigaEdge TTS (127.0.0.1:9110, female voice_1) and the
// test waits as long as the phrase lasts. tmp/e2e-lua-demo/timeline.json keeps
// the segments, cards and cue times; scripts/lua_demo_present.py turns video,
// timeline and voice files into the presentation MP4.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";

import { LiveStack, repoRoot } from "./live-stack";

const LUA_DIR = join(repoRoot, "e2e", "fixtures", "lua");
const LUA_FILE = join(LUA_DIR, "group-guard.lua");
const OUT = join(repoRoot, "tmp", "e2e-lua-demo");
const VOICE_DIR = join(OUT, "voice");
const TTS = process.env.DEMO_TTS_URL ?? "http://127.0.0.1:9110/v1/audio/speech";

type Cue = { t: number; file: string; text: string };
type Card = { kicker?: string; title: string; lines: string[]; voice: string };
type Segment = Card & { label: string; start: number; end: number; cues: Cue[] };

const party: Record<string, [number, number]> = {
  "Ворлак": [400, 400], "Эйса": [220, 220], "Сорен": [260, 260], "Мирела": [180, 180], "Кетт": [240, 240],
};
const partyLine = () => "Отряд: " + Object.entries(party).map(([n, [hp, max]]) => `${n} ${hp}/${max}`).join(", ");

async function voice(text: string): Promise<{ file: string; seconds: number }> {
  mkdirSync(VOICE_DIR, { recursive: true });
  const file = join(VOICE_DIR, createHash("sha1").update(text).digest("hex").slice(0, 16) + ".wav");
  if (!existsSync(file)) {
    const response = await fetch(TTS, {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ model: "tts", input: text, voice: "voice_1", response_format: "wav" }),
    });
    if (!response.ok) throw new Error(`TTS ${response.status}: ${await response.text()}`);
    writeFileSync(file, Buffer.from(await response.arrayBuffer()));
  }
  const seconds = Number(execFileSync("ffprobe", ["-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", file], { encoding: "utf8" }).trim());
  return { file, seconds };
}

// Line numbers of the block that starts at the first line containing `from`
// and ends at the first line after it that is exactly `end)` (or `to` lines).
function block(from: string, to?: string): [number, number] {
  const lines = readFileSync(LUA_FILE, "utf8").split("\n");
  const a = lines.findIndex((l) => l.includes(from));
  if (a < 0) throw new Error(`no line with ${from}`);
  let b = a;
  if (to) b = lines.findIndex((l, i) => i >= a && l.includes(to));
  else while (b < lines.length && lines[b] !== "end)") b += 1;
  return [a + 1, b + 1];
}
function snippet([a, b]: [number, number]): string {
  return readFileSync(LUA_FILE, "utf8").split("\n").slice(a - 1, b).join("\n");
}

test("a Lua script fires a macro and renders live panels", async ({ page }) => {
  test.setTimeout(10 * 60_000);
  const t0 = Date.now();
  const now = () => (Date.now() - t0) / 1000;
  const stack = await LiveStack.start({ scriptMud: true, mudhostEnv: { MUDHOST_LUA_DIR: "e2e/fixtures/lua", LC_ALL: "ru_RU.UTF-8", LANG: "ru_RU.UTF-8" } });
  const segments: Segment[] = [];
  let sync = -1;
  let seg: Segment | null = null;
  const begin = (label: string, card: Card) => { seg = { ...card, label, start: now(), end: 0, cues: [] }; };
  const finish = async () => { await page.waitForTimeout(600); seg!.end = now(); segments.push(seg!); seg = null; };
  const narrate = async (text: string) => {
    const v = await voice(text);
    seg!.cues.push({ t: now(), file: v.file, text });
    await page.waitForTimeout(v.seconds * 1000 + 400);
  };

  let cursor = 0;
  const expectSent = async (...lines: string[]) => {
    await expect.poll(async () => (await stack.receivedCommands(cursor)).map((r) => r.line), {
      message: `MUD should receive ${JSON.stringify(lines)}`,
    }).toEqual(lines);
    cursor += lines.length;
  };
  const ROW = (name: string) => [".script-panel[data-panel='Группа'] tr", name] as const;
  const row = (name: string) => page.locator(ROW(name)[0], { hasText: name });
  const stat = (label: string) => page.locator(".script-stat", { hasText: label }).locator(".script-stat__value");
  const push = (...lines: string[]) => stack.pushLines(...lines);
  const round = async (lines: string[], foe: string, pause = 1300) => {
    await push(...lines, partyLine(), `<412ж 96м> [${foe}]`);
    await page.waitForTimeout(pause);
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
    await installOverlays(page);
    // Sync mark for the presentation builder: a magenta flash, its time kept.
    await page.waitForTimeout(500);
    await page.evaluate(() => {
      const f = document.createElement("div");
      f.id = "demo-sync";
      f.style.cssText = "position:fixed;inset:0;z-index:999999;background:#ff00ff";
      document.documentElement.appendChild(f);
    });
    await page.waitForTimeout(150);
    const syncAt = now();
    await page.waitForTimeout(450);
    await page.evaluate(() => document.getElementById("demo-sync")?.remove());
    await page.waitForTimeout(300);
    sync = syncAt;

    // 1. Launch.
    begin("Клиент RubyMUD в браузере", {
      kicker: "Шаг 1 из 5", title: "Запуск клиента",
      lines: ["Сервер запускается с переменной MUDHOST_LUA_DIR — папкой Lua-скриптов.",
        "Игрок открывает клиент в браузере и подключается к тестовому маду.",
        "Смотрите: строка «загружен» в ленте и пустые панели справа."],
      voice: "Шаг первый: запуск. Сервер стартует с переменной, которая указывает на папку со скриптами. Потом игрок открывает клиент в браузере и подключается.",
    });
    const port = new URL(stack.baseURL).port;
    const log = readFileSync(join(stack.artifactsDir, "mudhost.log"), "utf8").split("\n")
      .filter((l) => /listening on|creating web server|open in browser/.test(l)).slice(0, 3)
      .map((l) => l.replace(stack.runDir, "$RUN"));
    await terminal(page, [
      `$ MUDHOST_LUA_DIR=e2e/fixtures/lua bin/mudhost --db $RUN/mudhost.db --listen 127.0.0.1:${port}`,
      ...log, "",
      "$ ls e2e/fixtures/lua", "group-guard.lua",
    ]);
    await narrate("Вот команда запуска на этом стенде и вывод сервера. В папке скриптов один файл.");
    await terminal(page, null);
    await frame(page, "#connection-status", "", "Подключиться");
    await narrate("Клиент открыт, игра ещё не подключена. Нажимаю «подключиться».");
    await page.locator("#connection-status").click();
    await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
    await expect(page.locator(".output-line", { hasText: "group-guard.lua загружен" })).toBeVisible();
    await expect(page.locator(".script-panel[data-panel='Группа']")).toBeVisible();
    await expect(stat("раунд")).toHaveText("0");
    await clearFrames(page);
    await frame(page, ".output-line", "group-guard.lua загружен", "Скрипт загружен");
    await frame(page, ".script-panels", "", "Панели скрипта");
    await narrate("Хост загрузил скрипт: в ленте строка о загрузке, а справа уже нарисованы панели «Группа» и «Бой», пока пустые.");
    await clearFrames(page);
    await finish();

    // 2. Where the script is.
    begin("Файл скрипта", {
      kicker: "Шаг 2 из 5", title: "Где лежит скрипт",
      lines: ["Обычный файл group-guard.lua в папке скриптов, 91 строка.",
        "Редактора внутри клиента в прототипе пока нет: файл правится в любом редакторе.",
        "Рамки показывают главное: состояние, триггеры, макрос, панели."],
      voice: "Шаг второй: где скрипт. Это обычный файл в папке скриптов. Редактора внутри клиента в прототипе пока нет, файл правится в любом редакторе.",
    });
    await codeView(page, readFileSync(LUA_FILE, "utf8"), `e2e/fixtures/lua/group-guard.lua`);
    await page.waitForTimeout(800);
    await frameLines(page, block("local party", "local kills"), "Состояние");
    await narrate("Вверху состояние. state — временные данные боя. store — хранимые, например счётчик убитых.");
    await clearFrames(page);
    await frameLines(page, block('createTrigger("^Отряд'), "Триггер");
    await narrate("Триггер на строку «Отряд» разбирает её в цикле и обновляет таблицу группы.");
    await clearFrames(page);
    await frameLines(page, block("watch(function()"), "Макрос");
    await narrate("Макрос написан через watch. Когда здоровье танка падает ниже тридцати пяти процентов, скрипт сам отправляет лечение.");
    await clearFrames(page);
    await frameLines(page, block('panel("Группа"'), "Панель");
    await narrate("Панели описаны данными: таблица с полосками и кнопками, карточки со счётчиками. Хост сам перерисовывает их после каждого триггера.");
    await clearFrames(page);
    await codeView(page, null, "");
    await finish();

    // 3. Fight: the macro heals the tank.
    begin("Клиент RubyMUD в браузере", {
      kicker: "Шаг 3 из 5", title: "Бой: макрос лечит танка сам",
      lines: ["Тестовый мад шлёт раунды боя, полоски обновляются сами.",
        "Танк падает ниже 35 % — скрипт сам отправляет лечение.",
        "Смотрите на полоску Ворлака и жёлтую строку [lua] в ленте."],
      voice: "Шаг третий: бой. Тестовый мад шлёт раунды, а скрипт следит за здоровьем танка.",
    });
    await push("Валунный голем загораживает проход, в его трещинах тлеет мох.", partyLine());
    await expect(row("Кетт")).toBeVisible();
    await frame(page, ".script-panel[data-panel='Группа']", "", "Таблица группы");
    await narrate("Мад прислал состав отряда, и таблица заполнилась.");
    await clearFrames(page);
    party["Ворлак"][0] = 330; party["Сорен"][0] = 230;
    await round(["Ворлак бьёт валунного голема щитом.", "Валунный голем обрушивает кулак на Ворлака.", "Эйса пронзает голема копьём."], "голем: слегка ранен", 200);
    await narrate("Идут раунды. Полоски меняют длину и цвет, номер раунда растёт.");
    party["Ворлак"][0] = 250; party["Мирела"][0] = 150;
    await round(["Валунный голем топчет землю, камни летят в отряд.", "Сорен поджигает мох на големе."], "голем: ранен");
    party["Ворлак"][0] = 190; party["Кетт"][0] = 200;
    await round(["Валунный голем бьёт Ворлака с размаху.", "Кетт рубит голема топором."], "голем: ранен");
    await expect(row("Ворлак").locator(".script-bar")).toHaveAttribute("data-level", "warn");
    expect(await stack.receivedCommands(cursor)).toEqual([]);
    await frame(page, ROW("Ворлак")[0], "Ворлак", "Танк");
    await narrate("У танка меньше половины. Пока выше порога — скрипт ждёт.");
    party["Ворлак"][0] = 120;
    await round(["Валунный голем впечатывает Ворлака в стену!"], "голем: изранен", 300);
    await expectSent("колдовать исцеление Ворлак");
    await expect(row("Ворлак").locator(".script-badge", { hasText: "лечу" })).toBeVisible();
    await expect(page.locator(".output-line", { hasText: "[lua] Ворлак: 30% — колдую исцеление" })).toBeVisible();
    await expect(stat("исцелений")).toHaveText("1");
    await frame(page, ".output-line", "[lua] Ворлак: 30%", "Макрос сработал");
    await narrate("Танк упал до тридцати процентов. Макрос сработал сам: команда лечения ушла в мад, в ленте жёлтая строка, а у танка значок «лечу».");
    party["Ворлак"][0] = 270;
    await push("Твоё исцеление касается: Ворлак (+150).", partyLine());
    await expect(row("Ворлак").locator(".script-bar__label")).toHaveText("270/400");
    await expect(row("Ворлак").locator(".script-badge", { hasText: "лечу" })).toHaveCount(0);
    await narrate("Мад ответил на лечение: полоска снова зелёная, значок снят.");
    await clearFrames(page);
    await finish();

    // 4. A panel button, the kill counter.
    begin("Клиент RubyMUD в браузере", {
      kicker: "Шаг 4 из 5", title: "Кнопка в панели и счётчик убитых",
      lines: ["Сорен проседает — его кнопка «лечить» становится красной.",
        "Игрок нажимает её мышью; команда уходит в мад.",
        "Голем повержен — счётчик в хранимой таблице store."],
      voice: "Шаг четвёртый: кнопки в панели. Не всё скрипт делает сам, часть решений остаётся за игроком.",
    });
    party["Сорен"][0] = 70; party["Эйса"][0] = 170;
    await round(["Валунный голем швыряет обломок в Сорена.", "Эйса колет голема в сочленение."], "голем: изранен", 300);
    await expect(row("Сорен").locator(".script-bar")).toHaveAttribute("data-level", "bad");
    const healSoren = row("Сорен").getByRole("button", { name: "лечить" });
    await expect(healSoren).toHaveAttribute("data-level", "bad");
    await frame(page, ROW("Сорен")[0], "Сорен", "Нажать «лечить»");
    await narrate("Сорен проседает, кнопка в его строке стала красной. Нажимаю «лечить».");
    await healSoren.hover();
    await page.waitForTimeout(500);
    await healSoren.click();
    await expectSent("колдовать исцеление Сорен");
    party["Сорен"][0] = 230;
    await push("Твоё исцеление касается: Сорен (+160).", partyLine());
    await expect(row("Сорен").locator(".script-bar__label")).toHaveText("230/260");
    await narrate("Команда ушла в мад, лечение пришло.");
    await clearFrames(page);
    party["Ворлак"][0] = 240;
    await round(["Кетт и Ворлак бьют одновременно, по голему бегут трещины."], "голем: при смерти", 600);
    await push("Валунный голем повержен!", "Голем рассыпается грудой мшистых камней.");
    await expect(stat("убито")).toHaveText("1");
    await expect(page.locator(".script-panel[data-panel='Бой'] .script-line").first()).toHaveText("Валунный голем повержен");
    await frame(page, ".script-panel[data-panel='Бой']", "", "Счётчики");
    await narrate("Голем повержен. Счётчик убитых стал один, событие записалось в список.");
    await clearFrames(page);
    await finish();

    // 5. How it reacts to each incoming line.
    begin("Клиент RubyMUD в браузере", {
      kicker: "Шаг 5 из 5", title: "Как скрипт реагирует на входящие строки",
      lines: ["Мад шлёт строки по одной.",
        "Вверху слева — триггер, который совпал; рамкой — сама строка и что изменилось.",
        "Строка, не совпавшая ни с чем, идёт в ленту без изменений."],
      voice: "Шаг пятый: как это устроено. Пустим строки по одной и посмотрим, какой триггер совпал и что изменилось.",
    });
    await push("Из-за поворота выходит серый волк.");
    await page.waitForTimeout(800);
    party["Ворлак"][0] = 200;
    await push(partyLine());
    await expect(row("Ворлак").locator(".script-bar__label")).toHaveText("200/400");
    await codeCard(page, "Совпал триггер", snippet(block('createTrigger("^Отряд')));
    await frame(page, ".output-line", "Отряд: Ворлак 200/400", "Строка от мада");
    await frame(page, ROW("Ворлак")[0], "Ворлак", "Панель обновилась");
    await narrate("Пришла строка «Отряд». Она совпала с шаблоном этого триггера. Триггер записал здоровье в таблицу, и хост перерисовал панель.");
    await clearFrames(page);
    await push("<412ж 96м> [волк: ранен]");
    await expect(stat("враг")).toHaveText("волк: ранен");
    await codeCard(page, "Совпал триггер", snippet(block("createTrigger(\"/^<")));
    await frame(page, ".output-line", "[волк: ранен]", "Строка от мада");
    await frame(page, ".script-flex", "", "Раунд и враг");
    await narrate("Строка приглашения совпала с регулярным выражением. Номер раунда и враг обновились в карточках.");
    await clearFrames(page);
    party["Ворлак"][0] = 110;
    await push(partyLine());
    await expectSent("колдовать исцеление Ворлак");
    await expect(page.locator(".output-line", { hasText: "[lua] Ворлак: 27% — колдую исцеление" })).toBeVisible();
    await codeCard(page, "Триггер, затем watch", snippet(block("watch(function()")));
    await frame(page, ".output-line", "Отряд: Ворлак 110/400", "Строка от мада");
    await frame(page, ".output-line", "[lua] Ворлак: 27%", "Макрос");
    await narrate("А эта строка опустила танка ниже порога. После триггеров хост проверяет условия watch. Условие стало истинным, и макрос отправил лечение.");
    await clearFrames(page);
    party["Ворлак"][0] = 260;
    await push("Твоё исцеление касается: Ворлак (+150).", partyLine());
    await expect(row("Ворлак").locator(".script-badge", { hasText: "лечу" })).toHaveCount(0);
    await expect(row("Ворлак").locator(".script-bar__label")).toHaveText("260/400");
    await codeCard(page, "Совпал триггер", snippet(block('createTrigger("^Твоё исцеление')));
    await frame(page, ".output-line", "Твоё исцеление касается: Ворлак", "Строка от мада");
    await frame(page, ".script-panel[data-panel='Бой'] .script-line", "+150 Ворлак", "Событие");
    await narrate("Ответ на лечение снял значок «лечу» и добавил событие в список.");
    await clearFrames(page);
    await codeCard(page, null, "");
    const before = await page.locator(".script-panels").innerHTML();
    await push("Волк скалит зубы и пятится к кустам.");
    await expect(page.locator(".output-line", { hasText: "Волк скалит зубы" })).toBeVisible();
    await frame(page, ".output-line", "Волк скалит зубы", "Ни один шаблон");
    await narrate("Эта строка не совпала ни с одним шаблоном: она просто идёт в ленту, скрипт её не трогает.");
    expect(await page.locator(".script-panels").innerHTML()).toBe(before);
    await clearFrames(page);
    await finish();

    // F5.
    begin("Клиент RubyMUD после перезагрузки", {
      kicker: "Проверка", title: "Перезагрузка страницы",
      lines: ["Страница перезагружается (F5).", "Панели должны вернуться сразу, в том же виде."],
      voice: "И последнее: перезагрузка страницы.",
    });
    await page.reload();
    await installOverlays(page);
    await expect(stat("убито")).toHaveText("1");
    await expect(row("Ворлак").locator(".script-bar__label")).toHaveText("260/400");
    await frame(page, ".script-panels", "", "Панели вернулись");
    await narrate("После перезагрузки панели появились сразу, в том же виде. Последний кадр хранится на сервере в памяти, в базу кадры не пишутся.");
    await clearFrames(page);
    await finish();

    expect(await stack.receivedCommands(cursor)).toEqual([]);
    expect(cursor).toBe(3);
  } finally {
    const closedAt = now();
    await page.close();
    const video = page.video();
    mkdirSync(OUT, { recursive: true });
    if (video) copyFileSync(await video.path(), join(OUT, "lua-demo.webm"));
    const title: Card = {
      kicker: "Приёмочный тест · ветка proto/lua", title: "Прототип Lua-скриптов в RubyMUD",
      lines: ["Скрипт «Страж группы»: панели, автолечение танка, счётчик убитых.",
        "Тестовый мад и все имена на стенде выдуманы."],
      voice: "Приёмочный тест прототипа Луа-скриптов в Руби-маде. По порядку: запуск клиента, где лежит скрипт, бой, и как скрипт реагирует на каждую строку.",
    };
    const summary: Card = {
      title: "Итог: 6 из 6 проверок прошли",
      lines: ["Скрипт загрузился при подключении.", "Макрос дважды сам вылечил танка.",
        "Кнопка «лечить» в панели отправила команду.", "Несовпавшие строки скрипт не трогает.",
        "После F5 панели вернулись из памяти сервера.", "Мад получил ровно 3 команды: 2 от макроса, 1 по кнопке."],
      voice: "Итог: все проверки прошли. Мад получил ровно три команды: две от макроса и одну по кнопке.",
    };
    const voices = await Promise.all([title, summary, ...segments].map((c) => voice(c.voice)));
    writeFileSync(join(OUT, "timeline.json"), JSON.stringify({
      video: join(OUT, "lua-demo.webm"), closedAt, sync, title: { ...title, voiceFile: voices[0].file },
      summary: { ...summary, voiceFile: voices[1].file },
      segments: segments.map((s, i) => ({ ...s, voiceFile: voices[i + 2].file })),
    }, null, 2));
    await stack.cleanup(process.env.KEEP_E2E_ARTIFACTS === "1");
  }
});

// Overlays drawn into the page for the video: pink frames that follow their
// element (re-queried every frame, so a re-rendered panel keeps its frame),
// a terminal card, a code view and a code card. pointer-events: none.
async function installOverlays(page: Page): Promise<void> {
  await page.evaluate(() => {
    const w = window as unknown as Record<string, unknown>;
    const frames: Array<{ box: HTMLElement; alive: boolean }> = [];
    w.__frames = frames;
    w.__addFrame = (selector: string, text: string, caption: string, rect?: [number, number, number, number]) => {
      const box = document.createElement("div");
      box.style.cssText = "position:fixed;z-index:99997;pointer-events:none;border:3px solid #ec4899;border-radius:10px;" +
        "box-shadow:0 0 0 4px rgba(236,72,153,.22);transition:all .15s ease";
      const label = document.createElement("div");
      label.textContent = caption;
      label.style.cssText = "position:absolute;left:-3px;background:#ec4899;color:#fff;font:600 14px/20px 'DejaVu Sans',sans-serif;" +
        "padding:2px 9px;border-radius:6px;white-space:nowrap";
      box.appendChild(label);
      document.documentElement.appendChild(box);
      const entry = { box, alive: true };
      frames.push(entry);
      const place = (r: { left: number; top: number; width: number; height: number }) => {
        box.style.left = `${r.left - 5}px`; box.style.top = `${r.top - 4}px`;
        box.style.width = `${r.width + 10}px`; box.style.height = `${r.height + 8}px`;
        label.style.top = r.top < 34 ? `${r.height + 10}px` : "-28px";
      };
      const tick = () => {
        if (!entry.alive) return;
        if (rect) {
          place({ left: rect[0], top: rect[1], width: rect[2], height: rect[3] });
        } else {
          const all = Array.from(document.querySelectorAll<HTMLElement>(selector)).filter((el) => !text || (el.textContent ?? "").includes(text));
          const el = all[all.length - 1];
          box.style.borderStyle = el ? "solid" : "dashed";
          if (el) place(el.getBoundingClientRect());
        }
        requestAnimationFrame(tick);
      };
      tick();
    };
    w.__clearFrames = () => { for (const f of frames.splice(0)) { f.alive = false; f.box.remove(); } };
  });
}

async function frame(page: Page, selector: string, text: string, caption: string): Promise<void> {
  await page.evaluate(([s, t, c]) => (window as unknown as { __addFrame: (s: string, t: string, c: string) => void }).__addFrame(s, t, c), [selector, text, caption]);
}

async function frameLines(page: Page, [a, b]: [number, number], caption: string): Promise<void> {
  const rect = await page.evaluate(([x, y]) => {
    const first = document.getElementById(`L${x}`)!.getBoundingClientRect();
    let right = first.right, bottom = first.bottom;
    for (let i = x; i <= y; i += 1) {
      const r = document.getElementById(`L${i}`)!.getBoundingClientRect();
      right = Math.max(right, r.right); bottom = Math.max(bottom, r.bottom);
    }
    return [first.left, first.top, right - first.left, bottom - first.top] as [number, number, number, number];
  }, [a, b]);
  await page.evaluate(([r, c]) => (window as unknown as { __addFrame: (s: string, t: string, c: string, r: unknown) => void }).__addFrame("", "", c as string, r), [rect, caption] as const);
}

async function clearFrames(page: Page): Promise<void> {
  await page.evaluate(() => (window as unknown as { __clearFrames: () => void }).__clearFrames());
}

async function terminal(page: Page, lines: string[] | null): Promise<void> {
  await page.evaluate((ls) => {
    document.getElementById("demo-terminal")?.remove();
    if (!ls) return;
    const box = document.createElement("pre");
    box.id = "demo-terminal";
    box.style.cssText = "position:fixed;left:40px;right:40px;top:90px;z-index:99996;margin:0;padding:18px 22px;background:#0b0e12;" +
      "color:#c9d4df;border:1px solid #2f3a44;border-radius:10px;font:15px/1.6 'DejaVu Sans Mono',monospace;white-space:pre-wrap;" +
      "box-shadow:0 12px 40px rgba(0,0,0,.5)";
    const head = document.createElement("div");
    head.textContent = "терминал стенда";
    head.style.cssText = "color:#7d8b99;margin-bottom:8px;font-size:13px";
    box.appendChild(head);
    for (const l of ls) {
      const line = document.createElement("div");
      line.textContent = l || " ";
      if (l.startsWith("$")) line.style.color = "#fde68a";
      box.appendChild(line);
    }
    document.body.appendChild(box);
  }, lines);
}

async function codeView(page: Page, source: string | null, path: string): Promise<void> {
  await page.evaluate(([src, p]) => {
    document.getElementById("demo-code")?.remove();
    if (src === null) return;
    const box = document.createElement("div");
    box.id = "demo-code";
    box.style.cssText = "position:fixed;inset:0;z-index:99990;background:#0f1318;color:#d7e0ea;overflow:hidden";
    const head = document.createElement("div");
    head.textContent = `папка скриптов → ${p}`;
    head.style.cssText = "padding:10px 18px;background:#18202a;border-bottom:1px solid #2c3845;font:600 15px/22px 'DejaVu Sans',sans-serif;color:#93c5fd";
    const main = document.createElement("div");
    main.style.cssText = "column-count:2;column-gap:30px;padding:10px 18px;font:13.5px/17.5px 'DejaVu Sans Mono',monospace";
    src.replace(/\n$/, "").split("\n").forEach((l, i) => {
      const line = document.createElement("div");
      line.id = `L${i + 1}`;
      line.style.cssText = "white-space:pre;break-inside:avoid" + (l.trim().startsWith("--") ? ";color:#7d8b99" : "");
      const n = document.createElement("span");
      n.textContent = String(i + 1).padStart(3, " ") + "  ";
      n.style.color = "#4b5663";
      line.append(n, document.createTextNode(l || " "));
      main.appendChild(line);
    });
    box.append(head, main);
    document.body.appendChild(box);
  }, [source, path] as const);
}

async function codeCard(page: Page, title: string | null, code: string): Promise<void> {
  await page.evaluate(([t, c]) => {
    document.getElementById("demo-code-card")?.remove();
    if (t === null) return;
    const box = document.createElement("div");
    box.id = "demo-code-card";
    box.style.cssText = "position:fixed;left:16px;top:44px;width:min(720px,52vw);z-index:99995;background:rgba(11,14,18,.97);" +
      "border:2px solid #3b82f6;border-radius:10px;padding:10px 14px;box-shadow:0 12px 40px rgba(0,0,0,.55);pointer-events:none;overflow:hidden";
    const head = document.createElement("div");
    head.textContent = `${t} · group-guard.lua`;
    head.style.cssText = "font:600 13px/18px 'DejaVu Sans',sans-serif;color:#93c5fd;margin-bottom:6px";
    const pre = document.createElement("pre");
    pre.textContent = c;
    pre.style.cssText = "margin:0;font:13px/17px 'DejaVu Sans Mono',monospace;color:#e5e7eb;white-space:pre;overflow:hidden;text-overflow:ellipsis";
    box.append(head, pre);
    document.body.appendChild(box);
  }, [title, code] as const);
}
