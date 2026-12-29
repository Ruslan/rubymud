import { execFileSync } from "node:child_process";
import { appendFileSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";

import { LiveStack, type LiveStackOptions } from "./live-stack";

let stack: LiveStack;
const allStacks: LiveStack[] = [];
let failed = false;

test.beforeAll(async () => { stack = await startStack(); });
test.afterEach(async ({}, testInfo) => { if (testInfo.status !== testInfo.expectedStatus) failed = true; });
test.afterAll(async () => {
  const preserve = failed || process.env.KEEP_E2E_ARTIFACTS === "1";
  for (const candidate of allStacks) {
    const target = await candidate.cleanup(preserve);
    if (target) console.log(`E2E artifacts: ${target}`);
  }
});

test("reconciles the live five-room loop and survives restart", async ({ browser, page }) => {
  const consolePath = join(stack.artifactsDir, "browser.log");
  page.on("console", (message) => appendFileSync(consolePath, `[console:${message.type()}] ${message.text()}\n`));
  page.on("pageerror", (error) => appendFileSync(consolePath, `[pageerror] ${error.stack ?? error.message}\n`));
  await installMapLayout(page);
  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  // First launch: this fresh context stores no font size, which must mean the
  // 16px default rather than the 4px minimum.
  await expect(page.locator(".font-size-value")).toHaveText("16px");
  expect(await page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue("--app-font-size").trim())).toBe("16px");
  await connectAnchorAndArm(page);

  const initialRevision = topologyRevision();
  await walkLoop(page);
  expectTraceLoops(1);
  const dialog = page.getByRole("dialog", { name: "Resolve mapper conflict" });
  await expect(dialog).toBeVisible();
  await expect(dialog).toContainText("Observed: Loop Room 1");
  await expect(dialog).toContainText("Expected: Loop Room 2");
  await expect(dialog.locator(".map-reconciliation-diff")).toContainText("The second chamber is lined with blue tiles.");
  await expect(dialog.locator(".map-reconciliation-diff")).toContainText("The first chamber has a brass compass rose.");
  expectFalseFace(initialRevision);

  const target = dialog.getByLabel("Existing target room");
  await target.selectOption({ label: "Loop Room 1 — (0, 0, 0)" });
  await dialog.getByLabel("Display X").fill("1");
  await dialog.getByLabel("Display Y").fill("0");
  await dialog.getByLabel("Display L").fill("0");
  const apply = dialog.getByRole("button", { name: "Apply" });
  await expect(apply).toBeDisabled();
  await dialog.getByRole("button", { name: "Preview" }).click();
  await expect(dialog).toContainText("Preview ready: N");
  await expect(apply).toBeEnabled();
  expectFalseFace(initialRevision);

  await dialog.getByLabel("Display Y").fill("1");
  await expect(apply).toBeDisabled();
  await dialog.getByLabel("Display Y").fill("0");
  await dialog.getByRole("button", { name: "Preview" }).click();
  await expect(apply).toBeEnabled();
  await apply.click();
  await expect(dialog).toBeHidden();
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  await expect(obsButton(page)).toHaveText("STOP OBS");
	await expect.poll(async () => obsButton(page).evaluate((button) => ({ client: button.clientWidth, scroll: button.scrollWidth })))
		.toEqual(expect.objectContaining({ client: expect.any(Number), scroll: expect.any(Number) }));
	const obsBox = await obsButton(page).evaluate((button) => ({ client: button.clientWidth, scroll: button.scrollWidth }));
	expect(obsBox.client).toBeGreaterThanOrEqual(obsBox.scroll);
  expectReconciled(initialRevision + 1);

	const canvas = page.locator(".map-pane__canvas");
	const canvasBox = await canvas.boundingBox();
	expect(canvasBox?.width ?? 0).toBeGreaterThan(500);
	expect(canvasBox?.height ?? 0).toBeGreaterThan(250);
	await canvas.hover({ position: { x: (canvasBox?.width ?? 600) / 2, y: (canvasBox?.height ?? 300) / 2 } });
	for (let i = 0; i < 9; i += 1) await page.mouse.wheel(0, -120);
	await page.locator(".map-pane__bar").hover();
	await page.waitForTimeout(100);
  await page.screenshot({ path: join(stack.artifactsDir, "reconciled-page.png"), fullPage: true });
  await page.locator(".map-pane").screenshot({ path: join(stack.artifactsDir, "reconciled-map.png") });

  await addNPCToRoomOne(page, initialRevision + 1);
	await reuseNPCInRoomTwoAndSynchronizeMCP(page, initialRevision + 1);

  await walkLoop(page);
  expectTraceLoops(2, true);
  await expect(page.getByRole("dialog", { name: "Resolve mapper conflict" })).toHaveCount(0);
  await expectRecordingAtRoomOne(page);

  await page.close();
  await stack.restartMudhost();
  const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
  await context.addInitScript(mapLayoutInit);
  const restarted = await context.newPage();
  await restarted.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await connectAnchorAndArm(restarted);
  expectReconciled(initialRevision + 1);
  await expectNPCInRoomOne(restarted, initialRevision + 1);
  await walkLoop(restarted);
  expectTraceLoops(3, true);
  await expect(restarted.getByRole("dialog", { name: "Resolve mapper conflict" })).toHaveCount(0);
  await expectRecordingAtRoomOne(restarted);
  await context.close();
});

test("handles darkness, then creates one provisional room and a two-way passage", async ({ page }) => {
  stack = await startStack({ autorecord: true, darkRoom: 2, roomBoundary: true });
  await installMapLayout(page);
  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await connectAnchorAndArm(page);

  await expect.poll(() => traceCommandCount("scan", 1)).toBe(1);
  // The scan is UI-only: it must neither pre-create Room 2 nor turn the unknown
  // half-room into a graph node. The live canvas nevertheless paints beyond the
  // ordinary exit stub/player ring on the east side.
  expect(stack.query<{ n: number }>(
    `SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id}`,
  )).toEqual([{ n: 1 }]);
  await expect.poll(() => eastFrontierOpaquePixels(page)).toBeGreaterThan(10);
  await page.locator(".map-pane").screenshot({ path: join(stack.artifactsDir, "autorecord-scan-frontier.png") });

  expect(stack.query<{ n: number }>(
    `SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id}`,
  )).toEqual([{ n: 1 }]);

  // First entry is physically real but unreadable. The live client must stop
  // OBS without reconciliation or a guessed room write, keep the predicted
  // position yellow, and allow a visible reverse step to recover green.
  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const headers = { "X-Session-Token": token };
  await page.locator("#input").fill("E");
  await page.locator("#input").press("Enter");
  await expect.poll(async () => {
    const response = await page.request.get(`${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-recording-state`, { headers });
    const state = await response.json();
    return `${state.mode}:${state.reason_code}`;
  }).toBe("off:mapper.recording.room_obscured");
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: yellow.*room obscured/i);
  await expect(page.getByRole("dialog", { name: "Resolve mapper conflict" })).toHaveCount(0);
  expect(stack.query<{ n: number }>(
    `SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id}`,
  )).toEqual([{ n: 1 }]);

  await sendAndExpectRoom(page, "W", "Loop Room 1");
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  await page.locator("#input").fill("torch");
  await page.locator("#input").press("Enter");
  await expect.poll(() => traceCommandCount("torch")).toBe(1);
  await obsButton(page).click();
  await expect(obsButton(page)).toHaveText("STOP OBS");

  // The player starts describing an inhabitant of Room 1 and leaves the form
  // unsaved while OBS commits the next room. The Knowledge dialog is modal, so
  // the move is typed in a second tab on the same session.
  const knowledge = await openRoomOneKnowledge(page);
  await knowledge.getByRole("button", { name: "Add new" }).click();
  const draft = knowledge.locator(".map-inhabitant-form");
  await draft.getByLabel("Name").fill("Brass Lamplighter");
  const zoneRefetched = page.waitForResponse(async (response) =>
    response.url().includes("/api/rooms?") && (await response.text()).includes("Loop Room 2"));
  const secondTab = await page.context().newPage();
  await secondTab.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await expect(secondTab.locator("#connection-status")).toHaveAttribute("data-state", "connected");

  // The second entry is visible and follows the normal autorecord path. No REST
  // topology write is used.
  await sendAndExpectRoom(secondTab, "E", "Loop Room 2");
  await expect.poll(() => stack.query<{ n: number }>(
    `SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id}`,
  )).toEqual([{ n: 2 }]);
  // rooms_changed made the first tab refetch the zone with the new room; the
  // unsaved form and its text survive that refresh and still save.
  await zoneRefetched;
  await secondTab.close();
  await expect(knowledge).toBeVisible();
  await expect(draft.getByLabel("Name")).toHaveValue("Brass Lamplighter");
  await draft.getByRole("button", { name: "Save" }).click();
  await expect(knowledge.locator(".map-inhabitant-card", { hasText: "Brass Lamplighter" })).toBeVisible();
  expect(stack.query(
    `SELECT m.name,r.tag FROM room_inhabitants ri JOIN map_inhabitants m ON m.id=ri.inhabitant_id JOIN rooms r ON r.map_set_id=ri.map_set_id AND r.zone=ri.zone AND r.x=ri.x AND r.y=ri.y AND r.l=ri.l WHERE ri.map_set_id=${stack.seed.map_set_id}`,
  )).toEqual([{ name: "Brass Lamplighter", tag: 1 }]);
  await knowledge.getByRole("button", { name: "Close" }).click();
  await expect(knowledge).toBeHidden();
  await expectRecordingAtRoomOne(page);
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  await expect.poll(() => traceCommandCount("scan", 2)).toBe(1);
  await expect.poll(() => eastFrontierOpaquePixels(page)).toBeGreaterThan(10);

  expect(stack.query<Record<string, unknown>>(
    `SELECT hint,desc,exits,verification_state,record_source,record_batch_id,record_origin FROM rooms WHERE map_set_id=${stack.seed.map_set_id} AND zone='Five Room Loop' AND x=0 AND y=1 AND l=0`,
  )).toEqual([{
    hint: "Loop Room 2", desc: "The second chamber is lined with blue tiles.", exits: "E W",
    verification_state: "provisional", record_source: "autorecord",
    record_batch_id: expect.stringMatching(/^session-\d+-epoch-\d+-move-\d+$/),
    record_origin: `session:${stack.seed.session_id}`,
  }]);
  expect(stack.query<Record<string, unknown>>(
    `SELECT kind,source,passable,dir,command,to_zone,to_x,to_y,to_l FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND from_zone='Five Room Loop' AND from_x=0 AND from_y=0 AND from_l=0 AND dir='E'`,
  )).toEqual([{
    kind: "corridor", source: "autorecord", passable: 1, dir: "E", command: "E",
    to_zone: "Five Room Loop", to_x: 0, to_y: 1, to_l: 0,
  }]);
  expect(stack.query<Record<string, unknown>>(
    `SELECT kind,source,passable,dir,command,to_zone,to_x,to_y,to_l FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND from_zone='Five Room Loop' AND from_x=0 AND from_y=1 AND from_l=0 AND dir='W'`,
  )).toEqual([{
    kind: "corridor", source: "autorecord", passable: 1, dir: "W", command: "w",
    to_zone: "Five Room Loop", to_x: 0, to_y: 0, to_l: 0,
  }]);

  // The user's live regression: the first recorded step defaults to a two-way
  // passage, so walking back and entering the same observed room again stays
  // green and does not create another room or edge pair.
  await sendAndExpectRoom(page, "W", "Loop Room 1");
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  await sendAndExpectRoom(page, "E", "Loop Room 2");
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  await expect.poll(() => traceCommandCount("scan", 2)).toBe(2);
  await expect.poll(() => eastFrontierOpaquePixels(page)).toBeGreaterThan(10);
  expect(stack.query<{ n: number }>(
    `SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id}`,
  )).toEqual([{ n: 2 }]);
  expect(stack.query<{ n: number }>(
    `SELECT count(*) AS n FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND source='autorecord'`,
  )).toEqual([{ n: 2 }]);

  // Hand-block the recorded corridor face Room 1 → Room 2 in the edge popup. It
  // becomes the player's own wall (a manual corridor row, kept), not a hidden
  // tombstone; reopening and blocking again keep working with explicit marks.
  const eastFace = "from 'Loop Room 1' to 'Loop Room 2' (east)";
  const corridorFace = () => stack.query<Record<string, unknown>>(
    `SELECT kind,source,passable,command,to_x,to_y FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND from_zone='Five Room Loop' AND from_x=0 AND from_y=0 AND from_l=0 AND dir='E'`,
  );
  await toggleEdgeFace(page, -20, eastFace, { checked: true, provenance: "passage recorded on the map as an exact corridor" });
  await expect.poll(corridorFace).toEqual([{ kind: "corridor", source: "manual", passable: 0, command: "E", to_x: 0, to_y: 1 }]);
  await toggleEdgeFace(page, -20, eastFace, { checked: false, provenance: "passage blocked manually (the room text lists it)", noClear: true });
  await expect.poll(corridorFace).toEqual([{ kind: "corridor", source: "manual", passable: 1, command: "E", to_x: 0, to_y: 1 }]);
  await toggleEdgeFace(page, -20, eastFace, { checked: true, provenance: "passage marked manually (not present in the room text)", noClear: true });
  await expect.poll(corridorFace).toEqual([{ kind: "corridor", source: "manual", passable: 0, command: "E", to_x: 0, to_y: 1 }]);
  await expectEdgeFace(page, -20, eastFace, { checked: false, provenance: "passage blocked manually (the room text lists it)" });
});

