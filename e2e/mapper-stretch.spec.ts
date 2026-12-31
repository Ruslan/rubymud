import { appendFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";

import { LiveStack } from "./live-stack";

// «Stretch passage…» and «Shift…» in the browser, as a player uses them. Every
// step is real mouse and key input; the API and the database only assert.
//
// The five-room loop: Loop Room 1 (0,0) — east — 2 (0,1) — east — 3 (0,2) —
// south — 4 (1,2) — west — 5 (1,1), whose north leads back to 2 on the grid.
// 1. The passage east of Loop Room 1 is longer in the game: «Stretch
//    passage…» from its cell menu pushes rooms 2–5 two cells east (the preview
//    is on the canvas while choosing), a corridor fills the gap, a second tab
//    redraws, and the player walks east across the corridor in one step, green.
// 2. With the player standing in Loop Room 4, rooms 4 and 5 are selected and
//    «Shift…» moves them two cells south: both passages north get corridors,
//    the player's marker moves with the room, and the step north crosses the
//    corridor in one step.
// 3. Two undos take both writes back, and the marker follows.
// 4. The passage east of Loop Room 2 is part of the loop: the dialog proposes
//    the whole zone beyond the line (rooms 3 and 4), Apply becomes «Push the
//    zone beyond the line», and an undo takes it back.

const stacks: LiveStack[] = [];
const SHOTS = process.env.STRETCH_SCREENSHOT_DIR ?? "";
let failed = false;

async function saveShot(page: Page, name: string): Promise<void> {
  if (SHOTS) await page.screenshot({ path: join(SHOTS, name) });
}

test.afterEach(async ({}, testInfo) => { if (testInfo.status !== testInfo.expectedStatus) failed = true; });
test.afterAll(async () => {
  for (const stack of stacks) {
    const target = await stack.cleanup(failed || process.env.KEEP_E2E_ARTIFACTS === "1");
    if (target) console.log(`E2E artifacts: ${target}`);
  }
});

type MapProbe = { view?: { s: number; ox: number; oy: number }; cell?: number; marker?: string | null; shifts?: string[] };

async function start(page: Page): Promise<LiveStack> {
  const stack = await LiveStack.start();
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

async function mapProbe(page: Page): Promise<MapProbe> {
  return await page.evaluate(() => JSON.parse(JSON.stringify((window as Window & { __rubymudMapProbe?: object }).__rubymudMapProbe ?? {})) as MapProbe);
}

// Canvas-relative position of a cell once the view has stopped moving.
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

async function hoverName(page: Page, cell: { x: number; y: number }): Promise<string> {
  await page.locator(".map-pane__canvas").hover({ position: await cellPoint(page, cell) });
  return (await page.locator(".map-pane__tip").textContent()) ?? "";
}

test("stretches a passage from the cell menu and shifts a selection, walks both corridors green and undoes both", async ({ page, context }) => {
  const stack = await start(page);
  const set = stack.seed.map_set_id;
  const rooms = () => stack.query(`SELECT hint, x, y FROM rooms WHERE map_set_id=${set} AND pipe=0 ORDER BY hint`);
  const pipes = () => stack.query(`SELECT x, y, ch, exits FROM rooms WHERE map_set_id=${set} AND pipe=1 ORDER BY x, y`);

  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await page.locator("#connection-status").click();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  const headers = { "X-Session-Token": await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "") };
  await expect.poll(() => liveRoom(page, stack, headers)).toBe("Loop Room 1");
  expect((await (await page.request.post(`${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-anchor`, { data: stack.seed.rooms["1"], headers })).json()).exact).toBe(true);
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  const other = await context.newPage();
  await other.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await expect.poll(async () => !!(await mapProbe(other)).view).toBe(true);

  // 1. «Stretch passage…» from Loop Room 1: its only passage is east.
  let menu = await openCellMenu(page, { x: 0, y: 0 });
  await menu.getByRole("button", { name: "Stretch passage…" }).click();
  let dialog = page.getByRole("dialog", { name: "Stretch passage" });
  await expect(dialog).toContainText("from 'Loop Room 1' (0,0,0)");
  await expect(dialog.getByLabel("Passage", { exact: true })).toBeDisabled();
  const k = dialog.getByLabel("By how many cells");
  await expect(k).toBeFocused();
  await expect(dialog.locator(".map-shift__summary")).toHaveText("Shift: 4 rooms by 1 cell east; stretched: 1 passage, new corridor: 1 cell");
  await k.fill("2");
  await expect(dialog.locator(".map-shift__summary")).toHaveText("Shift: 4 rooms by 2 cells east; stretched: 1 passage, new corridor: 2 cells");
  await expect.poll(async () => (await mapProbe(page)).shifts).toEqual(["0,1,0:pipe", "0,2,0:pipe", "0,3,0:room", "0,4,0:room", "1,3,0:room", "1,4,0:room"]);
  await saveShot(page, "stretch-preview.png");
  await dialog.getByRole("button", { name: "Apply" }).click();
  await expect(dialog).toBeHidden();
  await expect(page.locator(".map-pane__status")).toContainText("Shifted 4 rooms by 2 cells east; new corridor: 2 cells; Undo is in the cell menu");
  await expect.poll(async () => (await mapProbe(page)).shifts).toEqual([]);
  expect(rooms()).toEqual([
    { hint: "Loop Room 1", x: 0, y: 0 }, { hint: "Loop Room 2", x: 0, y: 3 }, { hint: "Loop Room 3", x: 0, y: 4 },
    { hint: "Loop Room 4", x: 1, y: 4 }, { hint: "Loop Room 5", x: 1, y: 3 },
  ]);
  expect(pipes()).toEqual([{ x: 0, y: 1, ch: 12, exits: "EW" }, { x: 0, y: 2, ch: 12, exits: "EW" }]);
  // The other tab redrew from the broadcast.
  await expect.poll(() => hoverName(other, { x: 0, y: 3 })).toContain("Loop Room 2");

  // One step east crosses the corridor; the marker lands on Loop Room 2, green.
  await sendCommand(page, "E");
  await expect.poll(() => liveRoom(page, stack, headers)).toBe("Loop Room 2");
  await expect.poll(async () => (await mapProbe(page)).marker).toBe("0,3,0");
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  await sendCommand(page, "E");
  await expect.poll(() => liveRoom(page, stack, headers)).toBe("Loop Room 3");
  await sendCommand(page, "S");
  await expect.poll(() => liveRoom(page, stack, headers)).toBe("Loop Room 4");
  await expect.poll(async () => (await mapProbe(page)).marker).toBe("1,4,0");

  // 2. Select Loop Rooms 4 and 5 and shift them two cells south.
  await page.getByRole("button", { name: "Zone manager" }).click();
  await page.getByRole("button", { name: "Select rooms" }).click();
  await page.locator(".map-pane__canvas").click({ position: await cellPoint(page, { x: 1, y: 4 }) });
  await page.locator(".map-pane__canvas").click({ position: await cellPoint(page, { x: 1, y: 3 }) });
  await page.getByRole("button", { name: "Zone manager" }).click();
  await page.getByRole("button", { name: "Shift…" }).click();
  dialog = page.getByRole("dialog", { name: "Shift rooms" });
  await expect(dialog).toContainText("2 rooms of zone");
  const direction = dialog.getByLabel("Direction", { exact: true });
  await expect(direction).toBeFocused();
  // North is refused: the passages north would be squeezed. The refusal names the cells.
  await expect(dialog.locator(".map-shift__summary")).toContainText("Blocked:");
  await expect(dialog.getByRole("button", { name: "Apply" })).toBeDisabled();
  await expect.poll(async () => ((await mapProbe(page)).shifts ?? []).some((s) => s.endsWith(":refused"))).toBe(true);
  await saveShot(page, "shift-refused.png");
  await direction.selectOption("S");
  await dialog.getByLabel("By how many cells").fill("2");
  await expect(dialog.locator(".map-shift__summary")).toHaveText("Shift: 2 rooms by 2 cells south; stretched: 2 passages, new corridor: 4 cells");
  await expect.poll(async () => (await mapProbe(page)).shifts).toEqual(["1,3,0:pipe", "1,4,0:pipe", "2,3,0:pipe", "2,4,0:pipe", "3,3,0:room", "3,4,0:room"]);
  await page.keyboard.press("Control+Enter");
  await expect(dialog).toBeHidden();
  await expect(page.locator(".map-pane__status")).toContainText("Shifted 2 rooms by 2 cells south; new corridor: 4 cells");
  expect(rooms()).toEqual([
    { hint: "Loop Room 1", x: 0, y: 0 }, { hint: "Loop Room 2", x: 0, y: 3 }, { hint: "Loop Room 3", x: 0, y: 4 },
    { hint: "Loop Room 4", x: 3, y: 4 }, { hint: "Loop Room 5", x: 3, y: 3 },
  ]);
  expect(pipes().filter((p) => p.ch === 3)).toEqual([
    { x: 1, y: 3, ch: 3, exits: "NS" }, { x: 1, y: 4, ch: 3, exits: "NS" }, { x: 2, y: 3, ch: 3, exits: "NS" }, { x: 2, y: 4, ch: 3, exits: "NS" },
  ]);
  // The player stood in Loop Room 4: the marker moved with it and stays green.
  await expect.poll(async () => (await mapProbe(page)).marker).toBe("3,4,0");
  await saveShot(page, "shift-applied.png");
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  await expect.poll(() => hoverName(other, { x: 3, y: 4 })).toContain("Loop Room 4");
  await sendCommand(page, "N");
  await expect.poll(() => liveRoom(page, stack, headers)).toBe("Loop Room 3");
  await expect.poll(async () => (await mapProbe(page)).marker).toBe("0,4,0");
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);

  // 3. Each undo takes one whole write back; the marker follows Loop Room 3.
  menu = await openCellMenu(page, { x: 0, y: 4 });
  await menu.getByRole("button", { name: "Undo last map change" }).click();
  await expect.poll(rooms).toContainEqual({ hint: "Loop Room 4", x: 1, y: 4 });
  expect(pipes()).toHaveLength(2);
  menu = await openCellMenu(page, { x: 0, y: 4 });
  await menu.getByRole("button", { name: "Undo last map change" }).click();
  await expect.poll(rooms).toEqual([
    { hint: "Loop Room 1", x: 0, y: 0 }, { hint: "Loop Room 2", x: 0, y: 1 }, { hint: "Loop Room 3", x: 0, y: 2 },
    { hint: "Loop Room 4", x: 1, y: 2 }, { hint: "Loop Room 5", x: 1, y: 1 },
  ]);
  expect(pipes()).toEqual([]);
  await expect.poll(async () => (await mapProbe(page)).marker).toBe("0,2,0");
  await expect.poll(() => hoverName(other, { x: 0, y: 1 })).toContain("Loop Room 2");

  // 4. The passage east of Loop Room 2 is part of the loop (3 — 4 — 5 lead back
  // to 2): the dialog says so and offers the whole zone beyond the line —
  // Loop Rooms 3 and 4 — with both passages across it stretched, under an
  // explicit button.
  menu = await openCellMenu(page, { x: 0, y: 1 });
  await menu.getByRole("button", { name: "Stretch passage…" }).click();
  dialog = page.getByRole("dialog", { name: "Stretch passage" });
  await dialog.getByLabel("Passage", { exact: true }).selectOption("E");
  const loop = dialog.locator(".map-shift__loop");
  await expect(loop).toHaveText("This passage is part of a loop, so there is no far side of its own: the WHOLE zone beyond the line will be pushed — 2 rooms (level 0: 2 rooms), 2 passages stretched.");
  await expect(dialog.locator(".map-shift__summary")).toHaveText("Shift: 2 rooms by 1 cell east; stretched: 2 passages, new corridor: 2 cells");
  await expect.poll(async () => (await mapProbe(page)).shifts).toEqual(["0,2,0:pipe", "0,3,0:room", "1,2,0:pipe", "1,3,0:room"]);
  await expect(dialog.getByRole("button", { name: "Apply", exact: true })).toHaveCount(0);
  await saveShot(page, "stretch-loop-fallback.png");
  await dialog.getByRole("button", { name: "Push the zone beyond the line" }).click();
  await expect(dialog).toBeHidden();
  expect(rooms()).toEqual([
    { hint: "Loop Room 1", x: 0, y: 0 }, { hint: "Loop Room 2", x: 0, y: 1 }, { hint: "Loop Room 3", x: 0, y: 3 },
    { hint: "Loop Room 4", x: 1, y: 3 }, { hint: "Loop Room 5", x: 1, y: 1 },
  ]);
  expect(pipes()).toEqual([{ x: 0, y: 2, ch: 12, exits: "EW" }, { x: 1, y: 2, ch: 12, exits: "EW" }]);
  // The player stood in Loop Room 3: the marker went with it.
  await expect.poll(async () => (await mapProbe(page)).marker).toBe("0,3,0");
  menu = await openCellMenu(page, { x: 0, y: 3 });
  await menu.getByRole("button", { name: "Undo last map change" }).click();
  await expect.poll(rooms).toContainEqual({ hint: "Loop Room 3", x: 0, y: 2 });
  expect(pipes()).toEqual([]);
  await expect.poll(async () => (await mapProbe(page)).marker).toBe("0,2,0");
  await other.close();
});
