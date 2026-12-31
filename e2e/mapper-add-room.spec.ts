import { appendFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";

import { LiveStack, type LiveStackOptions } from "./live-stack";

// «Add room…» in the browser, as a player uses it. Every step is real mouse
// and key input; the API and the database are only used to assert.
//
// 1. Five-room loop: from Loop Room 1 the player adds a room three cells west
//    (a passage of two corridor cells), sees the preview while choosing, gets
//    the dashed placeholder and the corridor drawn here and in a second tab,
//    reads the placeholder's tip, and takes the whole write back with one undo.
// 2. Door corridor: the player knows the room behind the oak door is east and
//    adds it by hand, goes there, and fills the placeholder from the live text
//    with «I'm here» and «Update room from live data» from its cell menu — the
//    flow for a cell reached by a special command or a trigger.
// Room names are the fixtures' invented ones; "Fern Alcove" is invented here.

const stacks: LiveStack[] = [];
const SHOTS = process.env.ADD_ROOM_SCREENSHOT_DIR ?? "";

async function saveShot(page: Page, name: string): Promise<void> {
  if (SHOTS) await page.screenshot({ path: join(SHOTS, name) });
}
let failed = false;

test.afterEach(async ({}, testInfo) => { if (testInfo.status !== testInfo.expectedStatus) failed = true; });
test.afterAll(async () => {
  for (const stack of stacks) {
    const target = await stack.cleanup(failed || process.env.KEEP_E2E_ARTIFACTS === "1");
    if (target) console.log(`E2E artifacts: ${target}`);
  }
});

type MapProbe = { view?: { s: number; ox: number; oy: number }; cell?: number; placeholders?: string[]; previews?: string[] };
type Cell = { zone: string; x: number; y: number; l: number };

async function start(page: Page, options: LiveStackOptions = {}): Promise<LiveStack> {
  const stack = await LiveStack.start(options);
  stacks.push(stack);
  const consolePath = join(stack.artifactsDir, "browser.log");
  page.on("console", (message) => appendFileSync(consolePath, `[console:${message.type()}] ${message.text()}\n`));
  page.on("pageerror", (error) => appendFileSync(consolePath, `[pageerror] ${error.stack ?? error.message}\n`));
  await page.context().addInitScript(() => {
    localStorage.setItem("pane-layout", JSON.stringify({
      columns: [{ id: "col-e2e", panes: [{ id: "pane-main", buffer: "main" }, { id: "pane-map", buffer: "~map" }], rowSizes: [40, 60] }],
      colSizes: [100],
    }));
    (window as Window & { __rubymudMapProbe?: object }).__rubymudMapProbe = {};
  });
  return stack;
}

function seedRoom(stack: LiveStack, tag: string): Cell {
  const r = stack.seed.rooms[tag] as unknown as Record<string, unknown>;
  return { zone: String(r.Zone ?? r.zone), x: Number(r.X ?? r.x), y: Number(r.Y ?? r.y), l: Number(r.L ?? r.l) };
}

async function mapProbe(page: Page): Promise<MapProbe> {
  return await page.evaluate(() => JSON.parse(JSON.stringify((window as Window & { __rubymudMapProbe?: object }).__rubymudMapProbe ?? {})) as MapProbe);
}

// Canvas-relative position of a cell (canvas x = ox + y × step, y = oy + x × step),
// once the view has stopped moving (it pans after the player when they move).
async function cellPoint(page: Page, cell: { x: number; y: number }): Promise<{ x: number; y: number }> {
  let last = "";
  await expect.poll(async () => {
    const view = JSON.stringify((await mapProbe(page)).view ?? null);
    await page.waitForTimeout(150);
    const settled = view !== "null" && view === JSON.stringify((await mapProbe(page)).view ?? null) && view === last;
    last = view;
    return settled;
  }).toBe(true);
  const probe = await mapProbe(page);
  const step = probe.cell! * probe.view!.s;
  return { x: probe.view!.ox + cell.y * step, y: probe.view!.oy + cell.x * step };
}

async function liveRoom(page: Page, stack: LiveStack, headers: Record<string, string>): Promise<string> {
  const body = await (await page.request.get(`${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-live-room`, { headers })).json();
  return body.seen ? body.hint : "";
}

async function connectAndAnchor(page: Page, stack: LiveStack, hint: string): Promise<Record<string, string>> {
  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
  await page.locator("#connection-status").click();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const headers = { "X-Session-Token": token };
  await expect.poll(() => liveRoom(page, stack, headers)).toBe(hint);
  const anchor = await page.request.post(`${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-anchor`, { data: stack.seed.rooms["1"], headers });
  expect((await anchor.json()).exact).toBe(true);
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  return headers;
}

async function sendCommand(page: Page, command: string): Promise<void> {
  await page.locator("#input").fill(command);
  await page.locator("#input").press("Enter");
}

async function openCellMenu(page: Page, cell: { x: number; y: number }) {
  await page.locator(".map-pane__canvas").click({ position: await cellPoint(page, cell) });
  const menu = page.locator(".map-cell-menu");
  await expect(menu).toBeVisible();
  return menu;
}

test("adds a room at the end of a long passage, draws it in every tab and takes it back with one undo", async ({ page, context }) => {
  const stack = await start(page);
  const room1 = seedRoom(stack, "1");
  const zone = room1.zone;
  const set = stack.seed.map_set_id;
  await connectAndAnchor(page, stack, "Loop Room 1");
  // A second tab on the same session: the write's broadcast redraws it.
  const other = await context.newPage();
  await other.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await expect.poll(async () => !!(await mapProbe(other)).view).toBe(true);

  // A corridor cell has no «Add room…»; a real room has.
  let menu = await openCellMenu(page, room1);
  await menu.getByRole("button", { name: "Add room…" }).click();
  const dialog = page.getByRole("dialog", { name: "Add room" });
  await expect(dialog).toContainText("from 'Loop Room 1' (0,0,0)");
  const direction = dialog.getByLabel("Direction", { exact: true });
  await expect(direction).toBeFocused();
  // East is Loop Room 2: offered disabled, with the reason.
  await expect(direction.locator('option[value="E"]')).toHaveAttribute("disabled", "");
  await expect(direction.locator('option[value="E"]')).toContainText("already holds a room");
  await direction.selectOption("W");
  const length = dialog.getByLabel("Passage length, cells");
  await length.fill("3");
  const preview = dialog.locator(".map-add-room__preview");
  await expect(preview).toHaveText("The room will be placed at (0,-3,0); a corridor of 2 cells between; 'Loop Room 1' does not print a W exit: the passage will be a hidden exit and the room's exits stay as the game prints them");
  await expect.poll(async () => (await mapProbe(page)).previews).toEqual(["0,-1,0:pipe", "0,-2,0:pipe", "0,-3,0:room"]);
  await saveShot(page, "add-room-preview.png");
  // Up can only be one cell long.
  await direction.selectOption("U");
  await expect(length).toBeDisabled();
  await expect(length).toHaveValue("1");
  await direction.selectOption("W");
  await length.fill("3");
  await dialog.getByLabel("Room name (optional)").fill("Fern Alcove");
  await expect(dialog.getByLabel("Traversal command (optional)")).toBeDisabled();
  await page.keyboard.press("Control+Enter");
  await expect(dialog).toBeHidden();
  await expect(page.locator(".map-pane__status")).toContainText("Room added at (0,-3,0) with a corridor of 2 cells; Undo is in the cell menu");

  // Drawn: the dashed placeholder here and in the other tab, no preview left.
  const placeholderKey = `${zone}:0,-3,0`;
  await expect.poll(async () => (await mapProbe(page)).placeholders).toEqual([placeholderKey]);
  await expect.poll(async () => (await mapProbe(page)).previews).toEqual([]);
  await expect.poll(async () => (await mapProbe(other)).placeholders).toEqual([placeholderKey]);
  expect(stack.query(`SELECT x, y, pipe, ch, exits, hint, verification_state, record_source FROM rooms WHERE map_set_id=${set} AND y < 0 ORDER BY y DESC`)).toEqual([
    { x: 0, y: -1, pipe: 1, ch: 12, exits: "EW", hint: "", verification_state: "provisional", record_source: "manual" },
    { x: 0, y: -2, pipe: 1, ch: 12, exits: "EW", hint: "", verification_state: "provisional", record_source: "manual" },
    { x: 0, y: -3, pipe: 0, ch: 4, exits: "E", hint: "Fern Alcove", verification_state: "provisional", record_source: "manual" },
  ]);
  // Loop Room 1 does not print W: its exits stay as the game prints them, the
  // passage west is a hidden exit, and a look there still matches the map.
  expect(stack.query(`SELECT exits FROM rooms WHERE map_set_id=${set} AND x=0 AND y=0`)).toEqual([{ exits: "E" }]);
  expect(stack.query(`SELECT source, passable FROM map_edges WHERE map_set_id=${set} AND from_x=0 AND from_y=0 AND dir='W'`)).toEqual([{ source: "manual", passable: 1 }]);
  await sendCommand(page, "look");
  await page.waitForTimeout(300);
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  await expect(page.locator(".map-pane__confidence")).not.toHaveAttribute("title", /diverged/);
  // The tip says what a placeholder is and how to fill it.
  const canvas = page.locator(".map-pane__canvas");
  await canvas.hover({ position: await cellPoint(page, { x: 0, y: -3 }) });
  await expect(page.locator(".map-pane__tip .map-tip__placeholder")).toContainText("Placeholder — not confirmed yet");
  await saveShot(page, "add-room-placeholder.png");
  // No «Add room…» on a corridor cell.
  menu = await openCellMenu(page, { x: 0, y: -1 });
  await expect(menu.getByRole("button", { name: "Add room…" })).toHaveCount(0);

  // One undo takes back the room, the corridor and the exit.
  await page.keyboard.press("Escape");
  menu = await openCellMenu(page, room1);
  await menu.getByRole("button", { name: "Undo last map change" }).click();
  await expect.poll(async () => (await mapProbe(page)).placeholders).toEqual([]);
  await expect.poll(async () => (await mapProbe(other)).placeholders).toEqual([]);
  expect(stack.query(`SELECT count(*) AS n FROM rooms WHERE map_set_id=${set}`)).toEqual([{ n: 5 }]);
  expect(stack.query(`SELECT exits FROM rooms WHERE map_set_id=${set} AND x=0 AND y=0`)).toEqual([{ exits: "E" }]);
  await other.close();
});

test("a room added by hand behind a door is filled from the live text with «I'm here» and «Update room from live data»", async ({ page }) => {
  const stack = await start(page, { doorCorridor: true, roomBoundary: true });
  const court = seedRoom(stack, "1");
  const set = stack.seed.map_set_id;
  await connectAndAnchor(page, stack, "Lantern Court");

  let menu = await openCellMenu(page, court);
  await menu.getByRole("button", { name: "Add room…" }).click();
  const dialog = page.getByRole("dialog", { name: "Add room" });
  const direction = dialog.getByLabel("Direction", { exact: true });
  await expect(direction).toBeFocused();
  await direction.selectOption("E");
  await expect(dialog.locator(".map-add-room__preview")).toHaveText("The room will be placed at (0,1,0), in the neighbouring cell; the passage follows the E exit 'Lantern Court' prints");
  await dialog.getByRole("button", { name: "Add", exact: true }).click();
  await expect(dialog).toBeHidden();
  const key = `${court.zone}:0,1,0`;
  await expect.poll(async () => (await mapProbe(page)).placeholders).toEqual([key]);

  // The player gets there their own way (here: opens the door and steps in).
  await sendCommand(page, "откр две восток");
  await sendCommand(page, "E");
  const headers = { "X-Session-Token": await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "") };
  await expect.poll(() => liveRoom(page, stack, headers)).toBe("Archive Vestibule");

  // «I'm here» is offered on the placeholder and anchors on it exactly.
  menu = await openCellMenu(page, { x: 0, y: 1 });
  await menu.getByRole("button", { name: "I'm here" }).click();
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  // «Update room from live data» fills and confirms it.
  menu = await openCellMenu(page, { x: 0, y: 1 });
  await expect(menu.locator(".map-cell-menu__preview")).toContainText("Archive Vestibule");
  await menu.getByRole("button", { name: "Update room from live data" }).click();
  await expect.poll(() => stack.query(`SELECT hint, verification_state, "desc" <> '' AS described FROM rooms WHERE map_set_id=${set} AND x=0 AND y=1`))
    .toEqual([{ hint: "Archive Vestibule", verification_state: "verified", described: 1 }]);
  await expect.poll(async () => (await mapProbe(page)).placeholders).toEqual([]);
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
});