test("confirms a crate-revealed mutable down exit and keeps OBS recording", async ({ page }) => {
  stack = await startStack({ dynamicCrate: true, roomBoundary: true });
  await installMapLayout(page);
  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await connectAnchorAndArm(page, "За штабелем ящиков");

  await page.locator("#input").fill("двигать ящик");
  await page.locator("#input").press("Enter");
  await expect.poll(() => traceCommandCount("двигать ящик", 1)).toBe(1);
  await page.locator("#input").fill("scan");
  await page.locator("#input").press("Enter");
  await expect.poll(() => traceCommandCount("scan", 1)).toBeGreaterThanOrEqual(1);
  await expect.poll(() => downFrontierGreenPixels(page)).toBeGreaterThan(5);

  await sendAndExpectRoom(page, "N", "Щель за штабелем");
  await sendAndExpectRoom(page, "S", "За штабелем ящиков");
  const dialog = page.getByRole("dialog", { name: "Resolve mapper conflict" });
  await expect(dialog).toBeVisible();
  await expect(dialog).toContainText("Only exits differ");
  await expect(dialog.locator(".map-reconciliation-diff")).toContainText("Observed: N D");
  await dialog.getByRole("button", { name: "Mark D mutable and continue OBS" }).click();
  await expect(dialog).toBeHidden();
  await expect(obsButton(page)).toHaveText("STOP OBS");
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  expect(stack.query<{ mutable_exits: string }>(
    `SELECT mutable_exits FROM rooms WHERE map_set_id=${stack.seed.map_set_id} AND zone='Кривояр' AND x=0 AND y=0 AND l=0`,
  )).toEqual([{ mutable_exits: `["D"]` }]);

  // The same live N+D variant is now trusted only at this exact room. Returning
  // through the known passage must stay green and must not reopen reconciliation.
  await sendAndExpectRoom(page, "N", "Щель за штабелем");
  await sendAndExpectRoom(page, "S", "За штабелем ящиков");
  await expect(page.getByRole("dialog", { name: "Resolve mapper conflict" })).toHaveCount(0);
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);

  // D is still an unexplored graph edge, so OBS records the lower room and its
  // default reverse U passage after the explicit mutable-room decision.
  await sendAndExpectRoom(page, "D", "Под штабелем");
  await expect.poll(() => stack.query<{ n: number }>(
    `SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id} AND zone='Кривояр' AND l=-1`,
  )).toEqual([{ n: 1 }]);
  await expect(page.locator(".map-pane__floors button.on")).toHaveText("-1");
  expect(stack.query<{ dir: string; to_l: number }>(
    `SELECT dir,to_l FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND source='autorecord' AND from_zone='Кривояр' ORDER BY from_l DESC,dir`,
  )).toEqual([{ dir: "D", to_l: -1 }, { dir: "U", to_l: 0 }]);
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  await page.locator(".map-pane").screenshot({ path: join(stack.artifactsDir, "mutable-crate-down.png") });

  // Return to the parent, delete the explored leaf through the real nested cell
  // menu, then arm OBS and explore D again. This is the player's repeatable
  // manual-test loop; the server must stop OBS for the topology edit and leave
  // the delete undoable rather than silently retaining the old cell.
  await sendAndExpectRoom(page, "U", "За штабелем ящиков");
  await page.locator(".map-pane__floors button", { hasText: "-1" }).click();
  const canvas = page.locator(".map-pane__canvas");
  const box = await canvas.boundingBox();
  expect(box).not.toBeNull();
  await canvas.click({ position: { x: box!.width / 2, y: box!.height / 2 } });
  const menu = page.locator(".map-cell-menu");
  await menu.locator("summary", { hasText: "Room properties…" }).click();
  await expect(menu.getByRole("button", { name: "Delete room…" }))
    .toHaveCSS("background-color", "rgb(111, 32, 32)");
  page.once("dialog", (dialog) => dialog.accept());
  await menu.getByRole("button", { name: "Delete room…" }).click();
  await expect(page.locator(".map-pane__status")).toContainText(/Room deleted with \d+ passage\(s\); Undo is available/);
  await expect.poll(() => stack.query<{ n: number }>(
    `SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id} AND zone='Кривояр' AND l=-1`,
  )).toEqual([{ n: 0 }]);
  await expect(obsButton(page)).toHaveText("OBS");
  await obsButton(page).click();
  await expect(obsButton(page)).toHaveText("STOP OBS");
  await sendAndExpectRoom(page, "D", "Под штабелем");
  await expect.poll(() => stack.query<{ n: number }>(
    `SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id} AND zone='Кривояр' AND l=-1`,
  )).toEqual([{ n: 1 }]);
});

test("shows the one-way ravine passage and lets the player block only its reverse face", async ({ page }) => {
  stack = await startStack({ oneWayRavine: true });
  await installMapLayout(page);
  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await connectAnchorAndArm(page, "Над промоиной");

  // The shape of a field exception: the source advertises W while the
  // adjacent target advertises N/S/W and deliberately has no reverse E.
  expect(stack.query<{ hint: string; exits: string }>(
    `SELECT hint,exits FROM rooms WHERE map_set_id=${stack.seed.map_set_id} ORDER BY y DESC`,
  )).toEqual([
    { hint: "Над промоиной", exits: "N W" },
    { hint: "Сосновый уступ", exits: "N S W" },
  ]);
  expect(stack.query<Record<string, unknown>>(
    `SELECT source,passable,to_x,to_y FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND from_zone='Кривояр' AND from_x=0 AND from_y=-1 AND dir='E'`,
  )).toEqual([{ source: "parsed", passable: 1, to_x: 0, to_y: 0 }]);

  // The source-advertised half is solid. The graph's presumed reverse remains
  // visible as a dashed hidden fact until the player explicitly denies it.
  await expect.poll(async () => {
    const pixels = await westOneWayPixels(page);
    return pixels.source > 10 && pixels.missing > 0;
  }).toBe(true);
  await page.locator(".map-pane").screenshot({ path: join(stack.artifactsDir, "ravine-one-way-before-mark.png") });

  await sendAndExpectRoom(page, "W", "Сосновый уступ");
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  expectTraceMove("W", 1, 2, true);

  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const headers = { "X-Session-Token": token };
  const routeBefore = await page.request.post(
    `${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-path`,
    { headers, data: { to: stack.seed.rooms["1"] } },
  );
  expect(routeBefore.ok()).toBeTruthy();
  expect(await routeBefore.json()).toEqual(expect.objectContaining({ reachable: true, directions: ["e"] }));

  // The edge editor exposes both directed facts. Unchecking only the target's E
  // face records the rare exception without damaging the valid W traversal.
  const canvas = page.locator(".map-pane__canvas");
  const box = await canvas.boundingBox();
  expect(box).not.toBeNull();
  await canvas.click({ position: { x: box!.width / 2 + 20, y: box!.height / 2 } });
  const menu = page.locator(".map-edge-menu");
  await expect(menu).toBeVisible();
  const reverse = menu.locator(".map-edge-menu__side", {
    hasText: "from 'Сосновый уступ' to 'Над промоиной' (east)",
  });
  await expect(reverse).toBeVisible();
  const reversePassage = reverse.getByRole("checkbox", { name: "passage exists" });
  await expect(reversePassage).toBeChecked();
  // The write intentionally closes the popup on change; click rather than
  // uncheck so Playwright does not keep waiting on the now-detached checkbox.
  await reversePassage.click();
  await expect(menu).toBeHidden();

  await expect.poll(() => stack.query<Record<string, unknown>>(
    `SELECT source,passable,to_x,to_y FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND from_zone='Кривояр' AND from_x=0 AND from_y=-1 AND dir='E'`,
  )).toEqual([{ source: "manual", passable: 0, to_x: 0, to_y: 0 }]);
  expect(stack.query<Record<string, unknown>>(
    `SELECT source,passable,to_x,to_y FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND from_zone='Кривояр' AND from_x=0 AND from_y=0 AND dir='W'`,
  )).toEqual([{ source: "parsed", passable: 1, to_x: 0, to_y: -1 }]);

  await expect.poll(async () => {
    const response = await page.request.post(
      `${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-path`,
      { headers, data: { to: stack.seed.rooms["1"] } },
    );
    return await response.json() as { reachable: boolean };
  }).toEqual(expect.objectContaining({ reachable: false }));

  // The fake MUD is the physical authority too: trying the absent E step is
  // refused, and the refusal cancels the pending tracker move without losing
  // the confirmed target room.
  await page.locator("#input").fill("E");
  await page.locator("#input").press("Enter");
  await expect.poll(() => traceHasMove("E", 2, 2, false)).toBe(true);
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  await expect(page.getByRole("dialog", { name: "Resolve mapper conflict" })).toHaveCount(0);
  await page.locator(".map-pane").screenshot({ path: join(stack.artifactsDir, "ravine-one-way-blocked.png") });

  // Switching the session's active map set in Settings resets the tracker: the
  // open map pane must drop the old set's green position without a reload.
  const otherSets = stack.query<{ id: number }>(`SELECT id FROM map_sets WHERE id<>${stack.seed.map_set_id}`);
  expect(otherSets).toHaveLength(1);
  const settings = await openSettings(page);
  await settings.getByRole("button", { name: "Sessions", exact: true }).click();
  await settings.getByLabel("Map set", { exact: true }).selectOption(String(otherSets[0]!.id));
  await expect.poll(() => stack.query(`SELECT active_map_set_id FROM sessions WHERE id=${stack.seed.session_id}`))
    .toEqual([{ active_map_set_id: otherSets[0]!.id }]);
  await expect(page.locator(".map-pane__confidence")).not.toHaveAttribute("title", /Confidence: green/);

  // With the session disconnected (Settings → Disconnect), the OBS toggle gets
  // the server's plain-text refusal and must show it, not a JSON parse error.
  await settings.getByRole("button", { name: "Disconnect" }).click();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
  await obsButton(page).click();
  const status = page.locator(".map-pane__status");
  await expect(status).toContainText("Recording control failed: session not connected");
  await expect(status).not.toContainText("JSON");
  await settings.close();
});

