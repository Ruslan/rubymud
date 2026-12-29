import { appendFileSync, mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";

import { LiveStack } from "./live-stack";

// Room knowledge, a bookmark and its route card in the browser, as a player
// uses them, on the fake five-room loop (Loop Room 1 -E- 2 -E- 3; every room
// name is the fixture's invented one). The player writes a hazard and a
// strategy for Loop Room 3 in the «Knowledge» popup, bookmarks it with the
// cell menu's star, finds it in the bookmark list, reads the hazard warning on
// its route card (the destination counts, like any cell the route enters) and
// goes with «Stop before a hazard cell»: the walk stops on Loop Room 2, the
// pane says what is ahead (also after F5), an agent's MCP note appears on the
// map without a reload, and Continue walks into Loop Room 3. Every step is
// real mouse and key input; the API, MCP and the database are only used to
// assert and to stand in for the agent. (The seed's map also holds a false
// Room 2 -S- Room 5 face for the reconciliation suite, so routes to Room 4
// avoid Room 3; this test stays on the true E-E corridor.)

let stack: LiveStack;
let failed = false;
const SHOTS = process.env.MAP_KNOWLEDGE_SCREENSHOT_DIR ?? "";

test.afterEach(async ({}, testInfo) => { if (testInfo.status !== testInfo.expectedStatus) failed = true; });
test.afterAll(async () => {
  if (!stack) return;
  const target = await stack.cleanup(failed || process.env.KEEP_E2E_ARTIFACTS === "1");
  if (target) console.log(`E2E artifacts: ${target}`);
});

const HAZARD = "Test slugs drip from the southern arch";
const STRATEGY = "Cross the chamber at a run, do not stop under the arch";

test("knowledge, a bookmark and its route card: the walk stops before the hazard and continues through it", async ({ page }) => {
  stack = await LiveStack.start();
  const session = stack.seed.session_id;
  const room3 = seedRoom("3");
  const room5 = seedRoom("5");
  const zone = room3.zone;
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
  await page.goto(`${stack.baseURL}/?session_id=${session}`);
  const headers = await connectAndAnchor(page);
  const canvas = page.locator(".map-pane__canvas");
  const menu = page.locator(".map-cell-menu");

  // 1. «Knowledge…» on Loop Room 3: the notes tab, a hazard and a strategy,
  // saved with the button; the popup stays open after the save.
  await canvas.click({ position: await cellPoint(page, room3) });
  await expect(menu).toBeVisible();
  await menu.getByRole("button", { name: "Knowledge…" }).click();
  const dialog = page.getByRole("dialog", { name: "Knowledge" });
  await expect(dialog).toContainText("Loop Room 3");
  await expect(dialog.getByRole("tab", { name: "Notes" })).toHaveAttribute("aria-selected", "true");
  const hazard = dialog.locator('.map-knowledge-notes [name="hazard"]');
  await expect(hazard).toBeEnabled();
  await hazard.fill(HAZARD);
  await dialog.locator('.map-knowledge-notes [name="strategy"]').fill(STRATEGY);
  // Esc with unsaved text asks first instead of losing it.
  await page.keyboard.press("Escape");
  await expect(dialog.getByText("The notes have unsaved changes.")).toBeVisible();
  await dialog.getByRole("button", { name: "Keep editing" }).click();
  await dialog.getByRole("button", { name: "Save", exact: true }).click();
  await expect(dialog.getByText("Saved.")).toBeVisible();
  await expect(dialog).toBeVisible();
  await saveShot(page, "knowledge-notes.png");
  expect(stack.query(`SELECT zone, x, y, l, hazard, strategy FROM room_annotations WHERE map_set_id=${stack.seed.map_set_id}`))
    .toEqual([{ zone, x: room3.x, y: room3.y, l: room3.l, hazard: HAZARD, strategy: STRATEGY }]);
  await dialog.locator(".map-knowledge-notes").getByRole("button", { name: "Close" }).click();
  await expect(dialog).toBeHidden();
  await expect.poll(async () => (await mapProbe(page)).knowledge ?? []).toContain(`${zone}:${room3.x},${room3.y},${room3.l}:hazard`);
  // The hover tip says it briefly.
  const p3 = await cellPoint(page, room3);
  await canvas.hover({ position: p3 });
  await expect(page.locator(".map-pane__tip .map-tip__hazard")).toHaveText(`⚠ Hazard: ${HAZARD}`);
  await expect(page.locator(".map-pane__tip .map-tip__strategy")).toContainText("Strategy: Cross the chamber");

  // 2. The star in Loop Room 3's cell menu makes it a bookmark under the room's name.
  await canvas.click({ position: p3 });
  await expect(menu).toBeVisible();
  await menu.getByRole("button", { name: "☆ Add bookmark" }).click();
  await expect(page.locator(".map-pane__status")).toContainText('Bookmark added: "Loop Room 3"');
  expect(stack.query(`SELECT x, y, favorite, favorite_label FROM room_annotations WHERE map_set_id=${stack.seed.map_set_id} AND favorite=1`))
    .toEqual([{ x: room3.x, y: room3.y, favorite: 1, favorite_label: "" }]);
  await expect.poll(async () => (await mapProbe(page)).knowledge ?? []).toContain(`${zone}:${room3.x},${room3.y},${room3.l}:bookmark`);

  // 3. The bookmark list: search, pick. The pick shows the room and its route
  // card, and sends nothing to the game.
  const movesBefore = traceRows().length;
  await page.locator(".map-pane__bookmarks").click();
  const list = page.getByRole("dialog", { name: "Bookmarks" });
  await expect(list.locator(".map-bookmarks__item")).toHaveCount(1);
  await list.getByRole("searchbox").fill("nothing like it");
  await expect(list).toContainText('No bookmark matches "nothing like it".');
  await list.getByRole("searchbox").fill("room 3");
  await expect(list.locator(".map-bookmarks__item")).toHaveText([`Loop Room 3${zone} · floor 0 · ⚠ hazard`]);
  await saveShot(page, "bookmark-list.png");
  await list.locator(".map-bookmarks__item").click();
  const card = page.locator(".map-route-card");
  await expect(card).toContainText('Route to "Loop Room 3"');
  await expect(card).toContainText("2 steps");
  const warning = card.locator(".map-route-card__warning--hazard");
  await expect(warning).toContainText("Step 2");
  await expect(warning).toContainText(`Loop Room 3 · ${zone}`);
  await expect(warning).toContainText(`⚠ ${HAZARD}`);
  await expect(warning).toContainText(`Strategy: ${STRATEGY}`);
  const stopBox = card.getByRole("checkbox", { name: "Stop before a hazard cell" });
  await expect(stopBox).toBeChecked();
  await saveShot(page, "route-card.png");
  expect(traceRows().length).toBe(movesBefore);

  // 4. «Go»: the walk steps into Loop Room 2 and stops before Loop Room 3.
  await card.getByRole("button", { name: "Go", exact: true }).click();
  await expect(card).toBeHidden();
  const ahead = page.locator(".map-pane__walk-ahead");
  await expect(ahead).toBeVisible();
  await expect(ahead).toContainText("Paused before a hazard — step 2 of 2");
  await expect(ahead).toContainText(`⚠ ${HAZARD}`);
  await expect(ahead).toContainText(`Strategy: ${STRATEGY}`);
  await expect.poll(() => liveRoom(page, headers)).toBe("Loop Room 2");
  expect(movesSince(movesBefore)).toEqual(["1->2"]);
  // The status line follows the walk: one hop done of two, paused before
  // the hazard that step 2 would enter.
  await expect(page.locator(".map-pane__status-text")).toHaveText('Route to "Loop Room 3": 1/2, paused before a hazard (step 2)');
  await saveShot(page, "walk-paused-before-hazard.png");

  // 5. F5: the same pause, the same notice, the same marks.
  await page.reload();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  await expect(ahead).toBeVisible();
  await expect(ahead).toContainText(`⚠ ${HAZARD}`);
  await expect.poll(async () => (await mapProbe(page)).knowledge ?? []).toEqual(expect.arrayContaining([
    `${zone}:${room3.x},${room3.y},${room3.l}:hazard`, `${zone}:${room3.x},${room3.y},${room3.l}:bookmark`,
  ]));

  // 6. The agent writes a note for Loop Room 5 through MCP: the open pane marks
  // it without a reload.
  await mcpTool("mud_room_annotate", { session_id: session, zone, x: room5.x, y: room5.y, l: room5.l, note: "A test lantern hangs here", author: "e2e agent" });
  await expect.poll(async () => (await mapProbe(page)).knowledge ?? []).toContain(`${zone}:${room5.x},${room5.y},${room5.l}:info`);

  // 6b. The agent rewrites Loop Room 3's strategy, long, while the walk waits:
  // the pause follows it with the agent as the author, and on a short window
  // the text scrolls inside the box while Continue and Stop stay in view.
  const longStrategy = Array.from({ length: 40 }, (_, i) => `Test step ${i + 1}: keep to the left wall and count the arches.`).join(" ");
  await mcpTool("mud_room_annotate", { session_id: session, zone, x: room3.x, y: room3.y, l: room3.l, strategy: longStrategy, author: "e2e agent" });
  await expect(ahead).toContainText("Strategy (e2e agent): Test step 1:");
  await page.setViewportSize({ width: 1000, height: 420 });
  const aheadText = ahead.locator(".map-pane__walk-ahead-text");
  await expect.poll(() => aheadText.evaluate((el) => el.scrollHeight > el.clientHeight + 4)).toBe(true);
  const stage = await page.locator(".map-pane__stage").boundingBox();
  for (const name of ["Continue", "Stop"]) {
    const box = await ahead.getByRole("button", { name, exact: true }).boundingBox();
    expect(box && stage, `${name} has a box`).toBeTruthy();
    expect(box!.y).toBeGreaterThanOrEqual(stage!.y);
    expect(box!.y + box!.height).toBeLessThanOrEqual(Math.min(stage!.y + stage!.height, 420) + 0.5);
  }
  // The toolbar's walk counter keeps its "N/M" whole on the narrow bar.
  const counter = page.locator(".map-pane__walk-progress");
  const count = counter.locator(".map-pane__walk-progress-count");
  await expect(count).toHaveText("1/2");
  const counterBox = await counter.boundingBox();
  const countBox = await count.boundingBox();
  expect(counterBox && countBox, "the counter has a box").toBeTruthy();
  expect(countBox!.x).toBeGreaterThanOrEqual(counterBox!.x - 0.5);
  expect(countBox!.x + countBox!.width).toBeLessThanOrEqual(Math.min(counterBox!.x + counterBox!.width, 1000) + 0.5);
  await saveShot(page, "walk-paused-long-strategy-short-window.png");
  await page.setViewportSize({ width: 1440, height: 1000 });

  // 7. Continue walks into Loop Room 3.
  const resume = ahead.getByRole("button", { name: "Continue" });
  await expect(resume).toBeEnabled();
  await resume.click();
  await expect.poll(() => liveRoom(page, headers)).toBe("Loop Room 3");
  expect(movesSince(movesBefore)).toEqual(["1->2", "2->3"]);
  await expect(ahead).toBeHidden();

  // 8. The agent writes a two-line hazard for Loop Room 5: the «Knowledge»
  // popup shows both lines without a hand resize.
  await mcpTool("mud_room_annotate", { session_id: session, zone, x: room5.x, y: room5.y, l: room5.l, hazard: "Test line one\nTest line two", author: "e2e agent" });
  await expect.poll(async () => (await mapProbe(page)).knowledge ?? []).toContain(`${zone}:${room5.x},${room5.y},${room5.l}:hazard`);
  await canvas.click({ position: await cellPoint(page, room5) });
  await expect(menu).toBeVisible();
  await menu.getByRole("button", { name: "Knowledge…" }).click();
  const hazardField = page.locator('.map-knowledge-notes [name="hazard"]');
  await expect(hazardField).toHaveValue("Test line one\nTest line two");
  await expect.poll(() => hazardField.evaluate((el) => (el as HTMLTextAreaElement).rows)).toBe(2);
  expect(await hazardField.evaluate((el) => el.scrollHeight <= el.clientHeight + 1)).toBe(true);
  await saveShot(page, "knowledge-two-line-hazard.png");
});

// A seeded room's cell. The seeder writes Go field names (Zone, X, Y, L).
function seedRoom(tag: string): { zone: string; x: number; y: number; l: number } {
  const r = stack.seed.rooms[tag] as unknown as Record<string, unknown>;
  return {
    zone: String(r.Zone ?? r.zone), x: Number(r.X ?? r.x), y: Number(r.Y ?? r.y), l: Number(r.L ?? r.l),
  };
}

type MapProbe = { view?: { s: number; ox: number; oy: number }; cell?: number; knowledge?: string[] };

async function mapProbe(page: Page): Promise<MapProbe> {
  return await page.evaluate(() => JSON.parse(JSON.stringify((window as Window & { __rubymudMapProbe?: object }).__rubymudMapProbe ?? {})) as MapProbe);
}

// Canvas-relative position of a cell (canvas x = ox + y × step, y = oy + x × step).
async function cellPoint(page: Page, cell: { x: number; y: number }): Promise<{ x: number; y: number }> {
  await expect.poll(async () => !!(await mapProbe(page)).view).toBe(true);
  const probe = await mapProbe(page);
  const step = probe.cell! * probe.view!.s;
  return { x: probe.view!.ox + cell.y * step, y: probe.view!.oy + cell.x * step };
}

async function connectAndAnchor(page: Page): Promise<Record<string, string>> {
  const session = stack.seed.session_id;
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
  await page.locator("#connection-status").click();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const headers = { "X-Session-Token": token };
  await expect.poll(() => liveRoom(page, headers)).toBe("Loop Room 1");
  const anchor = await page.request.post(`${stack.baseURL}/api/sessions/${session}/map-anchor`, { data: stack.seed.rooms["1"], headers });
  expect((await anchor.json()).exact).toBe(true);
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  return headers;
}

async function liveRoom(page: Page, headers: Record<string, string>): Promise<string> {
  const body = await (await page.request.get(`${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-live-room`, { headers })).json();
  return body.seen ? body.hint : "";
}

function traceRows(): { command: string; from: number; to: number; moved: boolean }[] {
  const raw = readFileSync(stack.tracePath, "utf8").trim();
  return raw ? raw.split("\n").map((line) => JSON.parse(line)) : [];
}

// The moves the fake MUD made since row `from` ("1->2"): scans and looks are not moves.
function movesSince(from: number): string[] {
  return traceRows().slice(from).filter((row) => row.moved).map((row) => `${row.from}->${row.to}`);
}

async function mcpTool(name: string, args: Record<string, unknown>): Promise<string> {
  const response = await fetch(`${stack.baseURL}/mcp`, {
    method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ jsonrpc: "2.0", method: "tools/call", id: 1, params: { name, arguments: args } }),
  });
  expect(response.ok).toBeTruthy();
  const body = await response.json() as { result?: { isError?: boolean; content?: Array<{ text?: string }> }; error?: unknown };
  expect(body.error).toBeUndefined();
  expect(body.result?.isError).not.toBe(true);
  return body.result?.content?.[0]?.text ?? "";
}

async function saveShot(page: Page, name: string): Promise<void> {
  await page.locator(".map-pane").screenshot({ path: join(stack.artifactsDir, name) });
  if (SHOTS) {
    mkdirSync(SHOTS, { recursive: true });
    await page.locator(".map-pane").screenshot({ path: join(SHOTS, name) });
  }
}