test("routes through concealed W/E and waits two seconds for lever and button hatches", async ({ page }) => {
  stack = await startStack({ hiddenHatch: true });
  await installMapLayout(page);
  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await connectAnchorAndArm(page, "Поворот");

  await expect.poll(async () => {
    const pixels = await westPassageDashPixels(page);
    return pixels.opaque >= 4 && pixels.transparent >= 2;
  }).toBe(true);
  await expect.poll(() => northPipeAlphaVariation(page)).toBeLessThanOrEqual(1);
  await page.locator(".map-pane").screenshot({ path: join(stack.artifactsDir, "hidden-hatch-dashed.png") });

  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const headers = { "X-Session-Token": token };
  const pathDown = await page.request.post(
    `${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-path`,
    { headers, data: { to: stack.seed.rooms["3"] } },
  );
  expect(pathDown.ok()).toBeTruthy();
  expect(await pathDown.json()).toEqual(expect.objectContaining({
    reachable: true,
    directions: ["w", "повернуть рычаг", "d"],
    delayed_openings: 1,
    open_delay_ms: 2000,
  }));

  const walkDown = await page.request.post(
    `${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-walk`,
    { headers, data: { to: stack.seed.rooms["3"] } },
  );
  expect(walkDown.ok()).toBeTruthy();
  expect(await walkDown.json()).toEqual(expect.objectContaining({ active: true }));
  await expect(page.locator(".map-pane__walk-progress")).toContainText("Opening passage before step 2/2");
  await expect.poll(() => traceHasMove("d", 2, 3, true), { timeout: 6_000 }).toBe(true);
  expectTraceDelay("повернуть рычаг", "d", 1_900, 4_500);
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);

  const pathUp = await page.request.post(
    `${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-path`,
    { headers, data: { to: stack.seed.rooms["1"] } },
  );
  expect(pathUp.ok()).toBeTruthy();
  expect(await pathUp.json()).toEqual(expect.objectContaining({
    reachable: true,
    directions: ["нажать кнопку", "u", "e"],
    delayed_openings: 1,
    open_delay_ms: 2000,
  }));
  const walkUp = await page.request.post(
    `${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-walk`,
    { headers, data: { to: stack.seed.rooms["1"] } },
  );
  expect(walkUp.ok()).toBeTruthy();
  await expect(page.locator(".map-pane__walk-progress")).toContainText("Opening passage before step 1/2");
  await expect.poll(() => traceHasMove("u", 3, 2, true), { timeout: 6_000 }).toBe(true);
  expectTraceDelay("нажать кнопку", "u", 1_900, 4_500);
  await expect.poll(() => traceHasMove("e", 2, 1, true)).toBe(true);
  await page.locator(".map-pane").screenshot({ path: join(stack.artifactsDir, "hidden-hatch-route-complete.png") });

  // The same delayed route in the Russian UI, started from the cell menu. The
  // walk reason is localized server-side; completion must still leave no
  // «завершено» in the status line, neither now nor replayed into a remounted
  // pane.
  const settings = await openSettings(page);
  await settings.getByRole("button", { name: "App", exact: true }).click();
  await settings.getByLabel("Language").selectOption("ru");
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /^Уверенность: точная/);
  await settings.close();
  await page.locator(".map-pane__floors button", { hasText: "-1" }).click();
  await startRouteFromCellMenu(page, -40, "Начать маршрут");
  const walkProgress = page.locator(".map-pane__walk-progress");
  await expect(walkProgress).toContainText("Открываю проход перед шагом 2/2");
  await expect.poll(() => traceCommandCount("d", 2), { timeout: 6_000 }).toBe(2);
  // The progress box hides only on the walk's terminal event, in the same step
  // that decides the status line.
  await expect(walkProgress).toBeHidden();
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /^Уверенность: точная/);
  const status = page.locator(".map-pane__status");
  await expect(status).not.toContainText("завершено");
  const mapPaneSelect = page.locator(".pane-select").nth(1);
  await expect(mapPaneSelect).toHaveValue("~map");
  await mapPaneSelect.selectOption("main");
  await expect(page.locator(".map-pane")).toHaveCount(0);
  await page.locator(".pane-select").nth(1).selectOption("~map");
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /^Уверенность: точная/);
  await expect(status).not.toContainText("завершено");
});

test("records a room behind a door via OBS and auto-walks through the door, opening it first", async ({ page }) => {
  stack = await startStack({ doorCorridor: true, roomBoundary: true });
  await installMapLayout(page);
  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await connectAnchorAndArm(page, "Lantern Court");

  // The player opens the door by hand; OBS records the room behind it. Both
  // rooms print the door in their exits, "(E)" and "(W)".
  await sendCommand(page, "откр две восток");
  await expect.poll(() => traceCommandCount("откр две восток")).toBe(1);
  await sendAndExpectRoom(page, "E", "Archive Vestibule");
  await expect.poll(() => stack.query<{ n: number }>(
    `SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id}`,
  )).toEqual([{ n: 2 }]);
  await expectRecordingAtRoomOne(page);
  // The recorded corridor pair keeps the door on both faces: the router reads
  // doors from the edge, not from rooms.doors.
  expect(stack.query<Record<string, unknown>>(
    `SELECT from_y,dir,kind,source,door FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} ORDER BY from_y`,
  )).toEqual([
    { from_y: 0, dir: "E", kind: "corridor", source: "autorecord", door: 1 },
    { from_y: 1, dir: "W", kind: "corridor", source: "autorecord", door: 1 },
  ]);

  // Route back and forth through the real cell menu. The fake MUD refuses a
  // move through the closed door, so each walk only arrives if it sent the
  // room format's opener first. The door shuts again behind the player.
  await startRouteFromCellMenu(page, -40, "Start route");
  await expect.poll(() => traceHasMove("w", 2, 1, true)).toBe(true);
  expectOpenedBeforeMove("откр две запад", "w", 2);
  await startRouteFromCellMenu(page, 40, "Start route");
  // The forward corridor keeps the literal command the player typed when OBS
  // recorded it.
  await expect.poll(() => traceCommandCount("E", 1)).toBe(2);
  expectOpenedBeforeMove("откр две восток", "E", 1);
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
});

// The death-trap guard, as a player meets it: an unexplored ledge, the MUD's
// warning, the mark from the map's cell menu, the refused route and steps, the
// one-step permission and, at last, the step taken on purpose. The UI and the
// guard's notice are in Russian (app language), and every step is real input.
test("marks an unknown cell as a death trap, refuses steps and routes into it, and allows exactly one step on purpose", async ({ page }) => {
  stack = await startStack({
    deathTrap: true,
    roomBoundary: true,
    // A lagging MUD: each step stays unconfirmed for a moment (step 5b).
    moveReplyDelayMs: 400,
    beforeMudhost: ({ dbPath }) => {
      execFileSync("sqlite3", [dbPath, "INSERT OR REPLACE INTO app_settings (key, value) VALUES ('language', 'ru');"], { encoding: "utf8", timeout: 10_000 });
    },
  });
  const consolePath = join(stack.artifactsDir, "browser.log");
  page.on("console", (message) => appendFileSync(consolePath, `[console:${message.type()}] ${message.text()}\n`));
  page.on("pageerror", (error) => appendFileSync(consolePath, `[pageerror] ${error.stack ?? error.message}\n`));
  await installMapLayout(page);
  await installMapProbe(page);
  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  const session = stack.seed.session_id;
  const yard = "Двор с медным флюгером";
  const ledge = "Карниз над расселиной";
  const trapZone = "Death Trap Test";
  const notice = "На севере смертельная ловушка — шаг не отправлен. Чтобы пройти, нажмите «Разрешить шаг в ловушку» на панели карты или введите #dtallow.";

  // 1. Unexplored start: only the yard is on the map. A hotkey for north on
  // Home, made from the console; the reload loads it like any profile key.
  // (Playwright's Numpad8 arrives as ArrowUp with NumLock off, which the input
  // line takes for history, so the suite uses Home.)
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
  await page.locator("#connection-status").click();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  await sendCommand(page, "#hotkey {home} {север}");
  await page.reload();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const headers = { "X-Session-Token": token };
  await expect.poll(async () => {
    const body = await (await page.request.get(`${stack.baseURL}/api/sessions/${session}/map-live-room`, { headers })).json();
    return body.seen ? body.hint : "";
  }).toBe(yard);
  const anchor = await page.request.post(`${stack.baseURL}/api/sessions/${session}/map-anchor`, { data: stack.seed.rooms["1"], headers });
  expect((await anchor.json()).exact).toBe(true);
  const badge = page.locator(".map-pane__confidence");
  await expect(badge).toContainText("🟢");
  const obs = page.getByRole("button", { name: "НАБЛ записывает по одной исследованной комнате; перед следующим шагом дождитесь зелёной клетки" });
  await obs.click();
  await expect(obs).toHaveText("СТОП НАБЛ");
  expect(stack.query<{ n: number }>(`SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id}`)).toEqual([{ n: 1 }]);

  // The player walks north to the ledge; OBS records it. The cell beyond is
  // nowhere on the map.
  await sendAndExpectRoom(page, "север", ledge);
  await expect.poll(() => stack.query<{ n: number }>(`SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id}`)).toEqual([{ n: 2 }]);
  await expect(badge).toHaveText("🟢");
  expect(stack.query(`SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id} AND x=-2`)).toEqual([{ n: 0 }]);

  // 2. The MUD warns: the player's own scan, typed in the input line (after
  // OBS's own probe of the new ledge, so the count names the typed one).
  await expect.poll(() => traceCommandCount("scan", 2)).toBe(1);
  await sendCommand(page, "scan");
  await expect.poll(() => traceCommandCount("scan", 2)).toBe(2);
  await expect(lineWithText(page, "На севере вас ожидает смертельная ловушка.").last()).toBeVisible();

  // 3. Mark the unknown neighbour from its cell menu; it is drawn as a trap.
  const canvas = page.locator(".map-pane__canvas");
  const trapCell = { x: -2, y: 0 };
  await canvas.click({ position: await cellPoint(page, trapCell) });
  const menu = page.locator(".map-cell-menu");
  await expect(menu).toBeVisible();
  await menu.getByRole("button", { name: "Пометить смертельной ловушкой" }).click();
  await expect.poll(() => stack.query(`SELECT zone, x, y, l, dt FROM room_annotations WHERE map_set_id=${stack.seed.map_set_id}`))
    .toEqual([{ zone: trapZone, x: -2, y: 0, l: 0, dt: 1 }]);
  await expect.poll(async () => (await mapProbe(page)).deathTraps ?? []).toContain(`${trapZone}:-2,0,0:empty`);
  await saveMapShot(page, "death-trap-marked.png");
  const commandsAfterMark = traceRowCount();

  // The map refuses a route into it and says why; the MUD gets nothing.
  const tryRoute = async () => {
    await canvas.click({ position: await cellPoint(page, trapCell) });
    await expect(menu).toBeVisible();
    await expect(menu.getByRole("button", { name: "Снять пометку ловушки" })).toBeVisible();
    await menu.getByRole("button", { name: "Начать маршрут" }).click();
    await expect(page.locator(".map-pane__status")).toContainText("цель — смертельная ловушка: маршрут туда не прокладывается");
  };
  await tryRoute();

  // 4. Steps north by typing (two spellings) and by the hotkey are not
  // sent; each shows the guard's notice in the game output.
  const notices = lineWithText(page, notice);
  await sendCommand(page, "север");
  await expect(notices).toHaveCount(1);
  await sendCommand(page, "с");
  await expect(notices).toHaveCount(2);
  // The hotkey, pressed while the input line holds an unsent message.
  await page.locator("#input").fill("группа: держимся вместе");
  await page.locator("#input").press("Home");
  await expect(notices).toHaveCount(3);
  await expectNoStepSince(page, commandsAfterMark);
  await expect(badge).toHaveText("🟢");

  // 5. «Разрешить шаг в ловушку», then an unrelated step: it is sent and
  // spends the permission. A route is still refused while it is armed — the
  // permission is for a manual step only — and does not spend it.
  const allow = page.locator(".map-pane__bar .map-pane__dt-allow");
  await expect(allow).toHaveAttribute("aria-pressed", "false");
  await allow.click();
  await expect(allow).toHaveAttribute("aria-pressed", "true");
  // Armed for a minute: the pane counts the seconds down.
  await expect(allow).toContainText("Шаг в ловушку разрешён · ");
  await expect(allow).toHaveAttribute("data-left", /^(60|59|58|57|56|55)$/);
  await tryRoute();
  await expectNoStepSince(page, commandsAfterMark);
  await expect(allow).toHaveAttribute("aria-pressed", "true");
  await sendAndExpectRoom(page, "юг", yard);
  expect(traceHasMove("юг", 2, 1, true)).toBe(true);
  await expect(allow).toHaveAttribute("aria-pressed", "false");
  await expect(allow).toHaveText("Разрешить шаг в ловушку");
  await expect(badge).toHaveText("🟢");
  // Back on the ledge, north is blocked again.
  await sendAndExpectRoom(page, "север", ledge);
  await expect(badge).toHaveText("🟢");
  const beforeRetry = traceRowCount();
  await sendCommand(page, "север");
  await expect(notices).toHaveCount(4);
  await expectNoStepSince(page, beforeRetry);
  expect(traceHasMove("север", 2, 3, true)).toBe(false);

  // 5b. Typed fast in one line next to the trap: «юг;север». North from the
  // yard is safe, and deadly only if the step south failed: it is held until
  // the (lagging) MUD shows the yard, then sent. Nothing is refused.
  const holdNotice = lineWithText(page, "Ожидаю подтверждения хода: «север»");
  const beforeLine = traceRowCount();
  await sendCommand(page, "юг;север");
  await expect(holdNotice).toHaveCount(1);
  await expect.poll(() => traceRows().slice(beforeLine)
    .filter((row) => row.command !== "scan")
    .map((row) => `${row.command}:${row.from}->${row.to}`))
    .toEqual(["юг:2->1", "север:1->2"]);
  await expect.poll(async () => (await (await page.request.get(`${stack.baseURL}/api/sessions/${session}/map-live-room`, { headers })).json()).hint)
    .toBe(ledge);
  await expect(badge).toHaveText("🟢");
  await expect(notices).toHaveCount(4);

  // 6. The deliberate step: the permission armed from the console this time.
  await sendCommand(page, "#dtallow");
  await expect(allow).toHaveAttribute("aria-pressed", "true");
  await sendCommand(page, "север");
  await expect.poll(() => traceHasMove("север", 2, 3, true)).toBe(true);
  await expect(lineWithText(page, "Вы погибли. Игра окончена.")).toHaveCount(1);
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
  await expect(allow).toHaveAttribute("aria-pressed", "false");
});

// The target beyond the trap: on the map, but the only known way to it is the
// marked deadly cell. The map refuses the route and says why; the player
// explores the detour with OBS, and then the route goes round, all the way.
test("refuses a route whose only way is a death trap, then routes round the explored detour", async ({ page }) => {
  stack = await startStack({
    deathTrap: true,
    deathTrapTarget: true,
    roomBoundary: true,
    beforeMudhost: ({ dbPath }) => {
      execFileSync("sqlite3", [dbPath, "INSERT OR REPLACE INTO app_settings (key, value) VALUES ('language', 'ru');"], { encoding: "utf8", timeout: 10_000 });
    },
  });
  const consolePath = join(stack.artifactsDir, "browser.log");
  page.on("console", (message) => appendFileSync(consolePath, `[console:${message.type()}] ${message.text()}\n`));
  page.on("pageerror", (error) => appendFileSync(consolePath, `[pageerror] ${error.stack ?? error.message}\n`));
  await installMapLayout(page);
  await installMapProbe(page);
  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  const session = stack.seed.session_id;
  const setID = stack.seed.map_set_id;
  const yard = "Двор с медным флюгером";
  const target = "Сторожка за расселиной";
  const trapZone = "Death Trap Test";
  const trapOnly = "маршрута нет: единственный известный путь проходит через смертельную ловушку";
  const roomCount = () => stack.query<{ n: number }>(`SELECT count(*) AS n FROM rooms WHERE map_set_id=${setID}`)[0]!.n;
  const moves = () => readFileSync(stack.tracePath, "utf8").trim().split("\n").filter(Boolean)
    .map((line) => JSON.parse(line) as { command: string; from: number; to: number; moved: boolean })
    .filter((row) => row.command !== "scan" && row.command !== "зарубка");
  // A hop OBS recorded from the player's own step replays the word typed then;
  // the rest go as letters. Compare directions.
  const letter: Record<string, string> = { восток: "e", север: "n", запад: "w", юг: "s" };
  const directions = (rows: { command: string }[]) => rows.map((row) => letter[row.command] ?? row.command);

  // Setup, not under test: the yard, the ledge and the target are on the map,
  // the empty deadly cell between them is marked, the detour is not recorded.
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
  await page.locator("#connection-status").click();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const headers = { "X-Session-Token": token };
  await expect.poll(async () => {
    const body = await (await page.request.get(`${stack.baseURL}/api/sessions/${session}/map-live-room`, { headers })).json();
    return body.seen ? body.hint : "";
  }).toBe(yard);
  const anchor = await page.request.post(`${stack.baseURL}/api/sessions/${session}/map-anchor`, { data: stack.seed.rooms["1"], headers });
  expect((await anchor.json()).exact).toBe(true);
  const badge = page.locator(".map-pane__confidence");
  await expect(badge).toHaveText("🟢");
  expect(roomCount()).toBe(3);
  expect(stack.query(`SELECT x, y, dt FROM room_annotations WHERE map_set_id=${setID}`)).toEqual([{ x: -2, y: 0, dt: 1 }]);
  await expect.poll(async () => (await mapProbe(page)).deathTraps ?? []).toContain(`${trapZone}:-2,0,0:empty`);

  // 1-2. Both route actions on the target refuse and name the trap as the
  // cause; the MUD receives nothing.
  const canvas = page.locator(".map-pane__canvas");
  const menu = page.locator(".map-cell-menu");
  const status = page.locator(".map-pane__status");
  const targetCell = { x: -3, y: 0 };
  const routeFromMenu = async (cell: { x: number; y: number }, label: string) => {
    await canvas.click({ position: await cellPoint(page, cell) });
    await expect(menu).toBeVisible();
    await menu.getByRole("button", { name: label }).click();
  };
  await routeFromMenu(targetCell, "Начать маршрут");
  await expect(status).toContainText(trapOnly);
  await page.locator(".map-pane__status-close").click();
  await routeFromMenu(targetCell, "Вставить путь в чат");
  await expect(page.locator(".map-pane__status-text")).toHaveText(trapOnly);
  await expect(page.locator("#input")).toHaveValue("");
  await expectNoStepSince(page, 0);
  await saveMapShot(page, "death-trap-only-route.png");

  // 3. Explore the detour with OBS, step by step, each new room recorded green.
  const obs = page.locator(".map-pane__recording-toggle");
  await obs.click();
  await expect(obs).toHaveText("СТОП НАБЛ");
  const words: Record<string, string> = { E: "восток", N: "север", W: "запад", S: "юг" };
  const detourMoves = ["E", "E", "E", "E", "E", "E", "N", "N", "N", "N", "N", "N", "W", "W", "W", "W", "W", "W", "S", "S", "S"];
  for (const [i, move] of detourMoves.entries()) {
    const last = i === detourMoves.length - 1;
    await sendAndExpectRoom(page, words[move]!, last ? target : `Обходная тропа, поворот ${i + 1}`);
    await expect.poll(roomCount).toBe(last ? 23 : 4 + i);
    await expect(badge).toHaveText("🟢");
  }
  // The loop is closed on the map: the last detour room's south is the target.
  await expect.poll(() => stack.query(`SELECT count(*) AS n FROM map_edges WHERE map_set_id=${setID} AND from_x=-4 AND from_y=0 AND dir='S' AND to_x=-3 AND to_y=0`)).toEqual([{ n: 1 }]);
  await obs.click();
  await expect(obs).not.toHaveText("СТОП НАБЛ");
  await saveMapShot(page, "death-trap-detour-recorded.png");

  // Back to the yard by the map: the walk itself takes the detour backwards.
  const toYard = moves().length;
  await routeFromMenu({ x: 0, y: 0 }, "Начать маршрут");
  await expect.poll(async () => {
    const body = await (await page.request.get(`${stack.baseURL}/api/sessions/${session}/map-live-room`, { headers })).json();
    return body.hint;
  }, { timeout: 30_000 }).toBe(yard);
  await expect(badge).toHaveText("🟢");
  expect(directions(moves().slice(toYard))).toEqual(["n", "n", "n", "e", "e", "e", "e", "e", "e", "s", "s", "s", "s", "s", "s", "w", "w", "w", "w", "w", "w"]);

  // 4. The planned route to the target goes round: 21 steps, never the 3-step
  // way north through the trap (the ledge, then the deadly cell).
  const plan = await (await page.request.post(`${stack.baseURL}/api/sessions/${session}/map-path`, { data: { to: stack.seed.rooms["4"] }, headers })).json();
  expect(plan.reachable).toBe(true);
  expect(plan.directions).toEqual(detourMoves.map((move) => move.toLowerCase()));
  const toTarget = moves().length;
  await routeFromMenu(targetCell, "Начать маршрут");
  await expect.poll(async () => {
    const body = await (await page.request.get(`${stack.baseURL}/api/sessions/${session}/map-live-room`, { headers })).json();
    return body.hint;
  }, { timeout: 30_000 }).toBe(target);
  await expect(badge).toHaveText("🟢");
  const walked = moves().slice(toTarget);
  expect(directions(walked)).toEqual(detourMoves.map((move) => move.toLowerCase()));
  expect(walked.every((row) => row.moved)).toBe(true);
  expect(walked.at(-1)?.to).toBe(4);
  // The MUD never received a step into the deadly room, nor even onto the ledge.
  expect(moves().filter((row) => row.to === 3 || row.from === 2 || row.to === 2)).toEqual([]);
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
});

// A conditional death trap, as a player meets it: a chasm whose middle cell
// kills a character on foot and lets a flying one pass. The player keeps a
// session variable in step with the MUD by two console triggers, marks the
// cell "deadly unless fly = 1" from the cell menu, and the guard and the routes
// follow the variable: blocked, then the short way while flying, then blocked
// again after landing. UI and notices in Russian; all text invented.
test("a no-fly death trap follows the fly variable: blocked on foot, passable in flight, blocked again after landing", async ({ page }) => {
  stack = await startStack({
    deathTrap: true,
    noFly: true,
    roomBoundary: true,
    beforeMudhost: ({ dbPath }) => {
      execFileSync("sqlite3", [dbPath, "INSERT OR REPLACE INTO app_settings (key, value) VALUES ('language', 'ru');"], { encoding: "utf8", timeout: 10_000 });
    },
  });
  const consolePath = join(stack.artifactsDir, "browser.log");
  page.on("console", (message) => appendFileSync(consolePath, `[console:${message.type()}] ${message.text()}\n`));
  page.on("pageerror", (error) => appendFileSync(consolePath, `[pageerror] ${error.stack ?? error.message}\n`));
  await installMapLayout(page);
  await installMapProbe(page);
  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  const session = stack.seed.session_id;
  const setID = stack.seed.map_set_id;
  const trapZone = "Death Trap Test";
  const edge = "Край провала";
  const overChasm = "Над провалом";
  const farLedge = "Дальний уступ за провалом";
  const notice = "На западе смертельная ловушка — шаг не отправлен. Чтобы пройти, нажмите «Разрешить шаг в ловушку» на панели карты или введите #dtallow.";
  const notices = lineWithText(page, notice);
  const fly = () => stack.query<{ value: string }>(`SELECT value FROM variables WHERE session_id=${session} AND key='fly'`).map((row) => row.value);
  const probeTrap = async () => ((await mapProbe(page)).deathTraps ?? []).filter((entry) => entry.startsWith(`${trapZone}:0,-2,0:`));
  const moves = () => traceRows().filter((row) => row.command !== "scan" && row.command !== "зарубка");
  const liveHint = async () => {
    const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
    return (await (await page.request.get(`${stack.baseURL}/api/sessions/${session}/map-live-room`, { headers: { "X-Session-Token": token } })).json()).hint;
  };
  const planToFarLedge = async () => {
    const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
    return await (await page.request.post(`${stack.baseURL}/api/sessions/${session}/map-path`, { data: { to: stack.seed.rooms["32"] }, headers: { "X-Session-Token": token } })).json();
  };
  const canvas = page.locator(".map-pane__canvas");
  const menu = page.locator(".map-cell-menu");
  const status = page.locator(".map-pane__status");
  const badge = page.locator(".map-pane__confidence");
  // The view pans after the player when a step lands: click once it rests.
  const restingCellPoint = async (display: { x: number; y: number }) => {
    let last = "";
    await expect.poll(async () => {
      const view = JSON.stringify((await mapProbe(page)).view);
      const rest = view === last;
      last = view;
      return rest;
    }, { intervals: [150] }).toBe(true);
    return cellPoint(page, display);
  };
  const routeToFarLedge = async () => {
    await canvas.click({ position: await restingCellPoint({ x: 0, y: -3 }) });
    await expect(menu).toBeVisible();
    await menu.getByRole("button", { name: "Начать маршрут" }).click();
    await expect(menu).toBeHidden();
  };

  // Setup: connected, anchored in the yard; the whole chasm is on the map and
  // nothing is marked.
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
  await page.locator("#connection-status").click();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  await expect.poll(liveHint).toBe("Двор с медным флюгером");
  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const anchor = await page.request.post(`${stack.baseURL}/api/sessions/${session}/map-anchor`, { data: stack.seed.rooms["1"], headers: { "X-Session-Token": token } });
  expect((await anchor.json()).exact).toBe(true);
  await expect(badge).toHaveText("🟢");
  expect(stack.query(`SELECT count(*) AS n FROM room_annotations WHERE map_set_id=${setID}`)).toEqual([{ n: 0 }]);

  // 1. Two triggers from the console keep $fly in step with the MUD.
  await sendCommand(page, "#action {Вы парите над землёй} {#var {fly} {1}}");
  await sendCommand(page, "#action {Вы больше не парите над землёй} {#var {fly} {0}}");
  await expect.poll(() => stack.query<{ n: number }>(`SELECT count(*) AS n FROM trigger_rules WHERE command LIKE '#var {fly}%'`)[0]!.n).toBe(2);

  // 2. To the edge of the chasm, and mark the cell over it: deadly unless
  // fly = 1, from the cell menu's condition editor.
  await sendAndExpectRoom(page, "запад", edge);
  await expect(badge).toHaveText("🟢");
  await canvas.click({ position: await restingCellPoint({ x: 0, y: -2 }) });
  await expect(menu).toBeVisible();
  await menu.locator(".map-cell-menu__dt-cond summary").click();
  await menu.getByLabel("Переменная").fill("fly");
  await menu.getByLabel("Значение").fill("1");
  await menu.getByRole("button", { name: "Пометить ловушкой с этим условием" }).click();
  await expect(menu).toBeHidden();
  await expect.poll(() => stack.query(`SELECT x, y, dt, dt_safe_var, dt_safe_value FROM room_annotations WHERE map_set_id=${setID}`))
    .toEqual([{ x: 0, y: -2, dt: 1, dt_safe_var: "fly", dt_safe_value: "1" }]);
  await expect(status).toContainText("ловушка безопасна, пока fly = 1");
  // Drawn as a conditional trap that is deadly now.
  await expect.poll(probeTrap).toEqual([`${trapZone}:0,-2,0:room:cond`]);
  await saveMapShot(page, "no-fly-marked.png");

  // 3. On foot: a step in is refused and never reaches the MUD; a route to the
  // far ledge goes the long way round, south of the chasm.
  const beforeBlock = traceRowCount();
  await sendCommand(page, "запад");
  await expect(notices).toHaveCount(1);
  await expectNoStepSince(page, beforeBlock);
  let plan = await planToFarLedge();
  expect(plan.reachable).toBe(true);
  expect(plan.directions).toEqual(["s", "w", "w", "n"]);
  expect(plan.conditional_traps).toBeUndefined();

  // 4. Take off and look at the affects: the MUD says the character flies, the
  // trigger sets fly = 1, and the map shows the trap as safe now.
  await sendCommand(page, "взлететь");
  await expect(lineWithText(page, "Вы оттолкнулись от земли и поднялись в воздух.")).toHaveCount(1);
  await sendCommand(page, "аффекты");
  await expect(lineWithText(page, "Вы парите над землёй.")).toHaveCount(1);
  await expect.poll(fly).toEqual(["1"]);
  await expect.poll(probeTrap).toEqual([`${trapZone}:0,-2,0:room:safe`]);
  await saveMapShot(page, "no-fly-safe-now.png");

  // 5. The route now takes the short way through the cell, and says so; the
  // walk crosses it and the character lives.
  plan = await planToFarLedge();
  expect(plan.directions).toEqual(["w", "w"]);
  expect(plan.conditional_traps).toEqual([{ zone: trapZone, x: 0, y: -2, l: 0, var: "fly", value: "1" }]);
  const beforeShortWalk = moves().length;
  await routeToFarLedge();
  await expect(status).toContainText("путь идёт через условную ловушку (fly = 1)");
  await expect.poll(liveHint, { timeout: 20_000 }).toBe(farLedge);
  await expect(badge).toHaveText("🟢");
  expect(moves().slice(beforeShortWalk).map((row) => `${row.command}:${row.from}->${row.to}:${row.moved}`))
    .toEqual(["w:30->31:true", "w:31->32:true"]);
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");

  // 6. A manual step into the cell is sent with no permission, and the MUD lets
  // the flying character through; then back out to the edge.
  await expect(page.locator(".map-pane__bar .map-pane__dt-allow")).toHaveAttribute("aria-pressed", "false");
  await sendAndExpectRoom(page, "восток", overChasm);
  expect(traceHasMove("восток", 32, 31, true)).toBe(true);
  await expect(badge).toHaveText("🟢");
  await sendAndExpectRoom(page, "восток", edge);
  await expect(badge).toHaveText("🟢");
  await expect(notices).toHaveCount(1);
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");

  // 7. Land: the MUD says so, the other trigger sets fly = 0, and the cell is
  // deadly again — drawn so, a step in refused, the route back round.
  await sendCommand(page, "приземлиться");
  await expect(lineWithText(page, "Вы больше не парите над землёй.")).toHaveCount(1);
  await expect.poll(fly).toEqual(["0"]);
  await expect.poll(probeTrap).toEqual([`${trapZone}:0,-2,0:room:cond`]);
  const beforeSecondBlock = traceRowCount();
  await sendCommand(page, "запад");
  await expect(notices).toHaveCount(2);
  await expectNoStepSince(page, beforeSecondBlock);
  plan = await planToFarLedge();
  expect(plan.directions).toEqual(["s", "w", "w", "n"]);
  expect(plan.conditional_traps).toBeUndefined();
  const beforeDetour = moves().length;
  await routeToFarLedge();
  await expect.poll(liveHint, { timeout: 30_000 }).toBe(farLedge);
  await expect(badge).toHaveText("🟢");
  expect(moves().slice(beforeDetour).map((row) => `${row.command}:${row.from}->${row.to}:${row.moved}`))
    .toEqual(["s:30->33:true", "w:33->34:true", "w:34->35:true", "n:35->32:true"]);
  // On foot the MUD never saw a step into the cell over the chasm.
  expect(moves().filter((row) => row.to === 31).length).toBe(2);
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
});

// Open the edge popup on the boundary `dx` CSS px east of the followed player.
// The pane refreshes its rooms after a write, so a fresh popup is retried until
// it describes the expected face state.
const SCREENSHOT_DIR = process.env.MAP_DEBTS_SCREENSHOT_DIR ?? "";

test("refuses a screen placement onto an occupied cell with a localized message; a legacy overlap is marked, not moved", async ({ page }) => {
  stack = await startStack({ mapDebts: true });
  await installMapLayout(page);
  await installMapProbe(page);
  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await connectAnchorAndArm(page);

  // Older data can already draw two rooms on one cell. The canvas marks it and
  // nothing moves the player's rooms.
  await expect.poll(async () => (await mapProbe(page)).overlaps).toEqual(["Five Room Loop:1,2,0:2"]);
  expect(stack.query(`SELECT x,y,display_x,display_y FROM room_layouts WHERE map_set_id=${stack.seed.map_set_id} AND x=-3 AND y=3`))
    .toEqual([{ x: -3, y: 3, display_x: 1, display_y: 2 }]);

  await walkLoop(page);
  const dialog = page.getByRole("dialog", { name: "Resolve mapper conflict" });
  await expect(dialog).toBeVisible();
  await dialog.getByLabel("Existing target room").selectOption({ label: "Loop Room 1 — (0, 0, 0)" });
  const apply = dialog.getByRole("button", { name: "Apply" });

  // Room 5's new screen position would sit exactly on Loop Room 2.
  await dialog.getByLabel("Display X").fill("0");
  await dialog.getByLabel("Display Y").fill("1");
  await dialog.getByLabel("Display L").fill("0");
  await dialog.getByRole("button", { name: "Preview" }).click();
  await expect(dialog).toContainText("Preview failed: screen cell (0, 1, 0) is already occupied by Loop Room 2 — choose a free cell");
  await expect(apply).toBeDisabled();
  expect(stack.query(`SELECT 1 AS n FROM room_layouts WHERE map_set_id=${stack.seed.map_set_id} AND x=1 AND y=1`)).toEqual([]);

  // A free cell previews and applies although the set still holds the
  // unrelated legacy overlap on Room 4's cell.
  await dialog.getByLabel("Display X").fill("1");
  await dialog.getByLabel("Display Y").fill("0");
  await dialog.getByRole("button", { name: "Preview" }).click();
  await expect(dialog).toContainText("Preview ready: N");
  await expect(apply).toBeEnabled();
  await apply.click();
  await expect(dialog).toBeHidden();
  expect(stack.query(`SELECT display_x,display_y,display_l FROM room_layouts WHERE map_set_id=${stack.seed.map_set_id} AND x=1 AND y=1`))
    .toEqual([{ display_x: 1, display_y: 0, display_l: 0 }]);
  await expect.poll(async () => (await mapProbe(page)).overlaps).toEqual(["Five Room Loop:1,2,0:2"]);
});

test("draws a corridor face blocked in the edge editor as a wall, from both rooms", async ({ page }) => {
  stack = await startStack({ mapDebts: true });
  await installMapLayout(page);
  await installMapProbe(page);
  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await connectAnchorAndArm(page, "Loop Room 1", false);
  await expect.poll(async () => (await mapProbe(page)).zone).toBe("Five Room Loop");
  const corridorFace = () => stack.query<Record<string, unknown>>(
    `SELECT kind,source,passable,to_x,to_y FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND from_zone='Five Room Loop' AND from_x=0 AND from_y=0 AND from_l=0 AND dir='E'`,
  );
  expect(corridorFace()).toEqual([{ kind: "corridor", source: "reconciled", passable: 1, to_x: 0, to_y: 1 }]);
  const canvas = page.locator(".map-pane__canvas");
  const centre = await cellPoint(page, { x: 0, y: 0 });
  await canvas.hover({ position: centre });
  for (let i = 0; i < 6; i += 1) await page.mouse.wheel(0, -120);
  await expect.poll(async () => (await mapProbe(page)).view?.s ?? 0).toBeGreaterThan(2);
  expect((await mapProbe(page)).walls).toEqual([]);
  expect(await redPixelsEastOf(page, { x: 0, y: 0 })).toBe(0);
  await saveMapShot(page, "corridor-open.png");

  // The real edge editor on the Room 1 | Room 2 boundary.
  const boundary = await cellPoint(page, { x: 0, y: 0.5 });
  await toggleEdgeFaceAt(page, boundary, "from 'Loop Room 1' to 'Loop Room 2' (east)", { checked: true, provenance: "passage recorded on the map as an exact corridor" });
  await expect.poll(corridorFace).toEqual([{ kind: "corridor", source: "manual", passable: 0, to_x: 0, to_y: 1 }]);
  await expect(page.locator(".map-pane__status")).toContainText("Loop Room 1 → Loop Room 2: passage blocked");
  await page.waitForLoadState("networkidle");
  await page.waitForTimeout(300);
  await saveMapShot(page, "corridor-blocked.png");
  await expect.poll(async () => (await mapProbe(page)).walls).toEqual(["Five Room Loop:0,0,0:E"]);
  await expect.poll(() => redPixelsEastOf(page, { x: 0, y: 0 })).toBeGreaterThan(10);
  await expectEdgeFaceAt(page, boundary, "from 'Loop Room 1' to 'Loop Room 2' (east)", { checked: false, provenance: "passage blocked manually (the room text lists it)" });
  await page.keyboard.press("Escape");

  // The reverse face from Room 2's side joins it: both rooms show the wall.
  await toggleEdgeFaceAt(page, boundary, "from 'Loop Room 2' to 'Loop Room 1' (west)", { checked: true, provenance: "passage parsed from the room text" });
  await expect.poll(async () => (await mapProbe(page)).walls).toEqual(["Five Room Loop:0,0,0:E", "Five Room Loop:0,1,0:W"]);
  await saveMapShot(page, "corridor-blocked-both-faces.png");
});

test("deletes a placed leaf room together with its screen position and Undo restores both", async ({ page }) => {
  stack = await startStack({ mapDebts: true });
  await installMapLayout(page);
  await installMapProbe(page);
  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await connectAnchorAndArm(page, "Loop Room 1", false);
  await expect.poll(async () => (await mapProbe(page)).zone).toBe("Five Room Loop");
  const annex = () => stack.query<Record<string, unknown>>(
    `SELECT r.hint, lo.display_x, lo.display_y, lo.display_l FROM rooms r LEFT JOIN room_layouts lo ON lo.map_set_id=r.map_set_id AND lo.zone=r.zone AND lo.x=r.x AND lo.y=r.y AND lo.l=r.l WHERE r.map_set_id=${stack.seed.map_set_id} AND r.x=-1 AND r.y=0 AND r.l=0`,
  );
  const annexLayout = () => stack.query<Record<string, unknown>>(
    `SELECT display_x,display_y,display_l FROM room_layouts WHERE map_set_id=${stack.seed.map_set_id} AND x=-1 AND y=0 AND l=0`,
  );
  expect(annex()).toEqual([{ hint: "Loop Annex", display_x: -1, display_y: -1, display_l: 0 }]);

  // The annex is drawn at its screen position (-1,-1), not at its logical cell.
  const canvas = page.locator(".map-pane__canvas");
  await canvas.click({ position: await cellPoint(page, { x: -1, y: -1 }) });
  const menu = page.locator(".map-cell-menu");
  await expect(menu).toBeVisible();
  await menu.locator(".map-cell-menu__room-properties > summary").click();
  page.once("dialog", (dialog) => void dialog.accept());
  await menu.getByRole("button", { name: "Delete room…" }).click();
  await expect(page.locator(".map-pane__status")).toContainText(/Room deleted with \d+ passage\(s\); Undo is available/);
  await expect.poll(annex).toEqual([]);
  expect(annexLayout()).toEqual([]);

  await canvas.click({ position: await cellPoint(page, { x: 0, y: 0 }) });
  await expect(menu).toBeVisible();
  await menu.getByRole("button", { name: "Undo last map change" }).click();
  await expect.poll(annex).toEqual([{ hint: "Loop Annex", display_x: -1, display_y: -1, display_l: 0 }]);
  expect(annexLayout()).toEqual([{ display_x: -1, display_y: -1, display_l: 0 }]);
});

type MapProbe = {
  zone?: string;
  level?: number;
  view?: { s: number; ox: number; oy: number };
  cell?: number;
  walls?: string[];
  overlaps?: string[];
  deathTraps?: string[];
};

// The renderer copies what each paint drew into this object when the page
// defines it; production pages never do.
async function installMapProbe(page: Page): Promise<void> {
  await page.context().addInitScript(() => {
    (window as Window & { __rubymudMapProbe?: object }).__rubymudMapProbe = {};
  });
}

async function mapProbe(page: Page): Promise<MapProbe> {
  return await page.evaluate(() => JSON.parse(JSON.stringify((window as Window & { __rubymudMapProbe?: object }).__rubymudMapProbe ?? {})) as MapProbe);
}

// Canvas-relative CSS position of a DISPLAY cell (fractions address faces).
async function cellPoint(page: Page, display: { x: number; y: number }): Promise<{ x: number; y: number }> {
  const probe = await mapProbe(page);
  if (!probe.view || !probe.cell) throw new Error("map probe has no view yet");
  const step = probe.cell * probe.view.s;
  return { x: probe.view.ox + display.y * step, y: probe.view.oy + display.x * step };
}

// Wall-red pixels in the gutter east of a display cell.
async function redPixelsEastOf(page: Page, display: { x: number; y: number }): Promise<number> {
  const probe = await mapProbe(page);
  if (!probe.view || !probe.cell) return 0;
  const step = probe.cell * probe.view.s;
  const centre = { x: probe.view.ox + display.y * step, y: probe.view.oy + display.x * step };
  return await page.locator(".map-pane__canvas").evaluate((canvas: HTMLCanvasElement, box: { x: number; y: number; w: number; h: number }) => {
    const ctx = canvas.getContext("2d");
    if (!ctx || canvas.clientWidth === 0) return 0;
    const sx = canvas.width / canvas.clientWidth;
    const sy = canvas.height / canvas.clientHeight;
    const data = ctx.getImageData(Math.floor(box.x * sx), Math.floor(box.y * sy), Math.max(1, Math.floor(box.w * sx)), Math.max(1, Math.floor(box.h * sy))).data;
    let red = 0;
    for (let i = 0; i < data.length; i += 4) if (data[i] > 200 && data[i + 1] < 130 && data[i + 2] < 130 && data[i + 3] > 100) red++;
    return red;
  }, { x: centre.x + step * 0.25, y: centre.y - step * 0.3, w: step * 0.3, h: step * 0.6 });
}

async function saveMapShot(page: Page, name: string): Promise<void> {
  await page.locator(".map-pane__bar").hover();
  await page.locator(".map-pane").screenshot({ path: join(stack.artifactsDir, name) });
  if (SCREENSHOT_DIR) await page.locator(".map-pane").screenshot({ path: join(SCREENSHOT_DIR, name) });
}

async function expectEdgeFaceAt(page: Page, at: { x: number; y: number }, side: string, want: { checked: boolean; provenance: string }) {
  const menu = page.locator(".map-edge-menu");
  const face = menu.locator(".map-edge-menu__side", { hasText: side });
  await expect(async () => {
    if (await menu.isVisible()) await page.keyboard.press("Escape");
    await page.locator(".map-pane__canvas").click({ position: at });
    await expect(face).toBeVisible({ timeout: 1_000 });
    await expect(face.locator(".map-edge-menu__prov")).toHaveText(want.provenance, { timeout: 1_000 });
    const box = face.getByRole("checkbox", { name: "passage exists" });
    if (want.checked) await expect(box).toBeChecked({ timeout: 1_000 });
    else await expect(box).not.toBeChecked({ timeout: 1_000 });
  }).toPass({ timeout: 10_000 });
  return { menu, face };
}

async function toggleEdgeFaceAt(page: Page, at: { x: number; y: number }, side: string, want: { checked: boolean; provenance: string }) {
  const { menu, face } = await expectEdgeFaceAt(page, at, side, want);
  await face.getByRole("checkbox", { name: "passage exists" }).click();
  await expect(menu).toBeHidden();
}

async function expectEdgeFace(page: Page, dx: number, side: string, want: { checked: boolean; provenance: string; noClear?: boolean }) {
  const menu = page.locator(".map-edge-menu");
  const face = menu.locator(".map-edge-menu__side", { hasText: side });
  await expect(async () => {
    if (await menu.isVisible()) await page.keyboard.press("Escape");
    const canvas = page.locator(".map-pane__canvas");
    const box = await canvas.boundingBox();
    expect(box).not.toBeNull();
    await canvas.click({ position: { x: box!.width / 2 + dx, y: box!.height / 2 } });
    await expect(face).toBeVisible({ timeout: 1_000 });
    await expect(face.locator(".map-edge-menu__prov")).toHaveText(want.provenance, { timeout: 1_000 });
    if (want.checked) await expect(face.getByRole("checkbox", { name: "passage exists" })).toBeChecked({ timeout: 1_000 });
    else await expect(face.getByRole("checkbox", { name: "passage exists" })).not.toBeChecked({ timeout: 1_000 });
  }).toPass({ timeout: 10_000 });
  if (want.noClear) await expect(face.locator(".map-edge-menu__clear")).toHaveCount(0);
  return { menu, face };
}

async function toggleEdgeFace(page: Page, dx: number, side: string, want: { checked: boolean; provenance: string; noClear?: boolean }) {
  const { menu, face } = await expectEdgeFace(page, dx, side, want);
  // The write closes the popup on change; click rather than (un)check so
  // Playwright does not wait on the detached checkbox.
  await face.getByRole("checkbox", { name: "passage exists" }).click();
  await expect(menu).toBeHidden();
}

// The first-run player imports maps before ever connecting: the main window's
// WebSocket then has no live session, and app events must still reach it.
for (const connected of [false, true]) {
  test(`imports a map set in Settings and the open map pane follows it without a reload (${connected ? "connected" : "never connected"})`, async ({ page }) => {
    stack = await startStack({ noMapSet: true });
    const archive = stack.seed.import_archive;
    expect(archive).toBeTruthy();
    const session = stack.seed.session_id;
    const activeSetID = () => stack.query<{ id: number | null }>(
      `SELECT active_map_set_id AS id FROM sessions WHERE id=${session}`,
    )[0]?.id ?? null;
    const latestSetID = () => stack.query<{ id: number }>("SELECT max(id) AS id FROM map_sets")[0]?.id ?? 0;

    const consolePath = join(stack.artifactsDir, "browser.log");
    const logPage = (target: Page, tag: string) => {
      target.on("console", (message) => appendFileSync(consolePath, `[${tag}:${message.type()}] ${message.text()}\n`));
      target.on("pageerror", (error) => appendFileSync(consolePath, `[${tag}:pageerror] ${error.stack ?? error.message}\n`));
    };
    logPage(page, "main");
    await installMapLayout(page);
    await page.goto(`${stack.baseURL}/?session_id=${session}`);
    // Any reload would drop this marker.
    await page.evaluate(() => { (window as Window & { e2eNoReload?: boolean }).e2eNoReload = true; });
    // data-state turns from "connecting" to "disconnected" only once the
    // WebSocket delivered the server's status, so the tab is subscribed.
    await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
    if (connected) {
      await page.locator("#connection-status").click();
      await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
    }
    const empty = page.locator(".map-pane__empty");
    await expect(empty).toBeVisible();
    await expect(empty).toContainText("No maps yet");
    expect(stack.query<{ n: number }>("SELECT count(*) AS n FROM map_sets")).toEqual([{ n: 0 }]);

    // The empty state's own button opens Settings on Map Sets in a second tab.
    const [settings] = await Promise.all([
      page.context().waitForEvent("page"),
      empty.getByRole("button", { name: "Open Map Sets" }).click(),
    ]);
    logPage(settings, "settings");
    await settings.waitForLoadState();
    // Settings opens on this window's session, and names it next to the box.
    expect(new URL(settings.url()).searchParams.get("session_id")).toBe(String(session));
    const activate = settings.getByRole("checkbox", { name: "Make it active for session" });
    await expect(activate).toBeChecked();
    await expect(settings.getByRole("combobox", { name: "Session to make it active for" })).toHaveValue(String(session));

    const importArchive = async () => {
      const [chooser] = await Promise.all([
        settings.waitForEvent("filechooser"),
        settings.getByLabel("Map ZIP archive").click(),
      ]);
      await chooser.setFiles(archive!);
      await settings.getByRole("button", { name: "Import ZIP" }).click();
      await expect(settings.getByRole("button", { name: "Import ZIP" })).toBeDisabled();
      await expect(settings.locator(".map-import-result")).toContainText("synthetic-glade");
    };

    // Unchecked: the set is imported but not activated; the pane leaves the
    // "no maps" state for the "none active" status without a reload.
    await activate.uncheck();
    await importArchive();
    const inactiveSet = latestSetID();
    expect(inactiveSet).toBeGreaterThan(0);
    await expect(empty).toBeHidden();
    await expect(page.locator(".map-pane__status-text")).toHaveText("No active map set. Select one in session settings.");
    expect(activeSetID()).toBeNull();

    // Checked: the new set becomes the session's active set and the open pane
    // loads its zone.
    await activate.check();
    await importArchive();
    await expect(page.locator(".map-pane__zone")).toHaveValue("Synthetic Glade");
    await expect(page.locator(".map-pane__zone option", { hasText: "Synthetic Glade (2)" })).toHaveCount(1);
    await expect(empty).toBeHidden();
    await expect(page.locator(".map-pane__status-text")).not.toHaveText("No active map set. Select one in session settings.");
    const activeSet = latestSetID();
    expect(activeSet).toBeGreaterThan(inactiveSet);
    expect(activeSetID()).toBe(activeSet);
    await expect(settings.locator(".map-import-result")).toContainText("Active for session default");
    expect(await page.evaluate(() => (window as Window & { e2eNoReload?: boolean }).e2eNoReload)).toBe(true);
    if (!connected) {
      await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
      // The fixture's session row is stamped last_connected_at on creation, so
      // "never connected" is read from the live state and the request log.
      expect(stack.query<{ status: string }>(`SELECT status FROM sessions WHERE id=${session}`)).toEqual([{ status: "disconnected" }]);
      expect(readFileSync(join(stack.artifactsDir, "mudhost.log"), "utf8")).not.toMatch(/\/api\/sessions\/\d+\/connect/);
    }
    await page.locator(".map-pane").screenshot({ path: join(stack.artifactsDir, `imported-map-set-${connected ? "connected" : "never-connected"}.png`) });
    await settings.close();
  });
}

// Open Settings through the client's own button; it opens a named window.
async function openSettings(page: Page): Promise<Page> {
  const [settings] = await Promise.all([
    page.context().waitForEvent("page"),
    page.locator("#btn-open-settings").click(),
  ]);
  await settings.waitForLoadState();
  return settings;
}

async function startStack(options: LiveStackOptions = {}): Promise<LiveStack> {
  const started = await LiveStack.start(options);
  allStacks.push(started);
  return started;
}

async function installMapLayout(page: Page): Promise<void> {
  await page.context().addInitScript(mapLayoutInit);
}

function traceRows(): { command: string; from: number; to: number; moved: boolean }[] {
  const raw = readFileSync(stack.tracePath, "utf8").trim();
  return raw ? raw.split("\n").map((line) => JSON.parse(line)) : [];
}

// How many command lines the fake MUD has traced so far.
function traceRowCount(): number {
  return traceRows().length;
}

// The fake MUD traces asynchronously, so "nothing arrived" is proved by a
// non-movement marker sent after the refused commands: once its trace line is
// there, everything sent before it has been traced, and no command since `from`
// may be anything but OBS's scan probes and the markers.
async function expectNoStepSince(page: Page, from: number): Promise<void> {
  const markers = traceCommandCount("зарубка");
  await sendCommand(page, "зарубка");
  await expect.poll(() => traceCommandCount("зарубка")).toBe(markers + 1);
  expect(traceRows().slice(from).filter((row) => row.command !== "scan" && row.command !== "зарубка")).toEqual([]);
}

// Game output text containing `text` anywhere.
function lineWithText(page: Page, text: string) {
  return page.locator(".pane-output .output-line .output-text").filter({ hasText: text });
}

function traceCommandCount(command: string, from?: number): number {
  const raw = readFileSync(stack.tracePath, "utf8").trim();
  if (!raw) return 0;
  return raw.split("\n")
    .map((line) => JSON.parse(line) as { command: string; from: number })
    .filter((row) => row.command === command && (from == null || row.from === from))
    .length;
}

async function eastFrontierOpaquePixels(page: Page): Promise<number> {
  return page.locator(".map-pane__canvas").evaluate((canvas: HTMLCanvasElement) => {
    const ctx = canvas.getContext("2d");
    if (!ctx || canvas.clientWidth === 0 || canvas.clientHeight === 0) return 0;
    const sx = canvas.width / canvas.clientWidth;
    const sy = canvas.height / canvas.clientHeight;
    const x = Math.floor((canvas.clientWidth / 2 + 24) * sx);
    const y = Math.floor((canvas.clientHeight / 2 - 22) * sy);
    const width = Math.max(1, Math.floor(150 * sx));
    const height = Math.max(1, Math.floor(44 * sy));
    const data = ctx.getImageData(x, y, Math.min(width, canvas.width - x), Math.min(height, canvas.height - y)).data;
    let opaque = 0;
    for (let i = 3; i < data.length; i += 4) if (data[i] > 0) opaque++;
    return opaque;
  });
}

async function downFrontierGreenPixels(page: Page): Promise<number> {
  return page.locator(".map-pane__canvas").evaluate((canvas: HTMLCanvasElement) => {
    const ctx = canvas.getContext("2d");
    if (!ctx || canvas.clientWidth === 0 || canvas.clientHeight === 0) return 0;
    const sx = canvas.width / canvas.clientWidth;
    const sy = canvas.height / canvas.clientHeight;
    const x = Math.floor((canvas.clientWidth / 2 + 12) * sx);
    const y = Math.floor((canvas.clientHeight / 2 + 10) * sy);
    const width = Math.max(1, Math.floor(220 * sx));
    const height = Math.max(1, Math.floor(55 * sy));
    const data = ctx.getImageData(x, y, Math.min(width, canvas.width - x), Math.min(height, canvas.height - y)).data;
    let green = 0;
    for (let i = 0; i < data.length; i += 4) {
      if (data[i] >= 70 && data[i] <= 100 && data[i + 1] >= 210 && data[i + 1] <= 250 && data[i + 2] >= 115 && data[i + 2] <= 155 && data[i + 3] > 0) green++;
    }
    return green;
  });
}

async function westOneWayPixels(page: Page): Promise<{ source: number; missing: number }> {
  return page.locator(".map-pane__canvas").evaluate((canvas: HTMLCanvasElement) => {
    const ctx = canvas.getContext("2d");
    if (!ctx || canvas.clientWidth === 0 || canvas.clientHeight === 0) return { source: 0, missing: -1 };
    const sx = canvas.width / canvas.clientWidth;
    const sy = canvas.height / canvas.clientHeight;
    const cy = canvas.clientHeight / 2;
    const count = (left: number, right: number): number => {
      const x = Math.floor((canvas.clientWidth / 2 + left) * sx);
      const y = Math.floor((cy - 2) * sy);
      const width = Math.max(1, Math.floor((right - left) * sx));
      const height = Math.max(1, Math.floor(4 * sy));
      const data = ctx.getImageData(x, y, width, height).data;
      let opaque = 0;
      for (let i = 3; i < data.length; i += 4) if (data[i] > 0) opaque++;
      return opaque;
    };
    // A small zone starts at the renderer's 40px pitch cap. Room centres are
    // therefore 40px apart: the source stub ends at -20 and the target square
    // begins at -30, leaving the absent reverse half in between.
    return { source: count(-18, -12), missing: count(-28, -22) };
  });
}

function expectTraceMove(command: string, from: number, to: number, moved: boolean): void {
  expect(traceHasMove(command, from, to, moved)).toBe(true);
}

function traceHasMove(command: string, from: number, to: number, moved: boolean): boolean {
  const rows = readFileSync(stack.tracePath, "utf8").trim().split("\n")
    .filter(Boolean)
    .map((line) => JSON.parse(line) as { command: string; from: number; to: number; moved: boolean });
  return rows.some((row) => row.command === command && row.from === from && row.to === to && row.moved === moved);
}

// The walker's opener for this room is the last command the fake MUD saw before
// the movement, and no move was refused on the way (a walk without the opener
// bumps into the closed door).
function expectOpenedBeforeMove(opener: string, movement: string, from: number): void {
  const rows = readFileSync(stack.tracePath, "utf8").trim().split("\n")
    .filter(Boolean)
    .map((line) => JSON.parse(line) as { sequence: number; command: string; from: number; moved: boolean });
  const moveIndex = rows.findLastIndex((row) => row.command === movement && row.from === from && row.moved);
  expect(moveIndex, `missing movement ${movement}`).toBeGreaterThan(0);
  expect(rows[moveIndex - 1]).toEqual(expect.objectContaining({ command: opener, from, moved: false }));
  expect(rows.filter((row) => row.command.toLowerCase() === movement.toLowerCase() && !row.moved)).toEqual([]);
}

async function sendCommand(page: Page, command: string): Promise<void> {
  await page.locator("#input").fill(command);
  await page.locator("#input").press("Enter");
}

// Click a cell `dx` CSS px east of the followed player (a small zone uses the
// renderer's 40px pitch) and start the route from its cell menu.
async function startRouteFromCellMenu(page: Page, dx: number, label: string): Promise<void> {
  const canvas = page.locator(".map-pane__canvas");
  const box = await canvas.boundingBox();
  expect(box).not.toBeNull();
  await canvas.click({ position: { x: box!.width / 2 + dx, y: box!.height / 2 } });
  const menu = page.locator(".map-cell-menu");
  await expect(menu).toBeVisible();
  await menu.getByRole("button", { name: label }).click();
  await expect(menu).toBeHidden();
}

function expectTraceDelay(opener: string, movement: string, minimumMS: number, maximumMS: number): void {
  const rows = readFileSync(stack.tracePath, "utf8").trim().split("\n")
    .filter(Boolean)
    .map((line) => JSON.parse(line) as { command: string; at_unix_milli: number });
  const open = rows.findLast((row) => row.command === opener);
  const move = rows.findLast((row) => row.command === movement);
  expect(open, `missing opener ${opener}`).toBeDefined();
  expect(move, `missing movement ${movement}`).toBeDefined();
  const elapsed = move!.at_unix_milli - open!.at_unix_milli;
  expect(elapsed).toBeGreaterThanOrEqual(minimumMS);
  expect(elapsed).toBeLessThanOrEqual(maximumMS);
}

async function westPassageDashPixels(page: Page): Promise<{ opaque: number; transparent: number }> {
  return page.locator(".map-pane__canvas").evaluate((canvas: HTMLCanvasElement) => {
    const ctx = canvas.getContext("2d");
    if (!ctx || canvas.clientWidth === 0 || canvas.clientHeight === 0) return { opaque: 0, transparent: 0 };
    const sx = canvas.width / canvas.clientWidth;
    const sy = canvas.height / canvas.clientHeight;
    const left = Math.floor((canvas.clientWidth / 2 - 30) * sx);
    const top = Math.floor((canvas.clientHeight / 2 - 2) * sy);
    const width = Math.max(1, Math.floor(20 * sx));
    const height = Math.max(1, Math.floor(4 * sy));
    const data = ctx.getImageData(left, top, width, height).data;
    let opaque = 0;
    let transparent = 0;
    for (let x = 0; x < width; x++) {
      let painted = false;
      for (let y = 0; y < height; y++) {
        if (data[(y * width + x) * 4 + 3] > 0) painted = true;
      }
      if (painted) opaque++; else transparent++;
    }
    return { opaque, transparent };
  });
}

async function northPipeAlphaVariation(page: Page): Promise<number> {
  return page.locator(".map-pane__canvas").evaluate((canvas: HTMLCanvasElement) => {
    const ctx = canvas.getContext("2d");
    if (!ctx || canvas.clientWidth === 0 || canvas.clientHeight === 0) return 255;
    const sx = canvas.width / canvas.clientWidth;
    const sy = canvas.height / canvas.clientHeight;
    const x = Math.floor((canvas.clientWidth / 2) * sx);
    const center = Math.floor((canvas.clientHeight / 2) * sy);
    // Auto-fit chooses the scale from the viewport, so locate the northern
    // endpoint rather than assuming CELL=30 CSS px. Its painted center-column
    // run is continuous through the CH-backed pipe to the centered anchor.
    let firstPainted = -1;
    for (let y = 0; y < center; y++) {
      if (ctx.getImageData(x, y, 1, 1).data[3]! > 20) {
        firstPainted = y;
        break;
      }
    }
    if (firstPainted < 0) return 255;
    const span = center - firstPainted;
    // The middle pipe cell occupies roughly the middle third of that run. Keep
    // clear of the endpoint square and the current-room marker/exit stub.
    const top = Math.floor(firstPainted + span * 0.42);
    const bottom = Math.floor(firstPainted + span * 0.70);
    let min = 255;
    let max = 0;
    for (let y = top; y <= bottom; y++) {
      const alpha = ctx.getImageData(x, y, 1, 1).data[3]!;
      if (alpha === 0) continue;
      min = Math.min(min, alpha);
      max = Math.max(max, alpha);
    }
    return max === 0 ? 255 : max - min;
  });
}

function mapLayoutInit(): void {
  localStorage.setItem("pane-layout", JSON.stringify({
    columns: [{
      id: "col-e2e",
      panes: [{ id: "pane-main", buffer: "main" }, { id: "pane-map", buffer: "~map" }],
      rowSizes: [45, 55],
    }],
    colSizes: [100],
  }));
}

async function connectAnchorAndArm(page: Page, expectedRoom = "Loop Room 1", arm = true): Promise<void> {
  const session = stack.seed.session_id;
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
  await page.locator("#connection-status").click();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const headers = { "X-Session-Token": token };
  await expect.poll(async () => {
    const response = await page.request.get(`${stack.baseURL}/api/sessions/${session}/map-live-room`, { headers });
    const body = await response.json();
    return body.seen ? body.hint : "";
  }).toBe(expectedRoom);
  const room = stack.seed.rooms["1"];
  const anchor = await page.request.post(`${stack.baseURL}/api/sessions/${session}/map-anchor`, { data: room, headers });
  expect(anchor.ok()).toBeTruthy();
  expect((await anchor.json()).exact).toBe(true);
  await expect(page.locator(".map-pane")).toBeVisible();
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  if (!arm) return;
  await obsButton(page).click();
  await expect(obsButton(page)).toHaveText("STOP OBS");
}

function obsButton(page: Page) {
  return page.getByRole("button", { name: "OBS records one explored room at a time; wait for the new cell to turn green before moving again" });
}

async function openCurrentRoomKnowledge(page: Page, roomName: string) {
  const canvas = page.locator(".map-pane__canvas");
  const box = await canvas.boundingBox();
  expect(box).not.toBeNull();
  await canvas.click({ position: { x: box!.width / 2, y: box!.height / 2 } });
  const menu = page.locator(".map-cell-menu");
  await expect(menu).toBeVisible();
  await menu.getByRole("button", { name: "Knowledge…" }).click();
  const dialog = page.getByRole("dialog", { name: "Knowledge" });
  await expect(dialog).toBeVisible();
  await expect(dialog).toContainText(roomName);
  // The dialog opens on the room's notes; the inhabitants are the next tab.
  await dialog.getByRole("tab", { name: "Inhabitants" }).click();
  return dialog;
}

async function openRoomOneKnowledge(page: Page) {
	return openCurrentRoomKnowledge(page, "Loop Room 1");
}

async function addNPCToRoomOne(page: Page, topologyRevisionBefore: number): Promise<void> {
  const dialog = await openRoomOneKnowledge(page);
  await expect(dialog).toContainText("No inhabitants have been recorded for this room.");
  await dialog.getByRole("button", { name: "Add new" }).click();
  const form = dialog.locator(".map-inhabitant-form");
  await expect(form).toBeVisible();
  await form.getByLabel("Name").fill("Хранитель круга");
  await form.getByLabel("Type").selectOption("npc");
  await form.getByLabel("Look target").fill("хранитель");
  await form.getByLabel("Look result").fill("Высокий страж в плаще с вышитым знаком круга.");
	await form.getByLabel("Interaction strategy").fill("Сначала назвать пароль.");
  await page.screenshot({ path: join(stack.artifactsDir, "npc-form-page.png"), fullPage: true });
  await dialog.screenshot({ path: join(stack.artifactsDir, "npc-form-dialog.png") });
  await form.getByRole("button", { name: "Save" }).click();
  const card = dialog.locator(".map-inhabitant-card", { hasText: "Хранитель круга" });
  await expect(card).toBeVisible();
  await expect(card).toContainText("npc");
  await expect(card).toContainText("Look target: хранитель");
  await expect(card).toContainText("Look result: Высокий страж в плаще с вышитым знаком круга.");
  await page.screenshot({ path: join(stack.artifactsDir, "npc-card-page.png"), fullPage: true });
  await dialog.screenshot({ path: join(stack.artifactsDir, "npc-card-dialog.png") });
  expectNPCStored(topologyRevisionBefore, [{ tag: 1, resident: 0, presence_text: "" }]);
  await dialog.getByRole("button", { name: "Close" }).click();
  await expect(dialog).toBeHidden();
}

async function expectNPCInRoomOne(page: Page, topologyRevisionBefore: number): Promise<void> {
  const dialog = await openRoomOneKnowledge(page);
  const card = dialog.locator(".map-inhabitant-card", { hasText: "Хранитель круга" });
  await expect(card).toContainText("Look target: хранитель");
  await expect(card).toContainText("Высокий страж в плаще с вышитым знаком круга.");
  expectNPCStored(topologyRevisionBefore, [
	{ tag: 1, resident: 0, presence_text: "" },
	{ tag: 2, resident: 1, presence_text: "Хранитель проверяет восточный зал." },
  ]);
  await dialog.getByRole("button", { name: "Close" }).click();
}

function expectNPCStored(topologyRevisionBefore: number, placements: Array<{ tag: number; resident: number; presence_text: string }>): void {
  expect(stack.query(
    `SELECT name,kind,look_target,look_text FROM map_inhabitants WHERE map_set_id=${stack.seed.map_set_id}`,
  )).toEqual([{
    name: "Хранитель круга", kind: "npc", look_target: "хранитель",
    look_text: "Высокий страж в плаще с вышитым знаком круга.",
  }]);
  expect(stack.query(
    `SELECT r.tag,ri.resident,ri.presence_text FROM room_inhabitants ri JOIN rooms r ON r.map_set_id=ri.map_set_id AND r.zone=ri.zone AND r.x=ri.x AND r.y=ri.y AND r.l=ri.l WHERE ri.map_set_id=${stack.seed.map_set_id} ORDER BY r.tag`,
  )).toEqual(placements);
  expect(topologyRevision()).toBe(topologyRevisionBefore);
}

async function reuseNPCInRoomTwoAndSynchronizeMCP(page: Page, topologyRevisionBefore: number): Promise<void> {
	const entity = stack.query<{ id: number }>(
	  `SELECT id FROM map_inhabitants WHERE map_set_id=${stack.seed.map_set_id}`,
	);
	expect(entity).toHaveLength(1);
	const inhabitantID = entity[0]!.id;

	const lookAtRoomOne = await mcpTool("mud_look_map", { session_id: stack.seed.session_id });
	expect(lookAtRoomOne).toContain("Known inhabitants:");
	expect(lookAtRoomOne).toContain("Хранитель круга [npc]");
	expect(lookAtRoomOne).toContain("strategy=Сначала назвать пароль.");
	expect(lookAtRoomOne).not.toContain("Высокий страж в плаще");

	await sendAndExpectRoom(page, "E", "Loop Room 2");
	const dialog = await openCurrentRoomKnowledge(page, "Loop Room 2");
	await expect(dialog).toContainText("No inhabitants have been recorded for this room.");
	await dialog.getByRole("button", { name: "Place existing" }).click();
	await dialog.getByLabel("Search catalog").fill("хранитель");
	const candidate = dialog.locator(".map-inhabitant-catalog__item", { hasText: "Хранитель круга" });
	await expect(candidate).toBeVisible();
	await candidate.getByRole("button", { name: "Place" }).click();
	const placement = dialog.locator(".map-inhabitant-placement-form");
	await placement.getByLabel("Presence text").fill("Хранитель осматривает восточный зал.");
	await placement.getByLabel("Permanent resident of this room").check();
	await placement.getByRole("button", { name: "Place" }).click();
	await expect(dialog.locator(".map-inhabitant-card", { hasText: "Хранитель круга" })).toBeVisible();

	const updated = await mcpTool("mud_inhabitant_write", {
	  session_id: stack.seed.session_id, operation: "update", inhabitant_id: inhabitantID,
	  room: stack.seed.rooms["2"], name: "Хранитель круга", kind: "npc", look_target: "хранитель",
	  look_text: "Высокий страж в плаще с вышитым знаком круга.", note: "Помнит обходы.",
	  strategy: "Назвать пароль и предложить чай.", presence_text: "Хранитель проверяет восточный зал.", resident: true,
	});
	expect(updated).toContain(`updated inhabitant id=${inhabitantID}`);
	const refreshed = dialog.locator(".map-inhabitant-card", { hasText: "Хранитель круга" });
	await expect(refreshed).toContainText("Presence: Хранитель проверяет восточный зал.");
	await expect(refreshed).toContainText("Strategy: Назвать пароль и предложить чай.");

	const listed = await mcpTool("mud_inhabitants", {
	  session_id: stack.seed.session_id, room: stack.seed.rooms["2"], limit: 20,
	});
	expect(listed).toContain(`id=${inhabitantID}`);
	expect(listed).toContain("resident=true");
	expect(listed).not.toContain("Высокий страж в плаще");
	const detail = await mcpTool("mud_inhabitant", { session_id: stack.seed.session_id, inhabitant_id: inhabitantID });
	expect(detail).toContain("Высокий страж в плаще с вышитым знаком круга.");
	expect(detail).toContain("placements: 2");
	const lookAtRoomTwo = await mcpTool("mud_look_map", { session_id: stack.seed.session_id });
	expect(lookAtRoomTwo).toContain("Хранитель круга [npc, resident]");
	expect(lookAtRoomTwo).not.toContain("Высокий страж в плаще");

	expectNPCStored(topologyRevisionBefore, [
	  { tag: 1, resident: 0, presence_text: "" },
	  { tag: 2, resident: 1, presence_text: "Хранитель проверяет восточный зал." },
	]);
	await dialog.getByRole("button", { name: "Close" }).click();
	await sendAndExpectRoom(page, "W", "Loop Room 1");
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

async function sendAndExpectRoom(page: Page, command: string, hint: string): Promise<void> {
	const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
	await page.locator("#input").fill(command);
	await page.locator("#input").press("Enter");
	await expect.poll(async () => {
	  const response = await page.request.get(`${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-live-room`, {
		headers: { "X-Session-Token": token },
	  });
	  return (await response.json()).hint;
	}).toBe(hint);
}

async function walkLoop(page: Page): Promise<void> {
  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const headers = { "X-Session-Token": token };
  const hints = ["Loop Room 2", "Loop Room 3", "Loop Room 4", "Loop Room 5", "Loop Room 1"];
  for (const [index, command] of ["E", "E", "S", "W", "N"].entries()) {
    await page.locator("#input").fill(command);
    await page.locator("#input").press("Enter");
    await expect.poll(async () => {
      const response = await page.request.get(`${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-live-room`, { headers });
      return (await response.json()).hint;
    }).toBe(hints[index]);
  }
}

function topologyRevision(): number {
  const rows = stack.query<{ topology_revision: number }>(
    `SELECT topology_revision FROM map_sets WHERE id=${stack.seed.map_set_id}`,
  );
  expect(rows).toHaveLength(1);
  return rows[0]!.topology_revision;
}

function expectFalseFace(revision: number): void {
  const rows = stack.query<{ kind: string; to_x: number; to_y: number }>(
    `SELECT kind,to_x,to_y FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND from_zone='Five Room Loop' AND from_x=1 AND from_y=1 AND from_l=0 AND dir='N'`,
  );
  expect(rows).toEqual([{ kind: "grid", to_x: 0, to_y: 1 }]);
  expect(stack.query(`SELECT 1 AS present FROM room_layouts WHERE map_set_id=${stack.seed.map_set_id}`)).toHaveLength(0);
  expect(topologyRevision()).toBe(revision);
}

function expectReconciled(revision: number): void {
  const rows = stack.query<Record<string, unknown>>(
    `SELECT kind,source,from_x,from_y,dir,to_x,to_y,command FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND from_zone='Five Room Loop' AND from_x=1 AND from_y=1 AND from_l=0 AND dir='N'`,
  );
  expect(rows).toEqual([{
    kind: "corridor", source: "reconciled", from_x: 1, from_y: 1,
    dir: "N", to_x: 0, to_y: 0, command: "N",
  }]);
  expect(stack.query(
    `SELECT id FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND from_zone='Five Room Loop' AND from_x=0 AND from_y=0 AND to_x=1 AND to_y=1`,
  )).toHaveLength(0);
	expect(stack.query(
		`SELECT source,passable,to_x,to_y FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND kind='grid' AND from_zone='Five Room Loop' AND from_x=0 AND from_y=1 AND from_l=0 AND dir='S'`,
	)).toEqual([{ source: "reconciled", passable: 0, to_x: 1, to_y: 1 }]);
	expect(stack.query(
		`SELECT id FROM map_edges WHERE map_set_id=${stack.seed.map_set_id} AND from_zone='Five Room Loop' AND from_x=0 AND from_y=1 AND dir='S' AND passable=1`,
	)).toHaveLength(0);
  expect(stack.query(
    `SELECT display_x,display_y,display_l FROM room_layouts WHERE map_set_id=${stack.seed.map_set_id} AND zone='Five Room Loop' AND x=1 AND y=1 AND l=0`,
  )).toEqual([{ display_x: 1, display_y: 0, display_l: 0 }]);
  expect(stack.query<{ n: number }>(`SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id}`)).toEqual([{ n: 5 }]);
  expect(stack.query(
    `SELECT tag,x,y,l,hint FROM rooms WHERE map_set_id=${stack.seed.map_set_id} ORDER BY tag`,
  )).toEqual([
    { tag: 1, x: 0, y: 0, l: 0, hint: "Loop Room 1" },
    { tag: 2, x: 0, y: 1, l: 0, hint: "Loop Room 2" },
    { tag: 3, x: 0, y: 2, l: 0, hint: "Loop Room 3" },
    { tag: 4, x: 1, y: 2, l: 0, hint: "Loop Room 4" },
    { tag: 5, x: 1, y: 1, l: 0, hint: "Loop Room 5" },
  ]);
	const display = stack.query<{ tag: number; display_x: number; display_y: number }>(
		`SELECT r.tag,coalesce(l.display_x,r.x) AS display_x,coalesce(l.display_y,r.y) AS display_y FROM rooms r LEFT JOIN room_layouts l ON l.map_set_id=r.map_set_id AND l.zone=r.zone AND l.x=r.x AND l.y=r.y AND l.l=r.l WHERE r.map_set_id=${stack.seed.map_set_id} ORDER BY r.tag`,
	);
	const byTag = new Map(display.map((room) => [room.tag, room]));
	expect(byTag.get(5)?.display_y).toBe(byTag.get(1)?.display_y);
	expect(byTag.get(5)?.display_x).toBeGreaterThan(byTag.get(1)?.display_x ?? 99);
	expect(byTag.get(4)?.display_x).toBe(byTag.get(5)?.display_x);
	expect(Math.abs((byTag.get(4)?.display_y ?? 0) - (byTag.get(5)?.display_y ?? 0))).toBeGreaterThan(1);
  expect(topologyRevision()).toBe(revision);
}

function expectTraceLoops(loopCount: number, withKnowledgeDetour = false): void {
  const raw = readFileSync(stack.tracePath, "utf8").trim();
  const rows = raw ? raw.split("\n").map((line) => JSON.parse(line) as {
    from: number; command: string; to: number; moved: boolean;
  }) : [];
  const oneLoop = [
    { from: 1, command: "E", to: 2, moved: true },
    { from: 2, command: "E", to: 3, moved: true },
    { from: 3, command: "S", to: 4, moved: true },
    { from: 4, command: "W", to: 5, moved: true },
    { from: 5, command: "N", to: 1, moved: true },
  ];
  const expected = Array.from({ length: loopCount }, () => oneLoop).flat();
	if (withKnowledgeDetour) {
	  expected.splice(oneLoop.length, 0,
		{ from: 1, command: "E", to: 2, moved: true },
		{ from: 2, command: "W", to: 1, moved: true },
	  );
	}
  expect(rows.map(({ from, command, to, moved }) => ({ from, command, to, moved })))
    .toEqual(expected);
}

async function expectRecordingAtRoomOne(page: Page): Promise<void> {
  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const headers = { "X-Session-Token": token };
  await expect.poll(async () => {
    const response = await page.request.get(`${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-recording-state`, { headers });
    const state = await response.json();
    return `${state.mode}:${state.pending}`;
  }).toBe("recording:0");
}
